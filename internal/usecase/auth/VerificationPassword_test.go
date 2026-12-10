package auth

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
)

type resetTestTx struct {
	interfaces.PasswordResetTx
	account   interfaces.PasswordResetAccount
	challenge domain.VerificationChallenge
	version   int64
	newHash   string
	cancelled bool
}

func (tx *resetTestTx) GetChallenge(context.Context, uuid.UUID) (*domain.VerificationChallenge, error) {
	c := tx.challenge
	return &c, nil
}
func (tx *resetTestTx) LockResetAccount(context.Context, domain.UserID) (*interfaces.PasswordResetAccount, error) {
	return &tx.account, nil
}
func (tx *resetTestTx) GetResetVersion(context.Context, uuid.UUID) (int64, error) {
	return tx.version, nil
}
func (tx *resetTestTx) GetLatestResetChallenge(context.Context, domain.UserID) (*domain.VerificationChallenge, error) {
	return tx.GetChallenge(context.Background(), tx.challenge.ID)
}
func (tx *resetTestTx) GetResetStats(context.Context, domain.UserID, time.Time, time.Time) (interfaces.VerificationStats, error) {
	return interfaces.VerificationStats{Attempts: int64(tx.challenge.AttemptCount)}, nil
}
func (tx *resetTestTx) RecordFailure(context.Context, uuid.UUID) error {
	tx.challenge.AttemptCount++
	if tx.challenge.AttemptCount >= tx.challenge.MaxAttempts {
		tx.challenge.Status = domain.VerificationStatusLocked
	}
	return nil
}
func (tx *resetTestTx) CancelNotification(context.Context, uuid.UUID) error {
	tx.cancelled = true
	return nil
}
func (tx *resetTestTx) SetResetPassword(_ context.Context, _ interfaces.PasswordResetAccount, hash string) error {
	tx.newHash = hash
	tx.account.AuthVersion++
	tx.account.EmailVerified = true
	return nil
}
func (tx *resetTestTx) FinishChallenge(_ context.Context, _ uuid.UUID, status domain.VerificationStatus) error {
	tx.challenge.Status = status
	return nil
}

type resetTestRepository struct {
	tx      *resetTestTx
	commits int
}

func (r *resetTestRepository) WithinVerificationTx(_ context.Context, fn func(interfaces.VerificationTx) error) error {
	err := fn(r.tx)
	if err == nil {
		r.commits++
	}
	return err
}

func newResetTestService(t *testing.T) (*VerificationService, *resetTestRepository) {
	t.Helper()
	crypto, err := security.NewVerificationCrypto(bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32))
	if err != nil {
		t.Fatal(err)
	}
	account := interfaces.PasswordResetAccount{ID: domain.UserID(uuid.New()), Email: "traveller@example.com", EmailVerified: true, AuthVersion: 1}
	now := time.Now().UTC()
	challenge := domain.VerificationChallenge{ID: uuid.New(), UserID: account.ID, Channel: domain.VerificationChannelEmail, Contact: account.Email, Purpose: domain.VerificationPurposeReset, Status: domain.VerificationStatusActive, MaxAttempts: 5, CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
	challenge.CodeMAC, err = crypto.CodeMAC(challengeBinding(&challenge), "012345")
	if err != nil {
		t.Fatal(err)
	}
	repo := &resetTestRepository{tx: &resetTestTx{account: account, challenge: challenge, version: 1}}
	service, err := NewVerificationService(repo, crypto)
	if err != nil {
		t.Fatal(err)
	}
	return service, repo
}

func TestPasswordResetConsumesChallenge(t *testing.T) {
	service, repo := newResetTestService(t)
	ctx := context.Background()
	password := "a long test passphrase"
	if err := service.ResetPassword(ctx, repo.tx.challenge.ID, "012345", password); err != nil {
		t.Fatal(err)
	}
	if repo.commits != 1 || repo.tx.challenge.Status != domain.VerificationStatusConsumed || !repo.tx.cancelled || repo.tx.account.AuthVersion != 2 {
		t.Fatal("reset state was not committed")
	}
	if bcrypt.CompareHashAndPassword([]byte(repo.tx.newHash), []byte(password)) != nil {
		t.Fatal("new password was not hashed correctly")
	}
	if err := service.ResetPassword(ctx, repo.tx.challenge.ID, "012345", password); err == nil {
		t.Fatal("replay accepted")
	}
}

func TestPasswordResetWrongAttemptsCommit(t *testing.T) {
	service, repo := newResetTestService(t)
	for i := 0; i < 5; i++ {
		err := service.ResetPassword(context.Background(), repo.tx.challenge.ID, "111111", "a long test passphrase")
		if err == nil {
			t.Fatal("incorrect code accepted")
		}
	}
	if repo.commits != 5 || repo.tx.challenge.AttemptCount != 5 || repo.tx.challenge.Status != domain.VerificationStatusLocked || !repo.tx.cancelled || repo.tx.newHash != "" {
		t.Fatal("incorrect attempts did not persist")
	}
}

func TestPasswordResetRejectsStaleOrIneligibleChallenge(t *testing.T) {
	cases := []struct {
		name   string
		change func(*resetTestTx)
	}{
		{"version changed", func(tx *resetTestTx) { tx.account.AuthVersion++ }},
		{"email changed", func(tx *resetTestTx) { tx.account.Email = "other@example.com" }},
		{"email not verified", func(tx *resetTestTx) { tx.account.EmailVerified = false }},
		{"blocked", func(tx *resetTestTx) { tx.account.IsBlocked = true }},
		{"wrong purpose", func(tx *resetTestTx) { tx.challenge.Purpose = domain.VerificationPurposeEmail }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			service, repo := newResetTestService(t)
			tc.change(repo.tx)
			err := service.ResetPassword(context.Background(), repo.tx.challenge.ID, "012345", "a long test passphrase")
			if !errors.Is(err, usecase_errors.ErrInvalidVerificationCode) || repo.commits != 0 || repo.tx.newHash != "" {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

func TestPasswordResetExpirationCommits(t *testing.T) {
	service, repo := newResetTestService(t)
	repo.tx.challenge.ExpiresAt = time.Now().Add(-time.Second)
	err := service.ResetPassword(context.Background(), repo.tx.challenge.ID, "012345", "a long test passphrase")
	if !errors.Is(err, usecase_errors.ErrVerificationExpired) || repo.commits != 1 || !repo.tx.cancelled || repo.tx.challenge.Status != domain.VerificationStatusExpired || repo.tx.newHash != "" {
		t.Fatalf("unexpected expiration result: %v", err)
	}
}

func (tx *resetTestTx) GetLatestEmailChallenge(ctx context.Context, _ domain.UserID) (*domain.VerificationChallenge, error) {
	if tx.challenge.Purpose == domain.VerificationPurposeEmail {
		return tx.GetChallenge(ctx, tx.challenge.ID)
	}
	return nil, nil
}
func (tx *resetTestTx) LockUser(context.Context, domain.UserID) (*interfaces.VerificationUser, error) {
	return &interfaces.VerificationUser{Email: tx.account.Email, EmailVerified: tx.account.EmailVerified, IsBlocked: tx.account.IsBlocked}, nil
}
func (tx *resetTestTx) GetEmailStats(context.Context, domain.UserID, time.Time, time.Time) (interfaces.VerificationStats, error) {
	return interfaces.VerificationStats{Attempts: int64(tx.challenge.AttemptCount)}, nil
}
func TestVerifyEmailSetsOwnerPassword(t *testing.T) {
	service, repo := newResetTestService(t)
	tx := repo.tx
	tx.account.EmailVerified = false
	tx.account.CanActivate = true
	tx.challenge.Purpose = domain.VerificationPurposeEmail
	var err error
	tx.challenge.CodeMAC, err = service.crypto.CodeMAC(challengeBinding(&tx.challenge), "012345")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	id := tx.challenge.ID
	if err := service.VerifyEmail(ctx, id, "012345", ""); !errors.Is(err, usecase_errors.ErrInvalidRegistration) {
		t.Fatalf("missing password: %v", err)
	}
	if err := service.VerifyEmail(ctx, id, "111111", "owner test passphrase"); !errors.Is(err, usecase_errors.ErrInvalidVerificationCode) {
		t.Fatalf("incorrect code: %v", err)
	}
	if err := service.VerifyEmail(ctx, id, "012345", "owner test passphrase"); err != nil {
		t.Fatal(err)
	}
	if !tx.account.EmailVerified || tx.challenge.Status != domain.VerificationStatusConsumed || bcrypt.CompareHashAndPassword([]byte(tx.newHash), []byte("owner test passphrase")) != nil {
		t.Fatal("activation failed")
	}
	if err := service.VerifyEmail(ctx, id, "012345", "another test passphrase"); err == nil {
		t.Fatal("replay accepted")
	}
}

func TestPasswordResetActivatesUnverifiedAccount(t *testing.T) {
	service, repo := newResetTestService(t)
	repo.tx.account.EmailVerified = false
	repo.tx.account.CanActivate = true
	if err := service.ResetPassword(context.Background(), repo.tx.challenge.ID, "012345", "owner test passphrase"); err != nil {
		t.Fatal(err)
	}
	if !repo.tx.account.EmailVerified || repo.tx.newHash == "" || repo.commits != 1 {
		t.Fatal("account not activated")
	}
}
