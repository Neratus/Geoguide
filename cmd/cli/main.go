package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Neratus/geoguide/internal/delivery"
	"github.com/Neratus/geoguide/internal/delivery/dto"
	"github.com/Neratus/geoguide/internal/delivery/graphql/resolvers"
	"github.com/Neratus/geoguide/internal/delivery/middleware"
	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/infra/email"
	"github.com/Neratus/geoguide/internal/infra/notification"
	"github.com/Neratus/geoguide/internal/infra/queue"
	"github.com/Neratus/geoguide/internal/infra/report"
	"github.com/Neratus/geoguide/internal/infra/sms"
	"github.com/Neratus/geoguide/internal/pkg/jwt"
	"github.com/Neratus/geoguide/internal/pkg/logger"
	ratelimiter "github.com/Neratus/geoguide/internal/pkg/ratelimit"
	"github.com/Neratus/geoguide/internal/pkg/security"
	repository "github.com/Neratus/geoguide/internal/repository"
	"github.com/Neratus/geoguide/internal/repository/config"
	user_repo "github.com/Neratus/geoguide/internal/repository/user"
	"github.com/Neratus/geoguide/internal/usecase/admin"
	"github.com/Neratus/geoguide/internal/usecase/analytics"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/Neratus/geoguide/internal/usecase/catalog"
	"github.com/Neratus/geoguide/internal/usecase/content"
	"github.com/Neratus/geoguide/internal/usecase/favourites"
	"github.com/Neratus/geoguide/internal/usecase/planner"
	"github.com/Neratus/geoguide/internal/usecase/review"
	"github.com/ThreeDotsLabs/watermill"
	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/term"
)

func main() {
	var configPath string
	var interactive bool
	flag.StringVar(&configPath, "config", "config/config.yaml", "path to config file")
	flag.BoolVar(&interactive, "i", true, "interactive CLI mode")
	flag.Parse()

	cfg, err := config.Load(configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to load config: %v\n", err)
		os.Exit(1)
	}

	logFile, err := logger.Init(cfg.Logging)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to init logger: %v\n", err)
		os.Exit(1)
	}
	defer logFile.Close()

	domainLoader := domain.NewViperDomainLoader("config/domain_config.yaml")
	domainLoader.StartPolling(30 * time.Second)

	slog.Info("Starting GeoGuide", "version", cfg.App.Version, "config", configPath)

	ctx := context.Background()

	repos, err := repository.NewRepositories(cfg)
	if err != nil {
		slog.Error("failed to init repositories", "error", err)
		os.Exit(1)
	}
	defer repos.Close()

	userRepo := repos.UserRepo
	sessionRepo := repos.SessionRepo
	placeRepo := repos.PlaceRepo
	cityRepo := repos.CityRepo
	countryRepo := repos.CountryRepo
	tripRepo := repos.TripRepo
	favouriteRepo := repos.FavouriteRepo
	staticRepo := repos.StaticRepo

	if cfg.Database.PrimaryType != "postgres" || repos.VerificationRepo == nil {
		slog.Error("transactional verification requires PostgreSQL")
		os.Exit(1)
	}
	notificationRepo, ok := userRepo.(interfaces.NotificationRepository)
	if !ok {
		slog.Error("notification repository is unavailable")
		os.Exit(1)
	}
	authCfg := cfg.Database.Auth
	totpKeys, err := security.LoadTOTPKeyring(authCfg.JWTSecret, authCfg.OTPHMACKey, authCfg.OutboxEncryptionKey, authCfg.RateLimitKey)
	if err != nil {
		slog.Error("invalid TOTP keyring configuration")
		os.Exit(1)
	}
	checkCtx, cancelTOTPCheck := context.WithTimeout(ctx, 30*time.Second)
	err = user_repo.CheckTOTPSecrets(checkCtx, repos.PostgresDB, totpKeys)
	cancelTOTPCheck()
	if err != nil {
		slog.Error("TOTP storage is not ready", "error", err)
		os.Exit(1)
	}
	verificationCrypto, err := security.NewVerificationCryptoFromBase64(authCfg.OTPHMACKey, authCfg.OutboxEncryptionKey)
	if err != nil {
		slog.Error("invalid verification crypto configuration")
		os.Exit(1)
	}
	authRateKey, err := security.NewAuthRateKey(authCfg.RateLimitKey, authCfg.OTPHMACKey, authCfg.OutboxEncryptionKey)
	if err != nil {
		slog.Error("invalid rate-limit crypto configuration")
		os.Exit(1)
	}
	verification, err := auth.NewVerificationService(repos.VerificationRepo, verificationCrypto)
	if err != nil {
		slog.Error("failed to initialize verification service")
		os.Exit(1)
	}
	smtpUsername := cfg.SMTP.Username
	if smtpUsername == "" && cfg.SMTP.Password != "" {
		smtpUsername = cfg.SMTP.From
	}
	emailNotifier, err := email.NewSMTPSenderWithOptions(cfg.SMTP.From, smtpUsername, cfg.SMTP.Password, cfg.SMTP.Host, cfg.SMTP.Port, cfg.SMTP.TemplateDir, cfg.SMTP.TLSMode)

	if err != nil {
		slog.Error("failed to initialize email notifier", "error", err)
		os.Exit(1)
	}

	watermillLogger := watermill.NewStdLogger(false, false)
	taskQueue, err := queue.NewWatermillQueue(watermillLogger)
	if err != nil {
		slog.Error("failed to initialize task queue", "error", err)
		os.Exit(1)
	}
	defer taskQueue.Close()

	if err := queue.RegisterAllConsumers(taskQueue, emailNotifier); err != nil {
		slog.Error("failed to register consumers", "error", err)
		os.Exit(1)
	}

	go func() {
		if err := queue.StartConsumers(ctx, taskQueue); err != nil {
			slog.Error("consumer error", "error", err)
		}
	}()

	sessionRepository, ok := sessionRepo.(interfaces.AuthSessionRepository)
	if !ok || cfg.Database.CacheType != "redis" {
		slog.Error("auth sessions require Redis")
		os.Exit(1)
	}
	signer, err := jwt.NewAccessSigner([]byte(authCfg.JWTSecret))
	if err != nil {
		slog.Error("invalid JWT configuration")
		os.Exit(1)
	}
	authTiming, err := security.LoadAuthTiming()
	if err != nil {
		slog.Error("invalid authentication timing configuration")
		os.Exit(1)
	}
	accountReader, err := user_repo.NewPostgresAuthAccountReaderWithEmailFactor(repos.PostgresDB, verificationCrypto, authTiming)
	if err != nil {
		slog.Error("failed to initialize auth account reader")
		os.Exit(1)
	}
	accountReader.ConfigureTOTPKeys(totpKeys)
	passwordPolicy, err := authsession.ParsePasswordPolicy(os.Getenv(authsession.PasswordMaxAgeEnv))
	if err != nil {
		slog.Error("invalid password lifetime configuration")
		os.Exit(1)
	}
	sessions, err := authsession.NewWithPasswordPolicy(sessionRepository, accountReader, signer, accountReader, passwordPolicy)
	if err != nil {
		slog.Error("failed to initialize auth sessions")
		os.Exit(1)
	}
	secondFactor, err := authsession.NewSecondFactor(accountReader, sessions)
	if err != nil {
		slog.Error("failed to initialize second factor")
		os.Exit(1)
	}
	sessionHTTP, err := delivery.NewSessionHTTPPolicy(os.Getenv("GEOGUIDE_AUTH_ALLOWED_ORIGINS"), os.Getenv("GEOGUIDE_AUTH_COOKIE_SECURE"))
	if err != nil {
		slog.Error("invalid session HTTP configuration")
		os.Exit(1)
	}

	rateLimiter, err := ratelimiter.NewRateLimiter(cfg)
	if err != nil {
		slog.Error("failed to init rate limiter", "error", err)
		os.Exit(1)
	}
	reportGenService := report.NewReportGeneratorService(slog.Default())
	generateReportUC := analytics.NewGenerateReportUseCase(placeRepo, userRepo, tripRepo, reportGenService, slog.Default())

	smsSender, err := sms.NewFromEnv()
	if err != nil {
		slog.Error("invalid SMS configuration")
		os.Exit(1)
	}
	if smsSender != nil {
		accountReader.ConfigureSMSFactors(rateLimiter, authRateKey)
	}
	registerUC := auth.NewRegisterUserUseCase(verification, slog.Default(), rateLimiter, authRateKey)
	loginUC, err := auth.NewLoginUseCase(userRepo, sessions, secondFactor, taskQueue, slog.Default(), rateLimiter, authRateKey, verification, authTiming)
	if err != nil {
		slog.Error("failed to initialize login service")
		os.Exit(1)
	}
	clientIPResolver, err := security.NewClientIPResolver(os.Getenv("GEOGUIDE_AUTH_TRUSTED_PROXIES"))
	if err != nil {
		slog.Error("invalid trusted proxy configuration")
		os.Exit(1)
	}
	profileSessions := authsession.ProfileSessionAdapter{SessionRepository: sessionRepo, Service: sessions}
	updateProfileUC := auth.NewUpdateUserProfileUseCase(userRepo, profileSessions, slog.Default())
	getProfileUC := auth.NewGetUserProfileUseCase(userRepo, profileSessions, staticRepo, slog.Default())
	logoutUC := auth.NewLogoutUseCase(sessions, slog.Default())
	moderateUserUC := auth.NewModerateUserUsecase(userRepo, emailNotifier, taskQueue, slog.Default())

	getCountriesUC := catalog.NewGetCountriesUseCase(countryRepo, cityRepo, staticRepo, slog.Default())
	getCountryUC := catalog.NewGetCountryUseCase(countryRepo, cityRepo, staticRepo, slog.Default())
	getCitiesUC := catalog.NewGetCitiesByCountryUseCase(cityRepo, staticRepo, slog.Default())
	getPlaceUC := catalog.NewGetPlaceUseCase(placeRepo, userRepo, staticRepo, slog.Default())
	getPlacesByCityUC := catalog.NewGetPlacesByCityUseCase(placeRepo, staticRepo, slog.Default())
	getPlacesByCategoryUC := catalog.NewGetPlacesByCategoryUseCase(placeRepo, staticRepo, slog.Default())

	createTripUC := planner.NewCreateTripUseCase(tripRepo, slog.Default())
	getTripUC := planner.NewGetTripUseCase(tripRepo, slog.Default())
	getUserTripsUC := planner.NewGetUserTripsUseCase(tripRepo, slog.Default())
	addPlaceToTripUC := planner.NewAddPlaceToTripUseCase(tripRepo, placeRepo, slog.Default())
	removePlaceFromTripUC := planner.NewRemovePlaceFromTripUseCase(tripRepo, slog.Default())
	updateTripUC := planner.NewUpdateTripUseCase(tripRepo, slog.Default())
	deleteTripUC := planner.NewDeleteTripUseCase(tripRepo, slog.Default())

	createReviewUC := review.NewCreateReviewUseCase(placeRepo, emailNotifier, taskQueue, slog.Default())
	getReviewsByPlaceUC := review.NewGetReviewsByPlaceUseCase(placeRepo, slog.Default())
	getUserReviewsUC := review.NewGetUserReviewsUseCase(placeRepo, slog.Default())
	moderateReviewUC := review.NewModerateReviewUseCase(placeRepo, userRepo, emailNotifier, taskQueue, slog.Default())
	deleteReviewUC := review.NewDeleteReviewUseCase(placeRepo, slog.Default())

	getCityUC := catalog.NewGetCityUseCase(cityRepo, staticRepo, slog.Default())
	searchCitiesUC := catalog.NewSearchCitiesUseCase(cityRepo, slog.Default())
	getDistrictsUC := catalog.NewGetDistrictsByCityUseCase(cityRepo, slog.Default())
	getTransportNodesUC := catalog.NewGetTransportNodesByCityUseCase(cityRepo, slog.Default())

	getStaticPageUC := content.NewGetStaticPageByIDUseCase(staticRepo, slog.Default())

	verifyContactUC := auth.NewVerifyContactUseCase(verification, rateLimiter, authRateKey)
	resendVerificationUC := auth.NewResendVerificationUseCase(verification, rateLimiter, authRateKey)
	passwordChangeUC, err := auth.NewPasswordChangeUseCase(sessions, secondFactor, rateLimiter, authRateKey, authTiming)
	if err != nil {
		slog.Error("failed to initialize password change")
		os.Exit(1)
	}
	passwordResetUC := auth.NewPasswordResetUseCase(verification, rateLimiter, authRateKey)
	enable2FAUC := auth.NewEnableTwoFactorUseCase(userRepo, slog.Default())
	totpBootstrap, err := auth.NewTOTPBootstrap(accountReader, rateLimiter, authRateKey, authTiming)
	if err != nil {
		slog.Error("failed to initialize local TOTP enrollment")
		os.Exit(1)
	}
	verify2FALoginUC := auth.NewVerifyTwoFactorLoginUseCase(secondFactor, rateLimiter, authRateKey, slog.Default(), authTiming)
	getUsersUC := admin.NewGetUsersUseCase(userRepo, slog.Default())
	getPendingReviewsUC := admin.NewGetPendingReviewsUseCase(placeRepo, slog.Default())

	uploadAvatarUC := auth.NewUploadAvatarUseCase(userRepo, staticRepo, slog.Default())
	addFavUC := favourites.NewAddFavouriteUseCase(favouriteRepo, placeRepo, slog.Default())
	removeFavUC := favourites.NewRemoveFavouriteUseCase(favouriteRepo, slog.Default())
	getFavUC := favourites.NewGetFavouritesUseCase(favouriteRepo, slog.Default())

	getHolidays := catalog.NewGetHolidaysByDateUseCase(countryRepo, slog.Default())

	cli := &CLI{
		ctx:    ctx,
		logger: slog.Default(),

		PasswordChangeUC: passwordChangeUC,
		TOTPBootstrap:    totpBootstrap,
		RegisterUC:       registerUC,
		LoginUC:          loginUC,
		UpdateProfileUC:  updateProfileUC,
		GetProfileUC:     getProfileUC,
		LogoutUC:         logoutUC,
		ModerateUserUC:   moderateUserUC,
		VerifyContactUC:  verifyContactUC,
		Enable2FAUC:      enable2FAUC,
		Verify2FAUC:      verify2FALoginUC,
		UploadAvatarUC:   uploadAvatarUC,

		GetCountriesUC:        getCountriesUC,
		GetCountryUC:          getCountryUC,
		GetCitiesUC:           getCitiesUC,
		GetCityUC:             getCityUC,
		SearchCitiesUC:        searchCitiesUC,
		GetDistrictsUC:        getDistrictsUC,
		GetTransportNodesUC:   getTransportNodesUC,
		GetPlaceUC:            getPlaceUC,
		GetPlacesByCityUC:     getPlacesByCityUC,
		GetPlacesByCategoryUC: getPlacesByCategoryUC,
		GetHolidaysUC:         getHolidays,

		CreateTripUC:          createTripUC,
		GetTripUC:             getTripUC,
		GetUserTripsUC:        getUserTripsUC,
		AddPlaceToTripUC:      addPlaceToTripUC,
		RemovePlaceFromTripUC: removePlaceFromTripUC,
		UpdateTripUC:          updateTripUC,
		DeleteTripUC:          deleteTripUC,

		CreateReviewUC:      createReviewUC,
		GetReviewsByPlaceUC: getReviewsByPlaceUC,
		GetUserReviewsUC:    getUserReviewsUC,
		ModerateReviewUC:    moderateReviewUC,
		DeleteReviewUC:      deleteReviewUC,

		GetStaticPageUC: getStaticPageUC,

		AddFavUC:    addFavUC,
		RemoveFavUC: removeFavUC,
		GetFavUC:    getFavUC,

		GetUsersUC:          getUsersUC,
		GetPendingReviewsUC: getPendingReviewsUC,

		GenerateReportUC: generateReportUC,
	}

	gqlResolver := &resolvers.Resolver{
		PasswordChangeUC:     passwordChangeUC,
		ResendVerificationUC: resendVerificationUC, PasswordResetUC: passwordResetUC, ProfileUsers: userRepo,
		Logger: slog.Default(),

		RegisterUC:      registerUC,
		LoginUC:         loginUC,
		UpdateProfileUC: updateProfileUC,
		GetProfileUC:    getProfileUC,
		LogoutUC:        logoutUC,
		ModerateUserUC:  moderateUserUC,
		VerifyContactUC: verifyContactUC,
		Enable2FAUC:     enable2FAUC,
		Verify2FAUC:     verify2FALoginUC,

		GetCountriesUC:        getCountriesUC,
		GetCountryUC:          getCountryUC,
		GetCitiesUC:           getCitiesUC,
		GetCityUC:             getCityUC,
		SearchCitiesUC:        searchCitiesUC,
		GetDistrictsUC:        getDistrictsUC,
		GetTransportNodesUC:   getTransportNodesUC,
		GetPlaceUC:            getPlaceUC,
		GetPlacesByCityUC:     getPlacesByCityUC,
		GetPlacesByCategoryUC: getPlacesByCategoryUC,
		GetHolidaysUC:         getHolidays,

		CreateTripUC:          createTripUC,
		GetTripUC:             getTripUC,
		GetUserTripsUC:        getUserTripsUC,
		AddPlaceToTripUC:      addPlaceToTripUC,
		RemovePlaceFromTripUC: removePlaceFromTripUC,
		UpdateTripUC:          updateTripUC,
		DeleteTripUC:          deleteTripUC,

		CreateReviewUC:      createReviewUC,
		GetReviewsByPlaceUC: getReviewsByPlaceUC,
		GetUserReviewsUC:    getUserReviewsUC,
		ModerateReviewUC:    moderateReviewUC,
		DeleteReviewUC:      deleteReviewUC,

		GetStaticPageUC: getStaticPageUC,

		AddFavUC:    addFavUC,
		RemoveFavUC: removeFavUC,
		GetFavUC:    getFavUC,

		GetUsersUC:          getUsersUC,
		GetPendingReviewsUC: getPendingReviewsUC,

		GenerateReportUC: generateReportUC,
	}

	workerCtx, stopWorker := context.WithCancel(ctx)
	workerDone := make(chan struct{})
	worker := notification.NewWorker(notificationRepo, verificationCrypto, emailNotifier, slog.Default())
	worker.ConfigureSMS(smsSender)
	go func() { defer close(workerDone); worker.Run(workerCtx) }()
	defer func() { stopWorker(); <-workerDone }()

	if flag.NArg() > 0 {
		cli.RunCommandLine(flag.Args())
		return
	}
	if interactive {
		cli.RunInteractive()
		return
	}

	server := delivery.NewServer(
		registerUC, verifyContactUC, loginUC, logoutUC,
		enable2FAUC, verify2FALoginUC, getProfileUC, updateProfileUC, uploadAvatarUC,
		moderateUserUC,
		getCountriesUC, getCountryUC, getCitiesUC, getCityUC, searchCitiesUC,
		getDistrictsUC, getTransportNodesUC, getPlacesByCityUC, getPlacesByCategoryUC, getPlaceUC,
		createTripUC, getTripUC, getUserTripsUC, updateTripUC, deleteTripUC,
		addPlaceToTripUC, removePlaceFromTripUC,
		createReviewUC, getReviewsByPlaceUC, getUserReviewsUC, deleteReviewUC, moderateReviewUC,
		getStaticPageUC, generateReportUC, getUsersUC, getPendingReviewsUC,
		addFavUC, removeFavUC, getFavUC, getHolidays,
		cfg,
	)

	server.ConfigureAuth(sessions, sessionHTTP, resendVerificationUC, passwordResetUC, userRepo)
	server.ConfigurePasswordChange(passwordChangeUC)
	router := delivery.NewRouter(server, gqlResolver, sessions)
	routerA := middleware.YAMLResponseMiddleware(router)

	srv := &http.Server{
		Addr:         ":8080",
		Handler:      clientIPResolver.Wrap(routerA),
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	go func() {
		slog.Info("starting server on :8080")
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server failed", "error", err)
			os.Exit(1)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	slog.Info("shutting down server...")
	ctxShutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctxShutdown); err != nil {
		slog.Error("server forced shutdown", "error", err)
	}

	slog.Info("server stopped")
}

type CLI struct {
	ctx    context.Context
	logger *slog.Logger
	token  string

	passwordProof, passwordChallenge string
	PasswordChangeUC                 *auth.PasswordChangeUseCase
	RegisterUC                       *auth.RegisterUserUseCase
	LoginUC                          *auth.LoginUseCase
	UpdateProfileUC                  *auth.UpdateUserProfileUseCase
	GetProfileUC                     *auth.GetUserProfileUseCase
	LogoutUC                         *auth.LogoutUseCase
	ModerateUserUC                   *auth.ModerateUserUsecase
	VerifyContactUC                  *auth.VerifyContactUseCase
	Enable2FAUC                      *auth.EnableTwoFactorUseCase
	TOTPBootstrap                    *auth.TOTPBootstrap
	Verify2FAUC                      *auth.VerifyTwoFactorLoginUseCase
	UploadAvatarUC                   *auth.UploadAvatarUseCase

	GetCountriesUC        *catalog.GetCountriesUseCase
	GetCountryUC          *catalog.GetCountryUseCase
	GetCitiesUC           *catalog.GetCitiesByCountryUseCase
	GetCityUC             *catalog.GetCityUseCase
	SearchCitiesUC        *catalog.SearchCitiesUseCase
	GetDistrictsUC        *catalog.GetDistrictsByCityUseCase
	GetTransportNodesUC   *catalog.GetTransportNodesByCityUseCase
	GetPlaceUC            *catalog.GetPlaceUseCase
	GetPlacesByCityUC     *catalog.GetPlacesByCityUseCase
	GetPlacesByCategoryUC *catalog.GetPlacesByCategoryUseCase
	GetHolidaysUC         *catalog.GetHolidaysByDateUseCase

	CreateTripUC          *planner.CreateTripUseCase
	GetTripUC             *planner.GetTripUseCase
	GetUserTripsUC        *planner.GetUserTripsUseCase
	AddPlaceToTripUC      *planner.AddPlaceToTripUseCase
	RemovePlaceFromTripUC *planner.RemovePlaceFromTripUseCase
	UpdateTripUC          *planner.UpdateTripUseCase
	DeleteTripUC          *planner.DeleteTripUseCase

	CreateReviewUC      *review.CreateReviewUseCase
	GetReviewsByPlaceUC *review.GetReviewsByPlaceUseCase
	GetUserReviewsUC    *review.GetUserReviewsUseCase
	ModerateReviewUC    *review.ModerateReviewUseCase
	DeleteReviewUC      *review.DeleteReviewUseCase

	GetStaticPageUC *content.GetStaticPageByIDUseCase

	AddFavUC    *favourites.AddFavouriteUseCase
	RemoveFavUC *favourites.RemoveFavouriteUseCase
	GetFavUC    *favourites.GetFavouritesUseCase

	GetUsersUC          *admin.GetUsersUseCase
	GetPendingReviewsUC *admin.GetPendingReviewsUseCase

	GenerateReportUC *analytics.GenerateReportUseCase
}

func (c *CLI) RunInteractive() {
	scanner := bufio.NewScanner(os.Stdin)
	fmt.Println("GeoGuide CLI (interactive mode). Type 'help' for commands, 'exit' to quit.")
	for {
		fmt.Print("> ")
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				fmt.Fprintf(os.Stderr, "input error: %v\n", err)
			}
			return
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		cmd, args := parseCommandLine(line)
		if cmd == "exit" || cmd == "quit" {
			return
		}
		c.dispatch(cmd, args)
	}
}

func (c *CLI) RunCommandLine(args []string) {
	if len(args) == 0 {
		fmt.Println("No command provided. Use -i for interactive mode or 'help'.")
		os.Exit(1)
	}
	if args[0] == "login" || args[0] == "verify_2fa" || args[0] == "enable_2fa" || args[0] == "recover_2fa" || strings.HasPrefix(args[0], "password_change") {
		fmt.Fprintln(os.Stderr, "Use interactive mode for authentication and password change; credentials are kept in memory.")
		os.Exit(1)
	}
	c.dispatch(args[0], args[1:])
}

func (c *CLI) dispatch(cmd string, args []string) {
	switch cmd {
	case "":
		return
	case "help":
		printHelp()

	case "register":
		c.cmdRegister(args)
	case "login":
		c.cmdLogin(args)
	case "verify":
		c.cmdVerify(args)
	case "profile":
		c.cmdProfile(args)
	case "update_profile":
		c.cmdUpdateProfile(args)
	case "upload_avatar":
		c.cmdUploadAvatar(args)
	case "password_change_start":
		c.cmdPasswordChangeStart(args)
	case "password_change_verify":
		c.cmdPasswordChangeVerify(args)
	case "password_change":
		c.cmdPasswordChange(args)
	case "password_change_cancel":
		c.passwordProof, c.passwordChallenge = "", ""
		fmt.Println("Password change cancelled locally.")
	case "logout":
		c.cmdLogout(args)
	case "moderate_user":
		c.cmdModerateUser(args)
	case "enable_2fa":
		c.cmdEnable2FA(args, false)
	case "recover_2fa":
		c.cmdEnable2FA(args, true)
	case "verify_2fa":
		c.cmdVerify2FA(args)

	case "countries":
		c.cmdCountries(args)
	case "country":
		c.cmdCountry(args)
	case "cities":
		c.cmdCities(args)
	case "city":
		c.cmdCity(args)
	case "search_cities":
		c.cmdSearchCities(args)
	case "districts":
		c.cmdDistricts(args)
	case "transport_nodes":
		c.cmdTransportNodes(args)
	case "place":
		c.cmdPlace(args)
	case "places_by_city":
		c.cmdPlacesByCity(args)
	case "places_by_category":
		c.cmdPlacesByCategory(args)
	case "holidays":
		c.cmdHolidays(args)

	case "create_trip":
		c.cmdCreateTrip(args)
	case "get_trip":
		c.cmdGetTrip(args)
	case "user_trips":
		c.cmdUserTrips(args)
	case "add_place_to_trip":
		c.cmdAddPlaceToTrip(args)
	case "remove_place_from_trip":
		c.cmdRemovePlaceFromTrip(args)
	case "update_trip":
		c.cmdUpdateTrip(args)
	case "delete_trip":
		c.cmdDeleteTrip(args)

	case "create_review":
		c.cmdCreateReview(args)
	case "reviews_by_place":
		c.cmdReviewsByPlace(args)
	case "user_reviews":
		c.cmdUserReviews(args)
	case "moderate_review":
		c.cmdModerateReview(args)
	case "delete_review":
		c.cmdDeleteReview(args)
	case "pending_reviews":
		c.cmdPendingReviews(args)

	case "get_page":
		c.cmdGetPage(args)

	case "add_favourite":
		c.cmdAddFavourite(args)
	case "remove_favourite":
		c.cmdRemoveFavourite(args)
	case "favourites":
		c.cmdFavourites(args)

	case "users":
		c.cmdUsers(args)

	case "report":
		c.cmdReport(args)

	default:
		fmt.Printf("Unknown command: %s\n", cmd)
	}
}

func (c *CLI) cmdRegister(args []string) {
	if len(args) != 2 {
		fmt.Println("Usage: register <username> <email>")
		return
	}
	req := dto.RegisterUserRequest{Username: args[0], Email: args[1]}
	resp, err := c.RegisterUC.Execute(c.ctx, req)
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("Registered user: %s (ID: %s). Verification queued. Challenge: %s\n", resp.Username, resp.ID, resp.VerificationID)
}

func (c *CLI) cmdLogin(args []string) {
	if len(args) < 2 {
		fmt.Println("Usage: login <username|email> <password>")
		return
	}
	req := dto.LoginUserRequest{Identifier: args[0], Password: args[1]}
	c.passwordProof, c.passwordChallenge = "", ""
	resp, err := c.LoginUC.ExecuteResult(c.ctx, req, "", "")
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	if resp.RequiresPasswordChange {
		c.token, c.passwordProof = "", resp.PasswordChangeProof
		fmt.Println("Password change required. Next: password_change <new_password>")
		return
	}
	if resp.RequiresTwoFactor {
		c.token = ""
		fmt.Printf("Two-factor authentication required (%s). Challenge ID: %s\n", resp.SecondFactorMethod, resp.ChallengeID)
		return
	}
	c.token = resp.Token
	fmt.Printf("Logged in as %s. Session saved in memory.\n", resp.Username)
}

func (c *CLI) cmdVerify(args []string) {
	if len(args) < 3 {
		fmt.Println("Usage: verify <verification_id> <code> <new_password>")
		return
	}
	userID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	req := dto.VerifyContactRequest{
		VerificationID: userID, Code: args[1], NewPassword: args[2],
	}
	if err := c.VerifyContactUC.Execute(c.ctx, req); err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Println("Contact verified successfully")
}

func (c *CLI) cmdProfile(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: profile <user_id>")
		return
	}
	userID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	resp, err := c.GetProfileUC.Execute(c.ctx, dto.GetUserProfileRequest{UserID: domain.UserID(userID)})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("User profile:\n  ID: %s\n  Username: %s\n  Email: %s\n  Phone: %s\n  Registered: %s\n  Birth Date: %s\n  Country: %s\n  Avatar: %s\n  Categories: %v\n  Role: %s\n  Blocked: %t\n",
		resp.ID, resp.Username, resp.Email, resp.Phone, resp.RegisteredAt, resp.BirthDate,
		resp.CountryOfResidence, resp.AvatarURL, resp.FavoriteCategories, resp.Role, resp.IsBlocked)
}

func (c *CLI) cmdUpdateProfile(args []string) {
	token := c.token
	if len(args) > 0 && !strings.Contains(args[0], "=") {
		token, args = args[0], args[1:]
	}
	if token == "" || len(args) == 0 {
		fmt.Println("Usage: update_profile [token] field=value [field=value...] (login first if token omitted)")
		fmt.Println("Fields: username, phone, country, avatar_url, birth_date, categories (comma-sep)")
		return
	}
	req := dto.UpdateUserProfileRequest{Token: token}
	for _, kv := range args {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) != 2 {
			continue
		}
		k, v := parts[0], parts[1]
		switch k {
		case "username":
			req.Username = &v
		case "phone":
			req.Phone = &v
		case "country":
			req.CountryOfResidence = &v
		case "avatar_url":
			req.AvatarURL = &v
		case "birth_date":
			if t, err := time.Parse("2006-01-02", v); err == nil {
				req.BirthDate = &t
			}
		case "categories":
			req.FavoriteCategories = strings.Split(v, ",")
		}
	}
	if _, err := c.UpdateProfileUC.Execute(c.ctx, req); err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Println("Profile updated successfully")
}

func (c *CLI) cmdUploadAvatar(args []string) {
	if len(args) < 2 {
		fmt.Println("Usage: upload_avatar <user_id> <file_path>")
		return
	}
	userID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}

	path := args[1]
	f, err := os.Open(path)
	if err != nil {
		fmt.Printf("Cannot open file: %v\n", err)
		return
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		fmt.Printf("Cannot stat file: %v\n", err)
		return
	}
	if st.Size() > 5<<20 {
		fmt.Println("File too large (max 5 MB)")
		return
	}

	contentType := mime.TypeByExtension(filepath.Ext(path))
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	avatarURL, err := c.UploadAvatarUC.Execute(c.ctx, domain.UserID(userID), f, st.Size(), filepath.Base(path), contentType)
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("Avatar uploaded: %s\n", avatarURL)
}

func (c *CLI) cmdLogout(args []string) {
	c.passwordProof, c.passwordChallenge = "", ""
	token := c.token
	if len(args) > 0 {
		token = args[0]
	}
	if token == "" {
		fmt.Println("Not logged in. Use login first or provide a token.")
		return
	}
	resp, err := c.LogoutUC.Execute(c.ctx, dto.LogoutRequest{Token: token})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	if resp.Success && token == c.token {
		c.token = ""
	}
	fmt.Printf("Logged out: %v\n", resp.Success)
}

func (c *CLI) cmdModerateUser(args []string) {
	if len(args) < 4 {
		fmt.Println("Usage: moderate_user <user_id> <true|false> <reason> <moderator_id>")
		return
	}
	userID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	block, err := strconv.ParseBool(args[1])
	if err != nil {
		fmt.Println("Second arg must be true|false")
		return
	}
	moderatorID, err := uuid.Parse(args[3])
	if err != nil {
		fmt.Printf("Invalid moderator_id: %v\n", err)
		return
	}
	req := dto.ModerateUserRequest{
		UserID:      domain.UserID(userID),
		Block:       block,
		Reason:      args[2],
		ModeratorID: domain.UserID(moderatorID),
	}
	res, err := c.ModerateUserUC.Execute(c.ctx, req)
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("User moderation applied. IsBlocked=%v Reason=%s\n", res.IsBlocked, res.BlockReason)
}

// Initial enrollment is intentionally restricted to the trusted local CLI.
// Secrets are written only into an explicitly disclosed private 0600 setup file.
func (c *CLI) cmdEnable2FA(args []string, recovery bool) {
	if len(args) != 1 || !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) || c.TOTPBootstrap == nil {
		fmt.Println("Usage (interactive terminal only): enable_2fa or recover_2fa <user_id>")
		return
	}
	id, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Println("Invalid user ID")
		return
	}
	fmt.Print("Current account password: ")
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		fmt.Println("Unable to read password")
		return
	}
	var enrollment *auth.TOTPEnrollment
	if recovery {
		enrollment, err = c.TOTPBootstrap.StartRecovery(c.ctx, id, string(password))
	} else {
		enrollment, err = c.TOTPBootstrap.Start(c.ctx, id, string(password))
	}
	clear(password)
	if err != nil {
		fmt.Println("Enrollment rejected:", err)
		return
	}
	file, err := os.CreateTemp("", "geoguide-totp-*.txt")
	if err != nil {
		fmt.Println("Unable to create private setup file")
		return
	}
	path := file.Name()
	defer file.Close()
	if _, err = fmt.Fprintln(file, "GeoGuide TOTP setup URI (private):", enrollment.SetupURI()); err != nil || file.Sync() != nil {
		_ = file.Close()
		_ = os.Remove(path)
		fmt.Println("Unable to write private setup file")
		return
	}
	fmt.Println("Open this private setup file locally; do not share or log it:", path)
	fmt.Print("New authenticator code: ")
	code, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		fmt.Println("Unable to read code")
		return
	}
	var backup []byte
	if recovery {
		fmt.Print("Unused backup code: ")
		backup, err = term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Println()
		if err != nil {
			clear(code)
			clear(backup)
			_ = file.Close()
			_ = os.Remove(path)
			fmt.Println("Unable to read backup code")
			return
		}
		defer clear(backup)
	}
	saved := false
	save := func(codes []string) error {
		if _, err := fmt.Fprintln(file, "Backup codes (valid only if enrollment succeeds):"); err != nil {
			return err
		}
		for _, value := range codes {
			if _, err := fmt.Fprintln(file, value); err != nil {
				return err
			}
		}
		if err := file.Sync(); err != nil {
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
		saved = true
		return nil
	}
	if recovery {
		err = c.TOTPBootstrap.CompleteRecovery(c.ctx, enrollment, string(code), string(backup), save)
	} else {
		err = c.TOTPBootstrap.Complete(c.ctx, enrollment, string(code), save)
	}
	clear(code)
	if err != nil {
		if !saved {
			_ = file.Close()
			_ = os.Remove(path)
		} else {
			fmt.Println("Keep the private file until you establish whether enrollment committed; do not reuse it for another enrollment.")
		}
		fmt.Println("Enrollment failed:", err)
		return
	}
	c.token = ""
	c.passwordProof = ""
	c.passwordChallenge = ""
	fmt.Println("TOTP enabled. Save backup codes offline, delete the private setup file and sign in again after the authenticator code changes.")
}

func (c *CLI) cmdVerify2FA(args []string) {
	if len(args) < 2 {
		fmt.Println("Usage: verify_2fa <challenge_id> <code>")
		return
	}
	result, err := c.Verify2FAUC.ExecuteResult(c.ctx, dto.VerifyTwoFactorRequest{
		ChallengeID: args[0],
		Code:        args[1],
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	c.passwordProof, c.passwordChallenge = "", ""
	if result.PasswordChange != nil {
		c.token, c.passwordProof = "", result.PasswordChange.Secret
		fmt.Println("Password change required. Next: password_change <new_password>")
		return
	}
	c.token = result.Tokens.AccessToken
	fmt.Println("2FA successful. Session saved in memory.")
}

func (c *CLI) cmdPasswordChangeStart(args []string) {
	if c.token == "" || len(args) != 1 {
		fmt.Println("Sign in first. Usage: password_change_start <current_password>")
		return
	}
	c.passwordProof, c.passwordChallenge = "", ""
	result, err := c.PasswordChangeUC.Start(c.ctx, c.token, args[0])
	if err != nil {
		fmt.Println("Error: password change could not be started")
		return
	}
	if result.Proof != nil {
		c.passwordProof = result.Proof.Secret
		fmt.Println("Next: password_change <new_password>")
		return
	}
	c.passwordChallenge = result.ChallengeID
	fmt.Printf("Second factor method: %s\n", result.SecondFactorMethod)
	fmt.Println("Next: password_change_verify <code>")
}

func (c *CLI) cmdPasswordChangeVerify(args []string) {
	if c.token == "" || c.passwordChallenge == "" || len(args) != 1 {
		fmt.Println("Start password change first. Usage: password_change_verify <code>")
		return
	}
	proof, err := c.PasswordChangeUC.VerifyFactor(c.ctx, c.token, c.passwordChallenge, args[0])
	if err != nil {
		fmt.Println("Error: second factor rejected or unavailable")
		return
	}
	c.passwordChallenge, c.passwordProof = "", proof.Secret
	fmt.Println("Next: password_change <new_password>")
}

func (c *CLI) cmdPasswordChange(args []string) {
	if c.passwordProof == "" || len(args) != 1 {
		fmt.Println("Start password change or sign in first. Usage: password_change <new_password>")
		return
	}
	if err := c.PasswordChangeUC.Complete(c.ctx, c.token, c.passwordProof, args[0]); err != nil {
		fmt.Println("Error: password change failed. Retry or sign in again.")
		return
	}
	c.token, c.passwordProof, c.passwordChallenge = "", "", ""
	fmt.Println("Password changed. Sign in again.")
}

func (c *CLI) cmdCountries(args []string) {
	limit, offset := 100, 0
	if len(args) >= 1 {
		if n, err := strconv.Atoi(args[0]); err == nil {
			limit = n
		}
	}
	if len(args) >= 2 {
		if n, err := strconv.Atoi(args[1]); err == nil {
			offset = n
		}
	}
	resp, err := c.GetCountriesUC.Execute(c.ctx, dto.GetCountriesRequest{Limit: limit, Offset: offset})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("Found %d countries:\n", len(resp))
	for _, co := range resp {
		fmt.Printf("  ID: %s | Name: %s | Capital: %s | Area: %.2f | Pop: %d | Currency: %s | Language: %s | Phone: %s\n",
			co.ID, co.Name, co.Capital, co.Area, co.Population, co.Currency, co.Language, co.PhoneCode)
	}
}

func (c *CLI) cmdCountry(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: country <id>")
		return
	}
	id, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid ID: %v\n", err)
		return
	}
	resp, err := c.GetCountryUC.Execute(c.ctx, dto.GetCountryRequest{ID: domain.CountryID(id)})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("Country details:\n  ID: %s\n  Name: %s\n  Capital: %s (ID: %s)\n  Area: %.2f km²\n  Population: %d\n  GDP: %.2f\n  Currency: %s\n  Visa: %s\n  Description: %s\n  Safety: %s\n  Best season: %s\n  Language: %s\n  Phone: %s\n  Religion: %s\n  Image: %s\n  Holidays: %d\n",
		resp.ID, resp.Name, resp.CapitalName, resp.CapitalID, resp.Area, resp.Population, resp.GDP, resp.Currency,
		resp.VisaRequirements, resp.Description, resp.SafetyTips, resp.BestSeason, resp.Language, resp.PhoneCode,
		resp.Religion, resp.ImageURL, len(resp.Holidays))
	for i, h := range resp.Holidays {
		fmt.Printf("    %d. %s (%s) national=%t: %s\n", i+1, h.Name, h.Date.Format("2006-01-02"), h.IsNational, h.Description)
	}
}

func (c *CLI) cmdCities(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: cities <country_id> [limit] [offset]")
		return
	}
	countryID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid ID: %v\n", err)
		return
	}
	limit, offset := 100, 0
	if len(args) >= 2 {
		if n, err := strconv.Atoi(args[1]); err == nil {
			limit = n
		}
	}
	if len(args) >= 3 {
		if n, err := strconv.Atoi(args[2]); err == nil {
			offset = n
		}
	}
	resp, err := c.GetCitiesUC.Execute(c.ctx, dto.GetCitiesByCountryRequest{
		CountryID: domain.CountryID(countryID), Limit: limit, Offset: offset,
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Println("Cities in country:")
	for _, city := range resp {
		fmt.Printf("  ID: %s | Name: %s | Population: %d | Capital: %t | Timezone: %s | Coords: %s\n",
			city.ID, city.Name, city.Population, city.IsCapital, city.Timezone, city.Coordinates)
	}
}

func (c *CLI) cmdCity(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: city <id>")
		return
	}
	id, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid ID: %v\n", err)
		return
	}
	resp, err := c.GetCityUC.Execute(c.ctx, dto.GetCityRequest{ID: domain.CityID(id)})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("City:\n  ID: %s\n  Name: %s\n  Population: %d\n  Capital: %t\n  Coordinates: %.4f, %.4f\n  Description: %s\n  Timezone: %s\n  Travel tips: %s\n  Country ID: %s\n  Image: %s\n",
		resp.ID, resp.Name, resp.Population, resp.IsCapital,
		resp.Coordinates.Lat(), resp.Coordinates.Lng(),
		resp.Description, resp.Timezone, resp.TravelTips, resp.CountryID, resp.ImageURL)
}

func (c *CLI) cmdSearchCities(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: search_cities <query> [limit] [offset]")
		return
	}
	limit, offset := 20, 0
	if len(args) >= 2 {
		if n, err := strconv.Atoi(args[1]); err == nil {
			limit = n
		}
	}
	if len(args) >= 3 {
		if n, err := strconv.Atoi(args[2]); err == nil {
			offset = n
		}
	}
	resp, err := c.SearchCitiesUC.Execute(c.ctx, dto.SearchCitiesRequest{Query: args[0], Limit: limit, Offset: offset})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for _, city := range resp {
		fmt.Printf("  ID: %s | Name: %s | Population: %d | Coords: %s\n",
			city.ID, city.Name, city.Population, city.Coordinates)
	}
}

func (c *CLI) cmdDistricts(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: districts <city_id> [limit] [offset]")
		return
	}
	cityID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid ID: %v\n", err)
		return
	}
	limit, offset := 100, 0
	if len(args) >= 2 {
		if n, err := strconv.Atoi(args[1]); err == nil {
			limit = n
		}
	}
	if len(args) >= 3 {
		if n, err := strconv.Atoi(args[2]); err == nil {
			offset = n
		}
	}
	resp, err := c.GetDistrictsUC.Execute(c.ctx, dto.GetDistrictsByCityRequest{
		CityID: domain.CityID(cityID), Limit: limit, Offset: offset,
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for _, d := range resp {
		fmt.Printf("  ID: %s | Name: %s | Coords: %.4f,%.4f | City: %s\n",
			d.ID, d.Name, d.Coordinates.Lat(), d.Coordinates.Lng(), d.CityID)
	}
}

func (c *CLI) cmdTransportNodes(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: transport_nodes <city_id> [limit] [offset]")
		return
	}
	cityID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid ID: %v\n", err)
		return
	}
	limit, offset := 100, 0
	if len(args) >= 2 {
		if n, err := strconv.Atoi(args[1]); err == nil {
			limit = n
		}
	}
	if len(args) >= 3 {
		if n, err := strconv.Atoi(args[2]); err == nil {
			offset = n
		}
	}
	resp, err := c.GetTransportNodesUC.Execute(c.ctx, dto.GetTransportNodesByCityRequest{
		CityID: domain.CityID(cityID), Limit: limit, Offset: offset,
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for _, n := range resp {
		fmt.Printf("  ID: %s | Type: %s | Name: %s | Address: %s | Coords: %.4f,%.4f\n",
			n.ID, n.NodeType, n.Name, n.Address, n.Coordinates.Lat(), n.Coordinates.Lng())
	}
}

func (c *CLI) cmdPlace(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: place <id>")
		return
	}
	id, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid ID: %v\n", err)
		return
	}
	resp, err := c.GetPlaceUC.Execute(c.ctx, dto.GetPlaceRequest{ID: domain.PlaceID(id)})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("Place details:\n  ID: %s\n  Name: %s\n  Category: %s\n  Description: %s\n  Coordinates: %s\n  Address: %s\n  Hours: %s\n  Price: %s\n  Duration: %d min\n  Rating: %.2f (%d reviews)\n  Phone: %s\n  Website: %s\n  City: %s (ID: %s)\n  District: %s (ID: %s)\n  Image: %s\n  Reviews: %d\n",
		resp.ID, resp.Name, resp.Category, resp.Description, resp.Coordinates, resp.Address, resp.OpeningHours,
		resp.PriceInfo, resp.AvgVisitDurationMin, resp.AvgRating, resp.ReviewsCount, resp.ContactPhone, resp.Website,
		resp.CityName, resp.CityID, resp.DistrictName, resp.DistrictID, resp.ImageURL, len(resp.Reviews))
	for i, r := range resp.Reviews {
		fmt.Printf("    %d. Rating: %d | User: %s | Date: %s | Approved: %t | Comment: %s\n",
			i+1, r.Rating, r.Username, r.VisitDate, r.IsApproved, r.Comment)
	}
}

func (c *CLI) cmdPlacesByCity(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: places_by_city <city_id> [category] [limit] [offset] [sortBy]")
		return
	}
	cityID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid ID: %v\n", err)
		return
	}
	req := dto.GetPlacesByCityRequest{
		CityID: domain.CityID(cityID),
		Limit:  100,
	}
	if len(args) >= 2 {
		req.Category = args[1]
	}
	if len(args) >= 3 {
		if n, err := strconv.Atoi(args[2]); err == nil {
			req.Limit = n
		}
	}
	if len(args) >= 4 {
		if n, err := strconv.Atoi(args[3]); err == nil {
			req.Offset = n
		}
	}
	if len(args) >= 5 {
		req.SortBy = args[4]
	}
	resp, err := c.GetPlacesByCityUC.Execute(c.ctx, req)
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for _, p := range resp {
		fmt.Printf("  ID: %s | Name: %s | Category: %s | Rating: %.2f | Reviews: %d\n",
			p.ID, p.Name, p.Category, p.AvgRating, p.ReviewsCount)
	}
}

func (c *CLI) cmdPlacesByCategory(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: places_by_category <category> [limit] [offset]")
		return
	}
	limit, offset := 100, 0
	if len(args) >= 2 {
		if n, err := strconv.Atoi(args[1]); err == nil {
			limit = n
		}
	}
	if len(args) >= 3 {
		if n, err := strconv.Atoi(args[2]); err == nil {
			offset = n
		}
	}
	resp, err := c.GetPlacesByCategoryUC.Execute(c.ctx, dto.GetPlacesByCategoryRequest{
		Category: args[0], Limit: limit, Offset: offset,
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for _, p := range resp {
		fmt.Printf("  ID: %s | Name: %s | Rating: %.2f | Reviews: %d\n",
			p.ID, p.Name, p.AvgRating, p.ReviewsCount)
	}
}

func (c *CLI) cmdHolidays(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: holidays <YYYY-MM-DD>")
		return
	}
	date, err := time.Parse("2006-01-02", args[0])
	if err != nil {
		fmt.Printf("Invalid date: %v\n", err)
		return
	}
	resp, err := c.GetHolidaysUC.Execute(c.ctx, dto.GetHolidaysByDateRequest{Date: date})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for _, h := range resp {
		fmt.Printf("  %s | Date: %s | National: %t | %s\n",
			h.Name, h.Date.Format("2006-01-02"), h.IsNational, h.Description)
	}
}

func (c *CLI) cmdCreateTrip(args []string) {
	if len(args) < 5 {
		fmt.Println(`Usage: create_trip <title> <start_date> <end_date> <budget> <user_id> [notes]`)
		return
	}
	startDate, err := time.Parse("2006-01-02", args[1])
	if err != nil {
		fmt.Printf("Invalid start_date: %v\n", err)
		return
	}
	endDate, err := time.Parse("2006-01-02", args[2])
	if err != nil {
		fmt.Printf("Invalid end_date: %v\n", err)
		return
	}
	budget, err := strconv.ParseFloat(args[3], 64)
	if err != nil {
		fmt.Printf("Invalid budget: %v\n", err)
		return
	}
	userID, err := uuid.Parse(args[4])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	req := dto.CreateTripRequest{
		Title:     args[0],
		StartDate: startDate,
		EndDate:   endDate,
		Budget:    budget,
		UserID:    domain.UserID(userID),
	}
	if len(args) >= 6 {
		req.Notes = args[5]
	}
	resp, err := c.CreateTripUC.Execute(c.ctx, req)
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("Trip created:\n  ID: %s\n  Title: %s\n  Dates: %s – %s\n  Budget: %.2f\n  Status: %s\n",
		resp.ID, resp.Title, resp.StartDate, resp.EndDate, resp.Budget, resp.Status)
}

func (c *CLI) cmdGetTrip(args []string) {
	if len(args) < 2 {
		fmt.Println("Usage: get_trip <trip_id> <user_id>")
		return
	}
	tripID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid trip_id: %v\n", err)
		return
	}
	userID, err := uuid.Parse(args[1])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	resp, err := c.GetTripUC.Execute(c.ctx, dto.GetTripRequest{
		TripID: domain.TripID(tripID),
		UserID: domain.UserID(userID),
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("Trip:\n  ID: %s\n  Title: %s\n  Dates: %s – %s\n  Budget: %.2f\n  Status: %s\n  Notes: %s\n  Places: %d\n",
		resp.ID, resp.Title, resp.StartDate, resp.EndDate, resp.Budget, resp.Status, resp.Notes, len(resp.Places))
	for i, p := range resp.Places {
		fmt.Printf("    %d. Day %d | Place ID: %s | Arrival: %s | Duration: %d min | Status: %s | Cost: %.2f | Notes: %s\n",
			i+1, p.DayNumber, p.PlaceID, p.ArrivalTime, p.DurationMin, p.VisitStatus, p.ActualCost, p.Notes)
	}
}

func (c *CLI) cmdUserTrips(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: user_trips <user_id>")
		return
	}
	userID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	resp, err := c.GetUserTripsUC.Execute(c.ctx, dto.GetUserTripsRequest{UserID: domain.UserID(userID)})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for _, t := range resp {
		fmt.Printf("  ID: %s | %s | %s – %s | %s\n", t.ID, t.Title, t.StartDate, t.EndDate, t.Status)
	}
}

func (c *CLI) cmdAddPlaceToTrip(args []string) {
	if len(args) < 5 {
		fmt.Println("Usage: add_place_to_trip <trip_id> <place_id> <day_number> <duration_min> <user_id> [arrival_RFC3339] [notes]")
		return
	}
	tripID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid trip_id: %v\n", err)
		return
	}
	placeID, err := uuid.Parse(args[1])
	if err != nil {
		fmt.Printf("Invalid place_id: %v\n", err)
		return
	}
	day, err := strconv.Atoi(args[2])
	if err != nil {
		fmt.Printf("Invalid day: %v\n", err)
		return
	}
	dur, err := strconv.Atoi(args[3])
	if err != nil {
		fmt.Printf("Invalid duration: %v\n", err)
		return
	}
	userID, err := uuid.Parse(args[4])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	req := dto.AddPlaceToTripRequest{
		TripID:      domain.TripID(tripID),
		PlaceID:     domain.PlaceID(placeID),
		DayNumber:   day,
		DurationMin: dur,
		UserID:      domain.UserID(userID),
	}
	if len(args) >= 6 && args[5] != "" {
		if t, err := time.Parse(time.RFC3339, args[5]); err == nil {
			req.ArrivalTime = &t
		}
	}
	if len(args) >= 7 {
		req.Notes = args[6]
	}
	if err := c.AddPlaceToTripUC.Execute(c.ctx, req); err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Println("Place added to trip successfully")
}

func (c *CLI) cmdRemovePlaceFromTrip(args []string) {
	if len(args) < 3 {
		fmt.Println("Usage: remove_place_from_trip <trip_id> <place_id> <user_id>")
		return
	}
	tripID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid trip_id: %v\n", err)
		return
	}
	placeID, err := uuid.Parse(args[1])
	if err != nil {
		fmt.Printf("Invalid place_id: %v\n", err)
		return
	}
	userID, err := uuid.Parse(args[2])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	req := dto.RemovePlaceFromTripRequest{
		TripID:  domain.TripID(tripID),
		PlaceID: domain.PlaceID(placeID),
		UserID:  domain.UserID(userID),
	}
	if err := c.RemovePlaceFromTripUC.Execute(c.ctx, req); err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Println("Place removed from trip successfully")
}

func (c *CLI) cmdUpdateTrip(args []string) {
	if len(args) < 2 {
		fmt.Println("Usage: update_trip <trip_id> <user_id> [title] [start_date] [end_date] [budget] [status] [notes]")
		return
	}
	tripID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid trip_id: %v\n", err)
		return
	}
	userID, err := uuid.Parse(args[1])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	req := dto.UpdateTripRequest{
		TripID: domain.TripID(tripID),
		UserID: domain.UserID(userID),
	}
	if len(args) > 2 && args[2] != "" {
		req.Title = &args[2]
	}
	if len(args) > 3 && args[3] != "" {
		if t, err := time.Parse("2006-01-02", args[3]); err == nil {
			req.StartDate = &t
		}
	}
	if len(args) > 4 && args[4] != "" {
		if t, err := time.Parse("2006-01-02", args[4]); err == nil {
			req.EndDate = &t
		}
	}
	if len(args) > 5 && args[5] != "" {
		if b, err := strconv.ParseFloat(args[5], 64); err == nil {
			req.Budget = &b
		}
	}
	if len(args) > 6 && args[6] != "" {
		req.Status = &args[6]
	}
	if len(args) > 7 && args[7] != "" {
		req.Notes = &args[7]
	}
	if err := c.UpdateTripUC.Execute(c.ctx, req); err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Println("Trip updated successfully")
}

func (c *CLI) cmdDeleteTrip(args []string) {
	if len(args) < 2 {
		fmt.Println("Usage: delete_trip <trip_id> <user_id>")
		return
	}
	id, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid trip_id: %v\n", err)
		return
	}
	uid, err := uuid.Parse(args[1])
	if err != nil {
		fmt.Println("Invalid user_id")
		return
	}
	if err := c.DeleteTripUC.Execute(c.ctx, dto.DeleteTripRequest{TripID: domain.TripID(id), UserID: domain.UserID(uid)}); err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Println("Trip deleted successfully")
}

func (c *CLI) cmdCreateReview(args []string) {
	if len(args) < 5 {
		fmt.Println(`Usage: create_review <user_id> <place_id> <rating> <comment> <visit_date> [image_url]`)
		return
	}
	userID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	placeID, err := uuid.Parse(args[1])
	if err != nil {
		fmt.Printf("Invalid place_id: %v\n", err)
		return
	}
	rating, err := strconv.Atoi(args[2])
	if err != nil || rating < 1 || rating > 5 {
		fmt.Println("Rating must be 1..5")
		return
	}
	visitDate, err := time.Parse("2006-01-02", args[4])
	if err != nil {
		fmt.Printf("Invalid visit_date: %v\n", err)
		return
	}
	req := dto.CreateReviewRequest{
		UserID:    domain.UserID(userID),
		PlaceID:   domain.PlaceID(placeID),
		Rating:    rating,
		Comment:   args[3],
		VisitDate: visitDate,
	}
	if len(args) >= 6 {
		req.ImageURL = args[5]
	}
	resp, err := c.CreateReviewUC.Execute(c.ctx, req)
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("Review created: ID=%s Rating=%d Moderated=%t Approved=%t\n",
		resp.ID, resp.Rating, resp.IsModerated, resp.IsApproved)
}

func (c *CLI) cmdReviewsByPlace(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: reviews_by_place <place_id> [onlyApproved:true|false] [limit] [offset]")
		return
	}
	placeID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid place_id: %v\n", err)
		return
	}
	onlyApproved := false
	limit, offset := 50, 0
	if len(args) >= 2 {
		if b, err := strconv.ParseBool(args[1]); err == nil {
			onlyApproved = b
		}
	}
	if len(args) >= 3 {
		if n, err := strconv.Atoi(args[2]); err == nil {
			limit = n
		}
	}
	if len(args) >= 4 {
		if n, err := strconv.Atoi(args[3]); err == nil {
			offset = n
		}
	}
	resp, err := c.GetReviewsByPlaceUC.Execute(c.ctx, dto.GetReviewsByPlaceRequest{
		PlaceID: domain.PlaceID(placeID), OnlyApproved: onlyApproved, Limit: limit, Offset: offset,
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for _, r := range resp {
		fmt.Printf("  ID: %s | Rating: %d | User: %s | Date: %s | Approved: %t | Comment: %s\n",
			r.ID, r.Rating, r.Username, r.VisitDate, r.IsApproved, r.Comment)
	}
}

func (c *CLI) cmdUserReviews(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: user_reviews <user_id> [limit] [offset]")
		return
	}
	userID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	limit, offset := 50, 0
	if len(args) >= 2 {
		if n, err := strconv.Atoi(args[1]); err == nil {
			limit = n
		}
	}
	if len(args) >= 3 {
		if n, err := strconv.Atoi(args[2]); err == nil {
			offset = n
		}
	}
	resp, err := c.GetUserReviewsUC.Execute(c.ctx, dto.GetUserReviewsRequest{
		UserID: domain.UserID(userID), Limit: limit, Offset: offset,
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for _, r := range resp {
		fmt.Printf("  ID: %s | Place: %s (%s) | Rating: %d | Visit: %s | Approved: %t | Moderated: %t\n",
			r.ID, r.PlaceName, r.PlaceID, r.Rating, r.VisitDate, r.IsApproved, r.IsModerated)
	}
}

func (c *CLI) cmdModerateReview(args []string) {
	if len(args) < 4 {
		fmt.Println(`Usage: moderate_review <review_id> <true|false> <comment> <moderator_id>`)
		return
	}
	reviewID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid review_id: %v\n", err)
		return
	}
	approved, err := strconv.ParseBool(args[1])
	if err != nil {
		fmt.Println("Second arg must be true|false")
		return
	}
	modID, err := uuid.Parse(args[3])
	if err != nil {
		fmt.Printf("Invalid moderator_id: %v\n", err)
		return
	}
	resp, err := c.ModerateReviewUC.Execute(c.ctx, dto.ModerateReviewRequest{
		ReviewID:    domain.ReviewID(reviewID),
		Approved:    approved,
		Comment:     args[2],
		ModeratorID: domain.UserID(modID),
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("Review moderated: ID=%s Approved=%t Moderated=%t Comment=%s\n",
		resp.ID, resp.IsApproved, resp.IsModerated, resp.ModerationComment)
}

func (c *CLI) cmdDeleteReview(args []string) {
	if len(args) < 3 {
		fmt.Println("Usage: delete_review <review_id> <user_id> <isModerator:true|false>")
		return
	}
	reviewID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid review_id: %v\n", err)
		return
	}
	userID, err := uuid.Parse(args[1])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	isModerator, err := strconv.ParseBool(args[2])
	if err != nil {
		fmt.Println("Third arg must be true|false")
		return
	}
	resp, err := c.DeleteReviewUC.Execute(c.ctx, dto.DeleteReviewRequest{
		ReviewID:    domain.ReviewID(reviewID),
		UserID:      domain.UserID(userID),
		IsModerator: isModerator,
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("Review deleted: %v\n", resp.Success)
}

func (c *CLI) cmdPendingReviews(args []string) {
	limit, offset := 50, 0
	if len(args) >= 1 {
		if n, err := strconv.Atoi(args[0]); err == nil {
			limit = n
		}
	}
	if len(args) >= 2 {
		if n, err := strconv.Atoi(args[1]); err == nil {
			offset = n
		}
	}
	resp, err := c.GetPendingReviewsUC.Execute(c.ctx, dto.GetPendingReviewsRequest{
		Limit:       limit,
		Offset:      offset,
		IsModerator: true,
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for _, r := range resp.Reviews {
		fmt.Printf("  ID: %s | Rating: %d | User: %s | Visit: %s | Approved: %t | Comment: %s\n",
			r.GetId(), r.GetRating(), r.GetUsername(), r.GetVisitDate().Format("2006-01-02"),
			r.IsApproved(), r.GetComment())
	}
}

func (c *CLI) cmdGetPage(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: get_page <id>")
		return
	}
	id, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid ID: %v\n", err)
		return
	}
	resp, err := c.GetStaticPageUC.Execute(c.ctx, content.GetStaticPageByIDRequest{ID: domain.StaticPageID(id)})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Printf("Static page:\n  ID: %s\n  Slug: %s\n  Title: %s\n  Content: %s\n  Meta: %s\n  Image URL: %s\n  Image Alt: %s\n  Published: %t\n",
		resp.ID, resp.Slug, resp.Title, resp.Content, resp.MetaDesc, resp.ImageURL, resp.ImageAlt, resp.IsPublished)
}

func (c *CLI) cmdAddFavourite(args []string) {
	if len(args) < 2 {
		fmt.Println("Usage: add_favourite <user_id> <place_id>")
		return
	}
	userID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	placeID, err := uuid.Parse(args[1])
	if err != nil {
		fmt.Printf("Invalid place_id: %v\n", err)
		return
	}
	if err := c.AddFavUC.Execute(c.ctx, favourites.AddFavouriteRequest{
		UserID:  domain.UserID(userID),
		PlaceID: domain.PlaceID(placeID),
	}); err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Println("Place added to favourites")
}

func (c *CLI) cmdRemoveFavourite(args []string) {
	if len(args) < 2 {
		fmt.Println("Usage: remove_favourite <user_id> <place_id>")
		return
	}
	userID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	placeID, err := uuid.Parse(args[1])
	if err != nil {
		fmt.Printf("Invalid place_id: %v\n", err)
		return
	}
	if err := c.RemoveFavUC.Execute(c.ctx, favourites.RemoveFavouriteRequest{
		UserID:  domain.UserID(userID),
		PlaceID: domain.PlaceID(placeID),
	}); err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Println("Place removed from favourites")
}

func (c *CLI) cmdFavourites(args []string) {
	if len(args) < 1 {
		fmt.Println("Usage: favourites <user_id> [limit] [offset]")
		return
	}
	userID, err := uuid.Parse(args[0])
	if err != nil {
		fmt.Printf("Invalid user_id: %v\n", err)
		return
	}
	limit, offset := 100, 0
	if len(args) >= 2 {
		if n, err := strconv.Atoi(args[1]); err == nil {
			limit = n
		}
	}
	if len(args) >= 3 {
		if n, err := strconv.Atoi(args[2]); err == nil {
			offset = n
		}
	}
	resp, err := c.GetFavUC.Execute(c.ctx, favourites.GetFavouritesRequest{
		UserID: domain.UserID(userID), Limit: limit, Offset: offset,
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for _, p := range resp.Places {
		fmt.Printf("  ID: %s | Name: %s | Category: %s | Rating: %.2f | City: %s\n",
			p.GetId(), p.GetName(), p.GetCategory(), p.GetAvgRating(), p.GetCityName())
	}
}

func (c *CLI) cmdUsers(args []string) {
	limit, offset := 50, 0
	search := ""
	if len(args) >= 1 {
		if n, err := strconv.Atoi(args[0]); err == nil {
			limit = n
		} else {
			search = args[0]
		}
	}
	if len(args) >= 2 {
		if n, err := strconv.Atoi(args[1]); err == nil {
			offset = n
		}
	}
	if len(args) >= 3 {
		search = args[2]
	}
	resp, err := c.GetUsersUC.Execute(c.ctx, dto.GetUsersRequest{
		Limit: limit, Offset: offset, Search: search, IsModerator: true,
	})
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	for _, u := range resp.Users {
		fmt.Printf("  ID: %s | Username: %s | Email: %s | Role: %s | Blocked: %t | Registered: %s\n",
			u.GetId(), u.GetUsername(), u.GetEmail(), u.GetRole(), u.IsBlocked(), u.GetRegisteredAt().Format(time.RFC3339))
	}
}

func (c *CLI) cmdReport(args []string) {
	if len(args) < 2 {
		fmt.Println(`Usage: report <report_type> <format:json|csv> [date_from] [date_to] [limit]`)
		fmt.Println("  report_type: places | users | trips")
		return
	}
	req := dto.GenerateReportRequest{
		ReportType: args[0],
		Format:     domain.ReportFormat(args[1]),
		Options: domain.ReportOptions{
			IncludeHeaders: true,
			PrettyPrint:    args[1] == "json",
		},
		Limit: 1000,
	}
	if len(args) >= 3 {
		req.DateFrom = args[2]
	}
	if len(args) >= 4 {
		req.DateTo = args[3]
	}
	if len(args) >= 5 {
		if n, err := strconv.Atoi(args[4]); err == nil {
			req.Limit = n
		}
	}
	data, err := c.GenerateReportUC.Execute(c.ctx, req)
	if err != nil {
		fmt.Printf("Error: %v\n", err)
		return
	}
	fmt.Println(string(data))
}

func parseCommandLine(line string) (string, []string) {
	var args []string
	var current strings.Builder
	inQuote := false
	for _, r := range line {
		switch r {
		case '"':
			inQuote = !inQuote
		case ' ':
			if inQuote {
				current.WriteRune(r)
			} else if current.Len() > 0 {
				args = append(args, current.String())
				current.Reset()
			}
		default:
			current.WriteRune(r)
		}
	}
	if current.Len() > 0 {
		args = append(args, current.String())
	}
	if len(args) == 0 {
		return "", nil
	}
	return args[0], args[1:]
}

func printHelp() {
	fmt.Print(`GeoGuide CLI — available commands:

  === AUTH ===
  register <username> <email>
  login <username|email> <password> (interactive; session in memory)
  verify <verification_id> <code> <new_password>
  profile <user_id>
  update_profile [token] field=value [field=value...]
      fields: username, phone, country, avatar_url, birth_date, categories
  upload_avatar <user_id> <file_path>
  logout [token]
  moderate_user <user_id> <true|false> <reason> <moderator_id>
  enable_2fa <user_id> (trusted local interactive initial enrollment)
  recover_2fa <user_id> (trusted local recovery with password and unused backup code)
  password_change_start <current_password>
  password_change_verify <code>
  password_change <new_password>
  password_change_cancel
  verify_2fa <challenge_id> <code>

  === CATALOG ===
  countries [limit] [offset]
  country <id>
  cities <country_id> [limit] [offset]
  city <id>
  search_cities <query> [limit] [offset]
  districts <city_id> [limit] [offset]
  transport_nodes <city_id> [limit] [offset]
  place <id>
  places_by_city <city_id> [category] [limit] [offset] [sortBy]
  places_by_category <category> [limit] [offset]
  holidays <YYYY-MM-DD>

  === PLANNER ===
  create_trip <title> <start_date> <end_date> <budget> <user_id> [notes]
  get_trip <trip_id> <user_id>
  user_trips <user_id>
  add_place_to_trip <trip_id> <place_id> <day> <duration_min> <user_id> [arrival_RFC3339] [notes]
  remove_place_from_trip <trip_id> <place_id> <user_id>
  update_trip <trip_id> <user_id> [title] [start_date] [end_date] [budget] [status] [notes]
  delete_trip <trip_id> <user_id>

  === REVIEWS ===
  create_review <user_id> <place_id> <rating> <comment> <visit_date> [image_url]
  reviews_by_place <place_id> [true|false] [limit] [offset]
  user_reviews <user_id> [limit] [offset]
  moderate_review <review_id> <true|false> <comment> <moderator_id>
  delete_review <review_id> <user_id> <true|false>
  pending_reviews [limit] [offset]

  === CONTENT ===
  get_page <id>

  === FAVOURITES ===
  add_favourite <user_id> <place_id>
  remove_favourite <user_id> <place_id>
  favourites <user_id> [limit] [offset]

  === ADMIN ===
  users [limit] [offset] [search]

  === ANALYTICS ===
  report <report_type> <json|csv> [date_from] [date_to] [limit]

  === UTILITIES ===
  help
  exit | quit
`)
}
