package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"os"
	"time"

	"github.com/Neratus/geoguide/internal/pkg/security"
	"github.com/Neratus/geoguide/internal/repository/config"
	user_repo "github.com/Neratus/geoguide/internal/repository/user"
)

func runTOTPRekey(parent context.Context, cfg *config.Config) error {
	if cfg.Database.PrimaryType != "postgres" || os.Getenv("GEOGUIDE_ALLOW_TOTP_REKEY") != "1" {
		return errors.New("TOTP maintenance requires PostgreSQL and explicit opt-in")
	}
	auth := cfg.Database.Auth
	keys, err := security.LoadTOTPKeyring(auth.JWTSecret, auth.OTPHMACKey, auth.OutboxEncryptionKey, auth.RateLimitKey)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 5*time.Minute)
	defer cancel()
	db, err := sql.Open("pgx", cfg.PostgresConnString())
	if err != nil {
		return errors.New("cannot open TOTP maintenance database")
	}
	defer db.Close()
	count, err := user_repo.RekeyTOTPSecrets(ctx, db, keys)
	if err != nil {
		return err
	}
	slog.Info("TOTP maintenance completed", "updated_accounts", count)
	return nil
}
