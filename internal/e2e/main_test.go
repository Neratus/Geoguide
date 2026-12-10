package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html/template"
	"log"
	"log/slog"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/delivery"
	"github.com/Neratus/geoguide/internal/delivery/graphql/resolvers"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/jwt"
	ratelimiter "github.com/Neratus/geoguide/internal/pkg/ratelimit"
	"github.com/Neratus/geoguide/internal/pkg/security"
	"github.com/Neratus/geoguide/internal/repository"
	"github.com/Neratus/geoguide/internal/repository/config"
	user_repo "github.com/Neratus/geoguide/internal/repository/user"
	"github.com/Neratus/geoguide/internal/usecase/admin"
	"github.com/Neratus/geoguide/internal/usecase/auth"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/Neratus/geoguide/internal/usecase/catalog"
	"github.com/Neratus/geoguide/internal/usecase/favourites"
	"github.com/Neratus/geoguide/internal/usecase/planner"
	"github.com/Neratus/geoguide/internal/usecase/review"
	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/localstack"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

type noopNotifier struct{}

func (n *noopNotifier) Send(ctx context.Context, msg interfaces.NotifyMessage) error { return nil }
func (n *noopNotifier) SendTemplate(ctx context.Context, to, templateName string, data interface{}) error {
	return nil
}
func (n *noopNotifier) SendWelcomeEmail(ctx context.Context, to, username string) error { return nil }
func (n *noopNotifier) SendUserBlockedNotification(ctx context.Context, to, username, reason string) error {
	return nil
}
func (n *noopNotifier) SendUserUnblockedNotification(ctx context.Context, to, username string) error {
	return nil
}
func (n *noopNotifier) SendLoginNotification(ctx context.Context, to, username, ip, userAgent string) error {
	return nil
}
func (n *noopNotifier) SendVerificationEmail(ctx context.Context, to, code string) error { return nil }

type noopTaskQueue struct{}

func (q *noopTaskQueue) Publish(ctx context.Context, task interfaces.Task) error         { return nil }
func (q *noopTaskQueue) Subscribe(taskName string, handler interfaces.TaskHandler) error { return nil }
func (q *noopTaskQueue) Run(ctx context.Context) error                                   { return nil }
func (q *noopTaskQueue) Close() error                                                    { return nil }

func TestMain(m *testing.M) {
	if !isExternalMode() {
		if err := os.Chdir("../.."); err != nil {
			log.Fatalf("failed to chdir to project root: %v", err)
		}
	}
	log.Println("Starting GeoGuide E2E test suite...")
	code := m.Run()
	log.Println("GeoGuide E2E test suite finished.")
	os.Exit(code)
}

func isExternalMode() bool {
	return os.Getenv("E2E_MODE") == "external" || (os.Getenv("E2E_MODE") == "" && strings.TrimSpace(os.Getenv("E2E_APP_URL")) != "")
}

func startTestEnv(t *testing.T) testEnv {
	t.Helper()
	if mode := os.Getenv("E2E_MODE"); mode != "" && mode != "embedded" && mode != "external" {
		t.Fatal("invalid E2E_MODE")
	}
	if isExternalMode() {
		url := strings.TrimRight(os.Getenv("E2E_APP_URL"), "/")
		password := os.Getenv("E2E_TEST_PASSWORD")
		if url == "" || password == "" {
			t.Fatal("external E2E requires explicit E2E_APP_URL and E2E_TEST_PASSWORD")
		}
		origin := os.Getenv("E2E_AUTH_ORIGIN")
		if origin == "" {
			origin = url
		}
		return testEnv{appURL: url, password: password, origin: origin}
	}
	return startEmbeddedEnv(t)
}

func randomTestSecret(t *testing.T) string {
	t.Helper()
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal("cannot generate test secret")
	}
	return hex.EncodeToString(b[:])
}

func terminateTestContainer(t *testing.T, container testcontainers.Container) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := container.Terminate(ctx); err != nil {
		t.Error("failed to terminate disposable container")
	}
}

func startEmbeddedEnv(t *testing.T) testEnv {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)

	dbPassword, userPassword := randomTestSecret(t), randomTestSecret(t)
	postgresContainer, err := tcpostgres.Run(ctx,
		"postgres:15-alpine",
		tcpostgres.WithDatabase("geoguide_e2e"),
		tcpostgres.WithUsername("app_user"),
		tcpostgres.WithPassword(dbPassword),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(30*time.Second),
		),
	)
	if err != nil {
		t.Fatal("failed to start disposable postgres container")
	}
	t.Cleanup(func() { terminateTestContainer(t, postgresContainer) })

	localstackContainer, err := localstack.Run(ctx,
		"localstack/localstack:3.0.2",
		testcontainers.WithEnv(map[string]string{
			"LOCALSTACK_SERVICES": "s3",
			"DEBUG":               "0",
		}),
	)
	if err != nil {
		t.Fatalf("failed to start localstack container: %v", err)
	}
	t.Cleanup(func() { terminateTestContainer(t, localstackContainer) })

	redisContainer, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "redis:7-alpine",
			ExposedPorts: []string{"6379/tcp"},
			WaitingFor:   wait.ForListeningPort("6379/tcp"),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("failed to start Redis: %v", err)
	}

	t.Cleanup(func() { terminateTestContainer(t, redisContainer) })
	redisHost, err := redisContainer.Host(ctx)
	if err != nil {
		t.Fatalf("failed to get Redis host: %v", err)
	}

	redisPort, err := redisContainer.MappedPort(ctx, "6379/tcp")
	if err != nil {
		t.Fatalf("failed to get Redis mapped port: %v", err)
	}

	t.Logf("e2e: Redis endpoint = %s:%s", redisHost, redisPort.Port())

	host, err := localstackContainer.Host(ctx)
	if err != nil {
		t.Fatalf("failed to get localstack host: %v", err)
	}

	mappedPort, err := localstackContainer.MappedPort(ctx, "4566/tcp")
	if err != nil {
		t.Fatalf("failed to get localstack mapped port: %v", err)
	}

	endpoint := fmt.Sprintf("%s:%s", host, mappedPort.Port())

	if strings.TrimSpace(endpoint) == "" {
		t.Fatal("localstack endpoint is empty")
	}

	t.Logf("e2e: LocalStack endpoint = %q", endpoint)

	dbURL, err := postgresContainer.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal("failed to get disposable postgres connection settings")
	}

	if err := applyMigrations(dbURL); err != nil {
		t.Fatal("failed to apply migrations to disposable postgres")
	}
	log.Println("e2e: Database migrations applied successfully")

	tmpDir := t.TempDir()
	configPath := fmt.Sprintf("%s/config.yaml", tmpDir)
	parsed, err := pgx.ParseConfig(dbURL)
	if err != nil {
		t.Fatal("failed to parse disposable postgres connection settings")
	}

	tmpl, err := template.ParseFiles("internal/e2e/testdata/config_template.yaml")
	if err != nil {
		t.Fatalf("failed to parse config template: %v", err)
	}

	data := map[string]interface{}{
		"JWTSecret": randomTestSecret(t),
		"Host":      parsed.Host,
		"Port":      parsed.Port,
		"User":      parsed.User,
		"Password":  parsed.Password,
		"Database":  parsed.Database,
		"Endpoint":  endpoint,
		"RedisHost": redisHost,
		"RedisPort": func() int {
			p, err := strconv.Atoi(redisPort.Port())
			if err != nil {
				t.Fatalf("failed to parse Redis port %q: %v", redisPort.Port(), err)
			}
			return p
		}(),
	}

	var configContent bytes.Buffer
	if err := tmpl.Execute(&configContent, data); err != nil {
		t.Fatalf("failed to execute config template: %v", err)
	}

	if err := os.WriteFile(configPath, configContent.Bytes(), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, err := config.LoadFile(configPath)
	if err != nil {
		t.Fatal("failed to load disposable config")
	}

	effective, err := pgx.ParseConfig(cfg.PostgresConnString())
	if err != nil || effective.Host != parsed.Host || effective.Port != parsed.Port || effective.User != parsed.User || effective.Password != parsed.Password || effective.Database != parsed.Database || cfg.Database.PrimaryType != "postgres" || cfg.Database.CacheType != "redis" || cfg.Database.Redis.Host != redisHost || fmt.Sprint(cfg.Database.Redis.Port) != redisPort.Port() || cfg.Database.Minio.Endpoint != endpoint {
		t.Fatal("embedded E2E config was overridden; refusing to connect")
	}

	repos, err := repository.NewRepositories(cfg)
	if err != nil {
		t.Fatal("failed to init disposable repositories")
	}
	t.Cleanup(func() { repos.Close() })

	if err := SeedTestData(ctx, repos, userPassword); err != nil {
		t.Fatal("failed to seed disposable E2E data")
	}

	userRepo := repos.UserRepo
	sessionRepo := repos.SessionRepo
	placeRepo := repos.PlaceRepo
	cityRepo := repos.CityRepo
	countryRepo := repos.CountryRepo
	tripRepo := repos.TripRepo
	favouriteRepo := repos.FavouriteRepo
	staticRepo := repos.StaticRepo
	rateLimiter, err := ratelimiter.NewRateLimiter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	key := func() string {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			t.Fatal("cannot generate test key")
		}
		return base64.StdEncoding.EncodeToString(b[:])
	}
	otpKey, outboxKey, rateLimitKey := key(), key(), key()
	crypto, err := security.NewVerificationCryptoFromBase64(otpKey, outboxKey)
	if err != nil {
		t.Fatal(err)
	}
	rateKey, err := security.NewAuthRateKey(rateLimitKey, otpKey, outboxKey)
	if err != nil {
		t.Fatal(err)
	}
	verification, err := auth.NewVerificationService(repos.VerificationRepo, crypto)
	if err != nil {
		t.Fatal(err)
	}
	accountReader, err := user_repo.NewPostgresAuthAccountReader(repos.PostgresDB)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jwt.NewAccessSigner([]byte(randomTestSecret(t)))
	if err != nil {
		t.Fatal(err)
	}
	sessionStore, ok := sessionRepo.(interfaces.AuthSessionRepository)
	if !ok {
		t.Fatal("Redis sessions unavailable")
	}
	sessions, err := authsession.NewWithPasswordPolicy(sessionStore, accountReader, signer, accountReader, authsession.PasswordPolicy{})
	if err != nil {
		t.Fatal(err)
	}
	secondFactor, err := authsession.NewSecondFactor(accountReader, sessions)
	if err != nil {
		t.Fatal(err)
	}
	loginUC, err := auth.NewLoginUseCase(userRepo, sessions, secondFactor, &noopTaskQueue{}, slog.Default(), rateLimiter, rateKey, verification)
	if err != nil {
		t.Fatal(err)
	}
	logoutUC := auth.NewLogoutUseCase(sessions, slog.Default())
	resendUC := auth.NewResendVerificationUseCase(verification, rateLimiter, rateKey)
	changeUC, err := auth.NewPasswordChangeUseCase(sessions, secondFactor, rateLimiter, rateKey)
	if err != nil {
		t.Fatal(err)
	}
	resetUC := auth.NewPasswordResetUseCase(verification, rateLimiter, rateKey)
	policy, err := delivery.NewSessionHTTPPolicy("http://localhost", "false")
	if err != nil {
		t.Fatal(err)
	}

	registerUC := auth.NewRegisterUserUseCase(verification, slog.Default(), rateLimiter, rateKey)
	verifyUC := auth.NewVerifyContactUseCase(verification, rateLimiter, rateKey)
	enable2FAUC := auth.NewEnableTwoFactorUseCase(userRepo, slog.Default())
	verify2FAUC := auth.NewVerifyTwoFactorLoginUseCase(secondFactor, rateLimiter, rateKey, slog.Default())
	profileSessions := authsession.ProfileSessionAdapter{SessionRepository: sessionRepo, Service: sessions}
	getProfileUC := auth.NewGetUserProfileUseCase(userRepo, profileSessions, staticRepo, slog.Default())
	updateProfileUC := auth.NewUpdateUserProfileUseCase(userRepo, profileSessions, slog.Default())
	uploadAvatarUC := auth.NewUploadAvatarUseCase(userRepo, staticRepo, slog.Default())
	getCountriesUC := catalog.NewGetCountriesUseCase(countryRepo, cityRepo, staticRepo, slog.Default())
	getCountryUC := catalog.NewGetCountryUseCase(countryRepo, cityRepo, staticRepo, slog.Default())
	getCitiesUC := catalog.NewGetCitiesByCountryUseCase(cityRepo, staticRepo, slog.Default())
	getCityUC := catalog.NewGetCityUseCase(cityRepo, staticRepo, slog.Default())
	getPlaceUC := catalog.NewGetPlaceUseCase(placeRepo, userRepo, staticRepo, slog.Default())
	getPlacesByCityUC := catalog.NewGetPlacesByCityUseCase(placeRepo, staticRepo, slog.Default())
	createTripUC := planner.NewCreateTripUseCase(tripRepo, slog.Default())
	getTripUC := planner.NewGetTripUseCase(tripRepo, slog.Default())
	getUserTripsUC := planner.NewGetUserTripsUseCase(tripRepo, slog.Default())
	addPlaceToTripUC := planner.NewAddPlaceToTripUseCase(tripRepo, placeRepo, slog.Default())
	removePlaceFromTripUC := planner.NewRemovePlaceFromTripUseCase(tripRepo, slog.Default())
	updateTripUC := planner.NewUpdateTripUseCase(tripRepo, slog.Default())
	deleteTripUC := planner.NewDeleteTripUseCase(tripRepo, slog.Default())
	createReviewUC := review.NewCreateReviewUseCase(placeRepo, nil, nil, slog.Default())
	getReviewsByPlaceUC := review.NewGetReviewsByPlaceUseCase(placeRepo, slog.Default())
	getUserReviewsUC := review.NewGetUserReviewsUseCase(placeRepo, slog.Default())
	deleteReviewUC := review.NewDeleteReviewUseCase(placeRepo, slog.Default())
	moderateReviewUC := review.NewModerateReviewUseCase(placeRepo, userRepo, nil, nil, slog.Default())
	addFavUC := favourites.NewAddFavouriteUseCase(favouriteRepo, placeRepo, slog.Default())
	removeFavUC := favourites.NewRemoveFavouriteUseCase(favouriteRepo, slog.Default())
	getFavUC := favourites.NewGetFavouritesUseCase(favouriteRepo, slog.Default())
	getUsersUC := admin.NewGetUsersUseCase(userRepo, slog.Default())
	getPendingReviewsUC := admin.NewGetPendingReviewsUseCase(placeRepo, slog.Default())

	server := delivery.NewServer(
		registerUC, verifyUC,
		loginUC, logoutUC,
		enable2FAUC, verify2FAUC,
		getProfileUC, updateProfileUC, uploadAvatarUC,
		nil,
		getCountriesUC, getCountryUC, getCitiesUC, getCityUC, nil,
		nil, nil,
		getPlacesByCityUC, nil, getPlaceUC,
		createTripUC, getTripUC, getUserTripsUC, updateTripUC, deleteTripUC,
		addPlaceToTripUC, removePlaceFromTripUC,
		createReviewUC, getReviewsByPlaceUC, getUserReviewsUC, deleteReviewUC, moderateReviewUC,
		nil, nil,
		getUsersUC, getPendingReviewsUC,
		addFavUC, removeFavUC, getFavUC, nil,
		cfg,
	)

	gqlResolver := &resolvers.Resolver{
		ProfileUsers: userRepo, ResendVerificationUC: resendUC, PasswordResetUC: resetUC, PasswordChangeUC: changeUC,
		Logger: slog.Default(),

		RegisterUC:      registerUC,
		LoginUC:         loginUC,
		UpdateProfileUC: updateProfileUC,
		GetProfileUC:    getProfileUC,
		LogoutUC:        logoutUC,
		ModerateUserUC:  nil,
		VerifyContactUC: verifyUC,
		Enable2FAUC:     enable2FAUC,
		Verify2FAUC:     verify2FAUC,

		GetCountriesUC:        getCountriesUC,
		GetCountryUC:          getCountryUC,
		GetCitiesUC:           getCitiesUC,
		GetCityUC:             getCityUC,
		SearchCitiesUC:        nil,
		GetDistrictsUC:        nil,
		GetTransportNodesUC:   nil,
		GetPlaceUC:            getPlaceUC,
		GetPlacesByCityUC:     getPlacesByCityUC,
		GetPlacesByCategoryUC: nil,
		GetHolidaysUC:         nil,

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

		GetStaticPageUC: nil,

		AddFavUC:    addFavUC,
		RemoveFavUC: removeFavUC,
		GetFavUC:    getFavUC,

		GetUsersUC:          getUsersUC,
		GetPendingReviewsUC: getPendingReviewsUC,

		GenerateReportUC: nil,
	}

	server.ConfigureAuth(sessions, policy, resendUC, resetUC, userRepo)
	server.ConfigurePasswordChange(changeUC)
	router := delivery.NewRouter(server, gqlResolver, sessions)
	appServer := httptest.NewServer(router)
	t.Logf("E2E server URL: %s", appServer.URL)
	t.Cleanup(appServer.Close)

	return testEnv{
		password: userPassword,
		origin:   "http://localhost",
		dbURL:    dbURL,
		appURL:   appServer.URL,
		cfg:      cfg,
		repos:    repos,
	}
}

func applyMigrations(dbURL string) error {
	db, err := sql.Open("pgx", dbURL)
	if err != nil {
		return fmt.Errorf("open db: %w", err)
	}
	defer db.Close()
	return goose.Up(db, "migrations")
}
