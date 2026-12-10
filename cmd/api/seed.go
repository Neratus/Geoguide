package main

import (
	"context"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/pkg/security"
	repository "github.com/Neratus/geoguide/internal/repository"
	"github.com/Neratus/geoguide/internal/repository/config"
	user_repo "github.com/Neratus/geoguide/internal/repository/user"
	"github.com/google/uuid"
	"github.com/minio/minio-go/v7"
)

type demoAccount struct {
	Username     string
	Email        string
	Role         string
	PasswordHash string
	TOTPSecret   string
}

func validateDemoSeed(
	primaryType string,
	databaseName string,
	enabled string,
) error {
	if enabled != "1" {
		return errors.New("demo seed is disabled: explicit opt-in is required")
	}

	if primaryType != "postgres" {
		return errors.New("demo seed currently supports PostgreSQL only")
	}

	if databaseName != "dev" {
		return errors.New("demo seed is permitted only for the dev database")
	}

	return nil
}

func ensureEmptyDemoDatabase(
	ctx context.Context,
	conn *sql.Conn,
) error {
	var databaseName string

	if err := conn.QueryRowContext(ctx, "SELECT current_database()").Scan(&databaseName); err != nil {
		return fmt.Errorf("check current database: %w", err)
	}

	if databaseName != "dev" {
		return errors.New("connected database is not a demo database")
	}

	var schemaReady bool
	err := conn.QueryRowContext(
		ctx,
		`SELECT
            to_regclass('"User"') IS NOT NULL
            AND to_regclass('"Country"') IS NOT NULL`,
	).Scan(&schemaReady)

	if err != nil {
		return fmt.Errorf("check database schema: %w", err)
	}

	if !schemaReady {
		return errors.New("database schema is missing: run migrations first")
	}

	rows, err := conn.QueryContext(
		ctx,
		`SELECT format('%I.%I', schemaname, tablename)
         FROM pg_catalog.pg_tables
         WHERE schemaname = current_schema()
           AND tablename <> 'goose_db_version'
         ORDER BY tablename`,
	)
	if err != nil {
		return fmt.Errorf("list application tables: %w", err)
	}

	var tables []string

	for rows.Next() {
		var table string

		if err := rows.Scan(&table); err != nil {
			rows.Close()
			return err
		}

		tables = append(tables, table)
	}

	rowsErr := rows.Err()
	rows.Close()
	if rowsErr != nil {
		return rowsErr
	}

	for _, table := range tables {
		var hasRows bool

		query := fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %s LIMIT 1)", table)

		if err := conn.QueryRowContext(ctx, query).Scan(&hasRows); err != nil {
			return fmt.Errorf("check table %s: %w", table, err)
		}

		if hasRows {
			return fmt.Errorf("demo seed refused: table %s is not empty", table)
		}
	}

	return nil
}

func loadDemoAccounts() ([]demoAccount, error) {
	definitions := []struct {
		username    string
		email       string
		role        string
		passwordEnv string
		totpEnv     string
	}{
		{
			username:    "testuser",
			email:       "testuser@example.com",
			role:        domain.UserRoleUser,
			passwordEnv: "GEOGUIDE_DEMO_USER_PASSWORD",
		},
		{
			username:    "testuser1",
			email:       "testuser1@example.com",
			role:        domain.UserRoleUser,
			passwordEnv: "GEOGUIDE_DEMO_USER1_PASSWORD",
		},
		{
			username:    "moderator",
			email:       "moderator@example.com",
			role:        domain.UserRoleModerator,
			passwordEnv: "GEOGUIDE_DEMO_MODERATOR_PASSWORD",
			totpEnv:     "GEOGUIDE_DEMO_MODERATOR_TOTP",
		},
		{
			username:    "analyst",
			email:       "analyst@example.com",
			role:        domain.UserRoleAnalyst,
			passwordEnv: "GEOGUIDE_DEMO_ANALYST_PASSWORD",
			totpEnv:     "GEOGUIDE_DEMO_ANALYST_TOTP",
		},
	}

	accounts := make([]demoAccount, 0, len(definitions))

	for _, def := range definitions {
		password := os.Getenv(def.passwordEnv)

		if password == "" {
			return nil, fmt.Errorf("required environment variable %s is missing", def.passwordEnv)
		}

		hash, err := domain.HashPassword(password)
		if err != nil {
			return nil, fmt.Errorf("invalid demo password for %s: %w", def.username, err)
		}

		var secret string
		if def.totpEnv != "" {
			secret = strings.ToUpper(
				strings.TrimSpace(os.Getenv(def.totpEnv)),
			)

			decoded, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)

			if err != nil || len(decoded) < 20 {
				return nil, fmt.Errorf("invalid or missing TOTP secret in %s", def.totpEnv)
			}
		}

		accounts = append(accounts, demoAccount{
			Username:     def.username,
			Email:        def.email,
			Role:         def.role,
			PasswordHash: hash,
			TOTPSecret:   secret,
		})
	}

	return accounts, nil
}

func seedDemoAccounts(
	ctx context.Context,
	repos *repository.Repositories,
	accounts []demoAccount,
) error {
	for _, account := range accounts {
		user, err := domain.NewUser(
			domain.UserID(uuid.Nil),
			account.Username,
			account.Email,
			account.PasswordHash,
			"",
			nil,
			"",
			account.Role,
		)

		if err != nil {
			return fmt.Errorf("create demo account %s: %w", account.Username, err)
		}

		if err := repos.UserRepo.Save(ctx, user); err != nil {
			return fmt.Errorf("save demo account %s: %w", account.Username, err)
		}

		if err := repos.UserRepo.UpdateEmailVerified(
			ctx,
			user.GetId(),
			true,
		); err != nil {
			return fmt.Errorf("verify demo account %s: %w", account.Username, err)
		}

		if account.TOTPSecret != "" {
			if err := repos.UserRepo.EnableTwoFactor(
				ctx,
				user.GetId(),
				account.TOTPSecret,
				[]string{},
			); err != nil {
				return fmt.Errorf("configure demo account 2FA: %w", err)
			}
		}

		slog.Info("demo account created", "username", account.Username, "role", account.Role, "user_id", user.GetId())
	}

	return nil
}

func runDemoSeed(
	parentCtx context.Context,
	cfg *config.Config,
) error {
	if err := validateDemoSeed(
		cfg.Database.PrimaryType,
		cfg.Database.Postgres.DBName,
		os.Getenv("GEOGUIDE_ALLOW_DEMO_SEED"),
	); err != nil {
		return err
	}

	accounts, err := loadDemoAccounts()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(parentCtx, 5*time.Minute)
	defer cancel()

	db, err := sql.Open("pgx", cfg.PostgresConnString())
	if err != nil {
		return err
	}
	defer db.Close()

	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()

	const seedLockID int64 = 47454755494445

	var locked bool

	if err := conn.QueryRowContext(
		ctx,
		"SELECT pg_try_advisory_lock($1)",
		seedLockID,
	).Scan(&locked); err != nil {
		return fmt.Errorf(
			"acquire seed lock: %w",
			err,
		)
	}

	if !locked {
		return errors.New(
			"another demo seed operation is already running",
		)
	}

	defer func() {
		unlockCtx, unlockCancel := context.WithTimeout(
			context.Background(),
			5*time.Second,
		)
		defer unlockCancel()

		_, _ = conn.ExecContext(
			unlockCtx,
			"SELECT pg_advisory_unlock($1)",
			seedLockID,
		)
	}()

	if err := ensureEmptyDemoDatabase(ctx, conn); err != nil {
		return err
	}

	repos, err := repository.NewRepositories(cfg)
	if err != nil {
		return fmt.Errorf("initialize seed repositories: %w", err)
	}
	defer repos.Close()

	auth := cfg.Database.Auth
	keys, err := security.LoadTOTPKeyring(auth.JWTSecret, auth.OTPHMACKey, auth.OutboxEncryptionKey, auth.RateLimitKey)
	if err != nil {
		return err
	}
	if err := user_repo.CheckTOTPSecrets(ctx, repos.PostgresDB, keys); err != nil {
		return err
	}
	postgresUsers, ok := repos.UserRepo.(*user_repo.PostgresUserRepo)
	if !ok {
		return errors.New("demo seed requires PostgreSQL users")
	}
	postgresUsers.ConfigureTOTPKeys(keys)
	if err := seedWithRepos(ctx, repos, repos.MinioClient, cfg.Database.Minio.Bucket); err != nil {
		return fmt.Errorf("seed demo catalog: %w", err)
	}

	if err := seedDemoAccounts(ctx, repos, accounts); err != nil {
		return fmt.Errorf("seed demo accounts: %w", err)
	}

	return nil
}

func ensureStorageBucket(
	ctx context.Context,
	client *minio.Client,
	bucketName string,
) error {
	if client == nil {
		return errors.New("S3 client is not initialized")
	}

	if strings.TrimSpace(bucketName) == "" {
		return errors.New("S3 bucket name is empty")
	}

	exists, err := client.BucketExists(ctx, bucketName)
	if err != nil {
		return fmt.Errorf("check S3 bucket: %w", err)
	}

	if exists {
		return nil
	}

	if err := client.MakeBucket(ctx, bucketName, minio.MakeBucketOptions{}); err != nil {
		exists, checkErr := client.BucketExists(
			ctx,
			bucketName,
		)

		if checkErr == nil && exists {
			return nil
		}

		return fmt.Errorf("create S3 bucket: %w", err)
	}

	slog.Info("S3 bucket initialized", "bucket", bucketName)

	return nil
}

func seedWithRepos(
	ctx context.Context,
	repos *repository.Repositories,
	minioClient *minio.Client,
	bucketName string,
) error {
	if err := ensureStorageBucket(ctx, minioClient, bucketName); err != nil {
		return err
	}

	uploadImageAndCreateStaticPage := func(
		path,
		contentType,
		entityType,
		entityName string,
	) (domain.ImageID, error) {
		file, err := os.Open(path)
		if err != nil {
			return domain.ImageID(uuid.Nil), fmt.Errorf("open image %s: %w", path, err)
		}
		defer file.Close()

		imageUUID := uuid.New()
		objectName := imageUUID.String()

		_, err = minioClient.PutObject(ctx, bucketName, objectName, file, -1, minio.PutObjectOptions{ContentType: contentType})

		if err != nil {
			return domain.ImageID(uuid.Nil), fmt.Errorf("upload image for %s: %w", entityName, err)
		}

		slog.Info("demo image uploaded", "entity", entityName, "object_name", objectName)

		staticPage, err := domain.NewStaticPage(
			domain.StaticPageID(imageUUID),
			"img-"+imageUUID.String(),
			entityType+": "+entityName,
			"Image page for "+entityType+" "+entityName,
			"",
			"",
			"",
		)

		if err != nil {
			return domain.ImageID(uuid.Nil), fmt.Errorf("create static page for %s: %w", entityName, err)
		}

		if err := repos.StaticRepo.Save(ctx, staticPage, nil); err != nil {
			return domain.ImageID(uuid.Nil), fmt.Errorf("save static page for %s: %w", entityName, err)
		}

		slog.Info("demo static page created", "entity", entityName, "image_id", imageUUID)

		return domain.ImageID(imageUUID), nil
	}

	russia := domain.NewCountryFromDB(
		domain.CountryID(uuid.New()),
		"Russia",
		17100000.0,
		2.5e12,
		144000000,
		"RUB",
		"Visa required for some countries",
		"Largest country in the world",
		"Be careful in big cities",
		"June-August",
		"Russian",
		"+7",
		"Orthodox Christianity",
		domain.CityID(uuid.Nil),
		domain.ImageID(uuid.Nil),
	)

	if err := repos.CountryRepo.Save(ctx, russia); err != nil {
		return fmt.Errorf("save country Russia: %w", err)
	}

	slog.Info("demo country created", "name", russia.GetName(), "id", russia.GetId())

	imgID, err := uploadImageAndCreateStaticPage(
		"templates/images/a.jpg",
		"image/jpeg",
		"Country",
		russia.GetName(),
	)

	if err != nil {
		return fmt.Errorf("upload country image: %w", err)
	}

	russia.SetImageID(imgID)

	if err := repos.CountryRepo.Update(ctx, russia); err != nil {
		return fmt.Errorf("update country image: %w", err)
	}

	moscowCoords := domain.NewCoordinates(55.7558, 37.6173)

	moscow := domain.NewCityFromDB(
		domain.CityID(uuid.New()),
		"Moscow",
		12500000,
		true,
		moscowCoords,
		"Capital of Russia",
		"UTC+3",
		"Visit Red Square",
		russia.GetId(),
		domain.ImageID(uuid.Nil),
	)

	if err := repos.CityRepo.Save(ctx, moscow); err != nil {
		return fmt.Errorf("save city Moscow: %w", err)
	}

	slog.Info("demo city created", "name", moscow.GetName(), "id", moscow.GetId())

	imgID, err = uploadImageAndCreateStaticPage(
		"templates/images/b.jpg",
		"image/jpeg",
		"City",
		moscow.GetName(),
	)

	if err != nil {
		return fmt.Errorf("upload Moscow image: %w", err)
	}

	moscow.SetImageId(imgID)

	if err := repos.CityRepo.Update(ctx, moscow); err != nil {
		return fmt.Errorf("update Moscow image: %w", err)
	}
	russia.SetCapitalID(moscow.GetId())

	if err := repos.CountryRepo.Update(ctx, russia); err != nil {
		return fmt.Errorf("update Russia capital: %w", err)
	}
	spbCoords := domain.NewCoordinates(59.9343, 30.3351)

	petersburg := domain.NewCityFromDB(
		domain.CityID(uuid.New()),
		"Saint Petersburg",
		5400000,
		false,
		spbCoords,
		"Cultural capital",
		"UTC+3",
		"Visit Hermitage",
		russia.GetId(),
		domain.ImageID(uuid.Nil),
	)

	if err := repos.CityRepo.Save(ctx, petersburg); err != nil {
		return fmt.Errorf("save city Saint Petersburg: %w", err)
	}

	slog.Info(
		"demo city created",
		"name", petersburg.GetName(),
		"id", petersburg.GetId(),
	)

	imgID, err = uploadImageAndCreateStaticPage(
		"templates/images/c.png",
		"image/png",
		"City",
		petersburg.GetName(),
	)

	if err != nil {
		return fmt.Errorf("upload Saint Petersburg image: %w", err)
	}

	petersburg.SetImageId(imgID)
	if err := repos.CityRepo.Update(ctx, petersburg); err != nil {
		return fmt.Errorf("update Saint Petersburg image: %w", err)
	}

	redSquareCoords := domain.NewCoordinates(55.7537, 37.6212)

	redSquare := domain.NewPlaceFromDB(
		domain.PlaceID(uuid.New()),
		"Red Square",
		"attraction",
		"Famous square in Moscow",
		redSquareCoords,
		"Red Square, Moscow",
		"Always open",
		"Free",
		60,
		4.8,
		1500,
		"",
		"https://kreml.ru/ru",
		moscow.GetId(),
		domain.CityDistrictID(uuid.Nil),
		domain.ImageID(uuid.Nil),
	)

	if err := repos.PlaceRepo.Save(ctx, redSquare); err != nil {
		return fmt.Errorf("save place Red Square: %w", err)
	}

	slog.Info(
		"demo place created",
		"name", redSquare.GetName(),
		"id", redSquare.GetId(),
	)

	hermitageCoords := domain.NewCoordinates(59.9405, 30.3149)

	hermitage := domain.NewPlaceFromDB(
		domain.PlaceID(uuid.New()),
		"Hermitage Museum",
		"museum",
		"World-famous museum",
		hermitageCoords,
		"Palace Square, 2",
		"10:30-18:00",
		"500 RUB",
		180,
		4.9,
		2000,
		"+7-812-710-90-79",
		"https://hermitagemuseum.org",
		petersburg.GetId(),
		domain.CityDistrictID(uuid.Nil),
		domain.ImageID(uuid.Nil),
	)

	if err := repos.PlaceRepo.Save(ctx, hermitage); err != nil {
		return fmt.Errorf("save place Hermitage Museum: %w", err)
	}

	slog.Info(
		"demo place created",
		"name", hermitage.GetName(),
		"id", hermitage.GetId(),
	)

	slog.Info("demo catalog seeded successfully")

	return nil
}
