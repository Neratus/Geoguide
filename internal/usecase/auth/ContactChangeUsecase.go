package auth

import (
	"context"
	"errors"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	usecase_errors "github.com/Neratus/geoguide/internal/usecase"
	"github.com/Neratus/geoguide/internal/usecase/authsession"
	"github.com/google/uuid"
)

var ErrSecureContactRequired = errors.New("use secure contact change")
var ErrContactConflict = errors.New("contact cannot be verified")
var ErrContactInput = errors.New("invalid contact or unchanged verified contact")

type ContactChangeStart struct {
	ChallengeID         uuid.UUID
	CurrentFactorMethod string
	ExpiresAt           time.Time
	Issue               *VerificationIssue
}

func (u *PhoneVerificationUseCase) ConfigureSecureChange(repo interfaces.ContactManagementRepository, p *PasswordChangeUseCase) {
	u.management = repo
	u.password = p
}
func (u *PhoneVerificationUseCase) contactSession(ctx context.Context, bearer string) (interfaces.AuthSession, error) {
	if u.verification == nil || u.sessions == nil || u.limiter == nil || u.key == nil || u.management == nil || u.password == nil {
		return interfaces.AuthSession{}, usecase_errors.ErrLoginUnavailable
	}
	s, err := u.sessions.Authenticate(ctx, bearer)
	return s, passwordChangeError(err)
}
func (u *PhoneVerificationUseCase) normalizeContact(kind, raw string) (string, domain.VerificationPurpose, error) {
	switch kind {
	case "email":
		c, e := domain.NormalizeEmail(raw)
		if e != nil {
			return "", "", ErrContactInput
		}
		return c, domain.VerificationPurposeEmailContactChange, nil
	case "phone":
		if !u.enabled {
			return "", "", ErrPhoneUnavailable
		}
		c, e := domain.NormalizePhone(raw)
		return c, domain.VerificationPurposeSMSContactChange, e
	default:
		return "", "", ErrContactInput
	}
}
func (u *PhoneVerificationUseCase) withinContact(ctx context.Context, fn func(interfaces.ContactChangeTx) error) error {
	return u.verification.repository.WithinVerificationTx(ctx, func(tx interfaces.VerificationTx) error {
		p, ok := tx.(interfaces.ContactChangeTx)
		if !ok {
			return usecase_errors.ErrLoginUnavailable
		}
		return fn(p)
	})
}
func contactError(err error) error {
	switch {
	case errors.Is(err, domain.ErrUserConflict):
		return ErrContactConflict
	case errors.Is(err, interfaces.ErrAuthSessionMissing):
		return usecase_errors.ErrInvalidSession
	case errors.Is(err, interfaces.ErrSecondFactorRejected):
		return usecase_errors.ErrInvalidVerificationCode
	default:
		return err
	}
}
func (u *PhoneVerificationUseCase) StartContact(ctx context.Context, bearer, kind, raw, password string) (ContactChangeStart, error) {
	s, err := u.contactSession(ctx, bearer)
	if err != nil {
		return ContactChangeStart{}, err
	}
	contact, purpose, err := u.normalizeContact(kind, raw)
	if err != nil {
		return ContactChangeStart{}, err
	}
	p := u.password
	if err := p.allow(ctx, "login-ip", security.LoginClientIP(ctx), p.ipLimit, p.timing.LoginWindow()); err != nil {
		return ContactChangeStart{}, err
	}
	if err := p.allow(ctx, "contact-start-user", s.UserID.String(), 10, time.Hour); err != nil {
		return ContactChangeStart{}, err
	}
	if len(password) == 0 || len(password) > 72 {
		return ContactChangeStart{}, usecase_errors.ErrInvalidCredentials
	}
	key := p.key.Key("login-attempts", "user:"+s.UserID.String())
	reservation, allowed, err := p.limiter.ReserveLoginAttempt(ctx, key, p.accountLimit, p.timing.LoginWindow())
	if err != nil {
		return ContactChangeStart{}, usecase_errors.ErrLoginUnavailable
	}
	if !allowed {
		return ContactChangeStart{}, usecase_errors.ErrTooManyAttempts
	}
	state, err := u.sessions.Account(ctx, s.UserID)
	if err != nil {
		return ContactChangeStart{}, passwordChangeError(err)
	}
	if state.AuthVersion != s.AuthVersion || state.Role != s.Role || state.UserID != s.UserID {
		return ContactChangeStart{}, usecase_errors.ErrInvalidSession
	}
	if domain.ComparePassword(state.PasswordHash, password) != nil {
		return ContactChangeStart{}, usecase_errors.ErrInvalidCredentials
	}
	if err := p.limiter.ReleaseLoginAttempt(ctx, key, reservation); err != nil {
		return ContactChangeStart{}, usecase_errors.ErrLoginUnavailable
	}
	fresh, err := u.contactSession(ctx, bearer)
	if err != nil {
		return ContactChangeStart{}, err
	}
	if fresh.ID != s.ID || fresh.AuthVersion != s.AuthVersion {
		return ContactChangeStart{}, usecase_errors.ErrInvalidSession
	}
	method := state.FactorMethod()
	if method == "none" {
		issue, err := u.issueContact(ctx, fresh, kind, contact, purpose, uuid.Nil, "none")
		return ContactChangeStart{Issue: issue}, err
	}
	// Reject unchanged contacts before sending a current-factor code.
	err = u.withinContact(ctx, func(tx interfaces.ContactChangeTx) error {
		a, err := tx.LockContactAccount(ctx, fresh)
		if err != nil {
			return err
		}
		if a.Method != method {
			return interfaces.ErrAuthSessionMissing
		}
		if sameContact(a, kind, contact) {
			return ErrContactInput
		}
		return nil
	})
	if err != nil {
		return ContactChangeStart{}, contactError(err)
	}
	id, expires, err := u.management.CreateContactManagementFactor(ctx, fresh, "contact_"+kind, contact)
	if err != nil {
		return ContactChangeStart{}, enrollmentError(err)
	}
	challenge, err := uuid.Parse(id)
	if err != nil {
		return ContactChangeStart{}, usecase_errors.ErrLoginUnavailable
	}
	return ContactChangeStart{ChallengeID: challenge, CurrentFactorMethod: method, ExpiresAt: expires}, nil
}
func sameContact(a *interfaces.ContactChangeAccount, kind, contact string) bool {
	return (kind == "email" && a.Email == contact) || (kind == "phone" && a.PhoneVerified && a.Phone == contact)
}
func (u *PhoneVerificationUseCase) VerifyContactCurrent(ctx context.Context, bearer, kind, raw string, id uuid.UUID, code string) (*VerificationIssue, error) {
	s, err := u.contactSession(ctx, bearer)
	if err != nil {
		return nil, err
	}
	contact, purpose, err := u.normalizeContact(kind, raw)
	if err != nil {
		return nil, err
	}
	if id == uuid.Nil || !security.IsValidOTP(code) {
		return nil, usecase_errors.ErrInvalidVerificationCode
	}
	if err := u.password.allow(ctx, "2fa-ip", security.LoginClientIP(ctx), 30, u.password.timing.LoginWindow()); err != nil {
		return nil, err
	}
	state, err := u.sessions.Account(ctx, s.UserID)
	if err != nil {
		return nil, passwordChangeError(err)
	}
	method := state.FactorMethod()
	if state.AuthVersion != s.AuthVersion || method == "none" {
		return nil, usecase_errors.ErrInvalidSession
	}
	uid, version, err := u.management.CompleteContactManagementFactor(ctx, id, s, "contact_"+kind, contact, func(p interfaces.SecondFactorProof) interfaces.SecondFactorResult {
		return authsession.VerifyManagementCode(p, code)
	})
	if err != nil {
		return nil, enrollmentError(err)
	}
	if uid != s.UserID || version != s.AuthVersion {
		return nil, usecase_errors.ErrInvalidSession
	}
	fresh, err := u.contactSession(ctx, bearer)
	if err != nil {
		return nil, err
	}
	if fresh.ID != s.ID || fresh.AuthVersion != s.AuthVersion {
		return nil, usecase_errors.ErrInvalidSession
	}
	return u.issueContact(ctx, fresh, kind, contact, purpose, id, method)
}
func (u *PhoneVerificationUseCase) issueContact(ctx context.Context, s interfaces.AuthSession, kind, contact string, purpose domain.VerificationPurpose, managementID uuid.UUID, method string) (*VerificationIssue, error) {
	if err := u.allow(ctx, "contact-start-ip", security.LoginClientIP(ctx), 20, time.Hour); err != nil {
		return nil, err
	}
	var issue *VerificationIssue
	err := u.withinContact(ctx, func(tx interfaces.ContactChangeTx) error {
		a, err := tx.LockContactAccount(ctx, s)
		if err != nil {
			return err
		}
		if a.Method != method {
			return interfaces.ErrAuthSessionMissing
		}
		if sameContact(a, kind, contact) {
			return ErrContactInput
		}
		if method != "none" {
			if err := tx.ApplyContactIntent(ctx, s, managementID, "contact_"+kind, contact, method); err != nil {
				return err
			}
		} else if managementID != uuid.Nil {
			return interfaces.ErrSecondFactorRejected
		}
		now := time.Now().UTC()
		id := domain.UserID(s.UserID)
		stats, err := tx.ContactStats(ctx, id, now.Add(-domain.VerificationIssueWindow-domain.VerificationCodeTTL), now.Add(-domain.VerificationResendCooldown))
		if err != nil {
			return err
		}
		if err := checkIssueLimit(stats); err != nil {
			return err
		}
		if kind == "phone" {
			if err := u.allow(ctx, "phone-start-destination", contact, 3, time.Hour); err != nil {
				return err
			}
			if err := u.allow(ctx, "phone-start-global", "all", 100, 24*time.Hour); err != nil {
				return err
			}
		} else {
			if err := u.allow(ctx, "contact-email-destination", contact, 3, time.Hour); err != nil {
				return err
			}
		}
		old, err := tx.LatestContactChallenge(ctx, id, purpose)
		if err != nil {
			return err
		}
		issue, err = u.verification.replaceChallenge(ctx, tx, id, contact, purpose, old, now)
		if err != nil {
			return err
		}
		return tx.BindContactChallenge(ctx, issue.VerificationID, s)
	})
	if err != nil {
		return nil, contactError(err)
	}
	return issue, nil
}
func (u *PhoneVerificationUseCase) CompleteContact(ctx context.Context, bearer string, id uuid.UUID, code string) error {
	s, err := u.contactSession(ctx, bearer)
	if err != nil {
		return err
	}
	if err := u.allow(ctx, "contact-verify-ip", security.LoginClientIP(ctx), 30, 15*time.Minute); err != nil {
		return err
	}
	if err := u.allow(ctx, "contact-verify-user", s.UserID.String(), 20, 15*time.Minute); err != nil {
		return err
	}
	if id == uuid.Nil || !security.IsValidOTP(code) {
		return usecase_errors.ErrInvalidVerificationCode
	}
	var decision error
	err = u.withinContact(ctx, func(tx interfaces.ContactChangeTx) error {
		a, err := tx.LockContactAccount(ctx, s)
		if err != nil {
			return err
		}
		c, err := tx.GetChallenge(ctx, id)
		if err != nil {
			return err
		}
		if c == nil || c.UserID != domain.UserID(s.UserID) {
			return usecase_errors.ErrInvalidVerificationCode
		}
		kind := "email"
		if c.Purpose == domain.VerificationPurposeSMSContactChange && c.Channel == domain.VerificationChannelSMS {
			kind = "phone"
		} else if c.Purpose != domain.VerificationPurposeEmailContactChange || c.Channel != domain.VerificationChannelEmail {
			return usecase_errors.ErrInvalidVerificationCode
		}
		bound, err := tx.CheckContactBinding(ctx, id, s)
		if err != nil {
			return err
		}
		if !bound {
			return usecase_errors.ErrInvalidVerificationCode
		}
		latest, err := tx.LatestContactChallenge(ctx, c.UserID, c.Purpose)
		if err != nil {
			return err
		}
		if latest == nil || latest.ID != id {
			return usecase_errors.ErrInvalidVerificationCode
		}
		now := time.Now().UTC()
		stats, err := tx.ContactStats(ctx, c.UserID, now.Add(-domain.VerificationIssueWindow-domain.VerificationCodeTTL), now.Add(-domain.VerificationResendCooldown))
		if err != nil {
			return err
		}
		decision, err = u.verification.checkChallengeCode(ctx, tx, c, code, stats, now)
		if err != nil || decision != nil {
			return err
		}
		if err := u.verification.finishChallenge(ctx, tx, id, domain.VerificationStatusConsumed); err != nil {
			return err
		}
		return tx.SetVerifiedContact(ctx, s, kind, c.Contact, a.Method)
	})
	if err != nil {
		return contactError(err)
	}
	return decision
}
