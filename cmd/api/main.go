package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/Neratus/geoguide/internal/delivery"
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
	_ "github.com/jackc/pgx/v5/stdlib"
)

func main() {
	var configPath string
	var interactive bool
	var mode string

	flag.StringVar(&configPath, "config", "config/config.yaml", "path to config file")

	flag.BoolVar(&interactive, "i", true, "interactive mode")

	flag.StringVar(&mode, "mode", "serve", "application mode: serve, serve-readonly, migrate, seed, totp-rekey")

	flag.Parse()

	if err := validateStartupMode(mode); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}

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

	slog.Info(
		"Starting GeoGuide",
		"version", cfg.App.Version,
		"mode", mode,
		"config", configPath,
	)

	ctx := context.Background()
	if mode == "serve-readonly" {
		if err := runReadOnly(ctx, cfg); err != nil {
			slog.Error("read-only server failed", "error", err)
			os.Exit(1)
		}
		return
	}
	if mode == "migrate" {
		if err := runMigrationsOnly(cfg); err != nil {
			slog.Error("migrations failed", "error", err)
			os.Exit(1)
		}

		slog.Info("migrations completed")
		return
	}

	if mode == "totp-rekey" {
		if err := runTOTPRekey(ctx, cfg); err != nil {
			slog.Error("TOTP maintenance failed", "error", err)
			os.Exit(1)
		}
		return
	}
	domainLoader := domain.NewViperDomainLoader("config/domain_config.yaml")
	domainLoader.StartPolling(30 * time.Second)

	if mode == "seed" {
		if err := runDemoSeed(ctx, cfg); err != nil {
			slog.Error("demo seed failed", "error", err)
			os.Exit(1)
		}

		slog.Info("demo seed completed")
		return
	}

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
	verify2FALoginUC := auth.NewVerifyTwoFactorLoginUseCase(secondFactor, rateLimiter, authRateKey, slog.Default(), authTiming)
	getUsersUC := admin.NewGetUsersUseCase(userRepo, slog.Default())
	getPendingReviewsUC := admin.NewGetPendingReviewsUseCase(placeRepo, slog.Default())

	uploadAvatarUC := auth.NewUploadAvatarUseCase(userRepo, staticRepo, slog.Default())
	addFavUC := favourites.NewAddFavouriteUseCase(favouriteRepo, placeRepo, slog.Default())
	removeFavUC := favourites.NewRemoveFavouriteUseCase(favouriteRepo, slog.Default())
	getFavUC := favourites.NewGetFavouritesUseCase(favouriteRepo, slog.Default())

	getHolidays := catalog.NewGetHolidaysByDateUseCase(countryRepo, slog.Default())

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
	smsSender, err := sms.NewFromEnv()
	if err != nil {
		slog.Error("invalid SMS configuration")
		os.Exit(1)
	}
	if smsSender != nil {
		accountReader.ConfigureSMSFactors(rateLimiter, authRateKey)
	}
	phoneUC := auth.NewPhoneVerificationUseCase(verification, sessions, rateLimiter, authRateKey, smsSender != nil)
	phoneUC.ConfigureSecureChange(accountReader, passwordChangeUC)
	server.ConfigurePhoneVerification(phoneUC)
	factorEnrollmentUC := auth.NewFactorEnrollmentUseCase(accountReader, sessions, passwordChangeUC)
	server.ConfigureFactorEnrollment(factorEnrollmentUC)
	gqlResolver := &resolvers.Resolver{
		ResendVerificationUC: resendVerificationUC,
		PasswordChangeUC:     passwordChangeUC,
		PhoneVerificationUC:  phoneUC,
		FactorEnrollmentUC:   factorEnrollmentUC,
		PasswordResetUC:      passwordResetUC,
		ProfileUsers:         userRepo,
		Logger:               slog.Default(),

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

	router := delivery.NewRouter(server, gqlResolver, sessions)
	workerCtx, stopWorker := context.WithCancel(context.Background())
	workerDone := make(chan struct{})
	worker := notification.NewWorker(notificationRepo, verificationCrypto, emailNotifier, slog.Default())
	worker.ConfigureSMS(smsSender)
	go func() { defer close(workerDone); worker.Run(workerCtx) }()
	defer func() { stopWorker(); <-workerDone }()
	routerA := middleware.YAMLResponseMiddleware(router)

	srv := &http.Server{
		Addr:         ":8080",
		Handler:      delivery.WithInstance(clientIPResolver.Wrap(routerA), "rw"),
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
	defer signal.Stop(quit)
	<-quit

	slog.Info("shutting down server...")
	ctxShutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctxShutdown); err != nil {
		slog.Error("server forced shutdown", "error", err)
	}

	slog.Info("server stopped")
}

func validateStartupMode(mode string) error {
	switch mode {
	case "serve", "serve-readonly", "migrate", "seed", "totp-rekey":
		return nil
	default:
		return fmt.Errorf("unsupported application mode %q: expected serve, serve-readonly, migrate, seed or totp-rekey", mode)
	}
}
