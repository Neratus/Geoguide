//go:build bdd

package authbdd

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Only the isolated runner has this ephemeral DB credential. No DSN from the
// host, production config or SQL string supplied by a feature is accepted.
func (s *scenarioState) withFixture(ctx context.Context, fn func(context.Context, *pgx.Conn) error) error {
	if !runIDPattern.MatchString(os.Getenv("BDD_RUN_ID")) || os.Getenv("BDD_DB_NAME") != "geoguide_tiopo_bdd" || !uuidPattern.MatchString(s.user.ID) || !strings.HasPrefix(s.user.Username, "bdd_") || s.user.Email != s.user.Username+"@geoguide.test" {
		return errors.New("unsafe fixture scope")
	}
	password := os.Getenv("BDD_DB_PASSWORD")
	if len(password) != 64 {
		return errors.New("missing ephemeral fixture credential")
	}
	cfg, err := pgx.ParseConfig("host=postgres port=5432 dbname=geoguide_tiopo_bdd user=bdd_user sslmode=disable connect_timeout=5")
	if err != nil {
		return errors.New("invalid fixture configuration")
	}
	cfg.Password = password
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	c, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return errors.New("cannot connect to isolated fixture database")
	}
	defer func() {
		closeCtx, stop := context.WithTimeout(context.Background(), 3*time.Second)
		defer stop()
		_ = c.Close(closeCtx)
	}()
	var db, role string
	if err = c.QueryRow(ctx, "SELECT current_database(),current_user").Scan(&db, &role); err != nil || db != "geoguide_tiopo_bdd" || role != "bdd_user" {
		return errors.New("fixture database identity mismatch")
	}
	var owns bool
	if err = c.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM "User" WHERE id=$1::text::uuid AND username=$2 AND email=$3 AND role='USER' AND COALESCE(email_verified,false))`, s.user.ID, s.user.Username, s.user.Email).Scan(&owns); err != nil || !owns {
		return errors.New("fixture technical account identity mismatch")
	}
	return fn(ctx, c)
}

// Time travel only for this challenge. Preserve created_at < expires_at and
// leave attempts, consumption, OTP HMAC and all other accounts untouched.
// The parent authentication challenge is the first expiry check in production.
func (s *scenarioState) expireLoginChallenge(ctx context.Context) error {
	if s.challenge.Method != "email" || !uuidPattern.MatchString(s.challenge.ID) || s.challenge.OTP == "" {
		return errors.New("fixture requires delivered email challenge")
	}
	return s.withFixture(ctx, func(ctx context.Context, c *pgx.Conn) error {
		tag, err := c.Exec(ctx, `UPDATE auth_second_factor_challenges SET created_at=created_at-interval '10 minutes',expires_at=expires_at-interval '10 minutes' WHERE id=$1::text::uuid AND user_id=$2::text::uuid AND purpose='login' AND method='email' AND NOT consumed AND attempts=0 AND expires_at>clock_timestamp()`, s.challenge.ID, s.user.ID)
		if err != nil || tag.RowsAffected() != 1 {
			return errors.New("expiry fixture did not update exactly one active challenge")
		}
		var expired bool
		if err = c.QueryRow(ctx, `SELECT expires_at<=clock_timestamp() FROM auth_second_factor_challenges WHERE id=$1::text::uuid AND user_id=$2::text::uuid`, s.challenge.ID, s.user.ID).Scan(&expired); err != nil || !expired {
			return errors.New("challenge expiry fixture not established")
		}
		return nil
	})
}

// The scenario tests the authentication response to a moderation block, not the
// moderator endpoint. Set the same fields as queries/user.sql BlockUser.
func (s *scenarioState) blockByModeration(ctx context.Context) error {
	return s.withFixture(ctx, func(ctx context.Context, c *pgx.Conn) error {
		tag, err := c.Exec(ctx, `UPDATE "User" SET is_blocked=true,blocked_at=CURRENT_TIMESTAMP,block_reason='BDD moderation fixture' WHERE id=$1::text::uuid AND username=$2 AND email=$3 AND role='USER' AND NOT COALESCE(is_blocked,false)`, s.user.ID, s.user.Username, s.user.Email)
		if err != nil || tag.RowsAffected() != 1 {
			return errors.New("moderation fixture did not update exactly one account")
		}
		return nil
	})
}

// Check persisted state rather than a short negative wait at MailHog: a queued
// message may not be delivered immediately. No OTP, hash or payload is read.
func (s *scenarioState) assertNoLoginOTPQueued(ctx context.Context) error {
	return s.withFixture(ctx, func(ctx context.Context, c *pgx.Conn) error {
		var challenges, verifications, outbox int
		err := c.QueryRow(ctx, `SELECT (SELECT count(*) FROM auth_second_factor_challenges WHERE user_id=$1::text::uuid AND purpose='login'),(SELECT count(*) FROM verification_challenges WHERE user_id=$1::text::uuid AND purpose='email_login_second_factor'),(SELECT count(*) FROM notification_outbox n JOIN verification_challenges v ON v.id=n.challenge_id WHERE v.user_id=$1::text::uuid AND v.purpose='email_login_second_factor')`, s.user.ID).Scan(&challenges, &verifications, &outbox)
		if err != nil {
			return errors.New("cannot inspect login challenge and outbox counts")
		}
		if challenges != 0 || verifications != 0 || outbox != 0 {
			return errors.New("incorrect password created login challenge or queued OTP")
		}
		return nil
	})
}
func (s *scenarioState) assertModerationStillBlocked(ctx context.Context) error {
	if err := s.withFixture(ctx, func(ctx context.Context, c *pgx.Conn) error {
		var blocked bool
		var recoveries int
		err := c.QueryRow(ctx, `SELECT COALESCE(is_blocked,false),(SELECT count(*) FROM verification_challenges WHERE user_id=$1::text::uuid AND purpose='password_reset') FROM "User" WHERE id=$1::text::uuid`, s.user.ID).Scan(&blocked, &recoveries)
		if err != nil || !blocked || recoveries != 0 {
			return errors.New("blocked account became eligible for recovery")
		}
		return nil
	}); err != nil {
		return err
	}
	if err := s.submitCurrentPassword(ctx); err != nil {
		return err
	}
	if err := s.last.rejectedWith("ACCOUNT_BLOCKED"); err != nil {
		return err
	}
	return s.assertNoSession()
}

// Only age the verified test account. Leave password hash, auth_version, sessions,
// rate limits and system clock unchanged; verify the database actually sees it as due.
func (s *scenarioState) agePassword(ctx context.Context) error {
	return s.withFixture(ctx, func(ctx context.Context, c *pgx.Conn) error {
		tag, err := c.Exec(ctx, `UPDATE "User" SET password_changed_at=clock_timestamp()-interval '91 days' WHERE id=$1::text::uuid AND username=$2 AND email=$3 AND role='USER' AND password_changed_at IS NOT NULL AND COALESCE(email_verified,false)`, s.user.ID, s.user.Username, s.user.Email)
		if err != nil || tag.RowsAffected() != 1 {
			return errors.New("password age fixture did not update one account")
		}
		var due bool
		err = c.QueryRow(ctx, `SELECT password_changed_at<=clock_timestamp()-interval '90 days' FROM "User" WHERE id=$1::text::uuid`, s.user.ID).Scan(&due)
		if err != nil || !due {
			return errors.New("password age fixture not established")
		}
		return nil
	})
}
