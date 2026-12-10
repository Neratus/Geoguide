package notification

import (
	"context"
	"errors"
	"log/slog"
	"net/textproto"
	"time"

	"github.com/Neratus/geoguide/internal/domain"
	"github.com/Neratus/geoguide/internal/domain/interfaces"
	"github.com/Neratus/geoguide/internal/pkg/security"
	"github.com/google/uuid"
)

type Worker struct {
	repository  interfaces.NotificationRepository
	crypto      *security.VerificationCrypto
	notifier    interfaces.Notifier
	smsNotifier interfaces.SMSNotifier
	logger      *slog.Logger
}

func NewWorker(repository interfaces.NotificationRepository, crypto *security.VerificationCrypto, notifier interfaces.Notifier, logger *slog.Logger) *Worker {
	return &Worker{repository: repository, crypto: crypto, notifier: notifier, logger: logger}
}

// ConfigureSMS must be called before Run. Nil disables SMS delivery.
func (w *Worker) ConfigureSMS(sender interfaces.SMSNotifier) { w.smsNotifier = sender }

func retryDelay(attempt int) time.Duration {
	switch attempt {
	case 1:
		return 10 * time.Second
	case 2:
		return 30 * time.Second
	case 3:
		return time.Minute
	default:
		return 2 * time.Minute
	}
}

func (w *Worker) Run(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return
		}
		dbCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := w.repository.CleanupVerificationDeliveries(dbCtx)
		var job *interfaces.VerificationDelivery
		if err == nil {
			if scoped, ok := w.repository.(interface {
				ClaimVerificationForChannels(context.Context, bool) (*interfaces.VerificationDelivery, error)
			}); ok {
				job, err = scoped.ClaimVerificationForChannels(dbCtx, w.smsNotifier != nil)
			} else {
				job, err = w.repository.ClaimVerification(dbCtx)
			}
		}
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				w.logger.Warn("outbox poll failed")
			}
			timer.Reset(2 * time.Second)
			continue
		}
		if job == nil {
			timer.Reset(time.Second)
			continue
		}
		w.deliver(ctx, job)
		timer.Reset(0)
	}
}

func (w *Worker) deliver(ctx context.Context, job *interfaces.VerificationDelivery) {
	status, reason, delay := w.send(ctx, job)
	// A shutdown may interrupt SMTP. Persist the outcome with a bounded independent context.
	finishCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	updated, err := w.repository.FinishVerificationDelivery(finishCtx, job.ID, job.LeaseToken, status, reason, delay)
	if err != nil {
		w.logger.Warn("outbox outcome not persisted", "notification_id", job.ID)
		return
	}
	if !updated {
		return
	}
	w.logger.Info("outbox delivery outcome", "notification_id", job.ID, "status", status, "attempt", job.Attempts)
}

func (w *Worker) send(ctx context.Context, job *interfaces.VerificationDelivery) (string, string, time.Duration) {
	if !time.Now().Before(job.ExpiresAt) {
		return "cancelled", "expired", 0
	}
	binding := security.OTPBinding{ChallengeID: job.ChallengeID, UserID: uuid.UUID(job.UserID), Channel: job.Channel, Contact: job.Contact, Purpose: job.Purpose}
	code, err := w.crypto.DecryptOTP(job.ID, binding, job.Payload)
	if err != nil {
		return "failed", "invalid_encrypted_payload", 0
	}
	deadline := time.Now().Add(20 * time.Second)
	if job.ExpiresAt.Before(deadline) {
		deadline = job.ExpiresAt
	}
	sendCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	if job.Channel == string(domain.VerificationChannelSMS) {
		switch domain.VerificationPurpose(job.Purpose) {
		case domain.VerificationPurposePhone, domain.VerificationPurposeSMSLogin, domain.VerificationPurposeSMSPasswordChange, domain.VerificationPurposeSMSEnrollment, domain.VerificationPurposeSMSManagement, domain.VerificationPurposeSMSContactChange:
		default:
			return "failed", "unsupported_purpose", 0
		}
		if w.smsNotifier == nil {
			return "failed", "sms_unavailable", 0
		}
		err := w.smsNotifier.SendVerificationSMS(sendCtx, job.Contact, code, job.ExpiresAt)
		if err == nil {
			return "sent", "", 0
		}
		if errors.Is(err, interfaces.ErrSMSPermanent) {
			return "failed", "sms_permanent", 0
		}
		if job.Attempts >= job.MaxAttempts {
			return "failed", "attempts_exhausted", 0
		}
		delay := retryDelay(job.Attempts)
		if !time.Now().Add(delay).Before(job.ExpiresAt) {
			return "cancelled", "expired", 0
		}
		return "pending", "sms_temporary", delay
	}
	if job.Channel != string(domain.VerificationChannelEmail) {
		return "failed", "unsupported_channel", 0
	}
	// The TTL is absolute, not 15 minutes from SMTP delivery.
	templateName := "verify_email"
	switch domain.VerificationPurpose(job.Purpose) {
	case domain.VerificationPurposeEmail:
	case domain.VerificationPurposeReset:
		templateName = "password_reset"
	case domain.VerificationPurposeEmailLogin:
		templateName = "email_login_second_factor"
	case domain.VerificationPurposeEmailContactChange:
		templateName = "email_contact_change"
	case domain.VerificationPurposeEmailManagement:
		templateName = "email_factor_management"
	case domain.VerificationPurposeEmailEnrollment:
		templateName = "email_factor_enrollment"
	case domain.VerificationPurposeEmailPasswordChange:
		templateName = "email_password_change_second_factor"
	default:
		return "failed", "unsupported_purpose", 0
	}
	err = w.notifier.SendTemplate(sendCtx, job.Contact, templateName, map[string]interface{}{"Code": code, "TTL": job.ExpiresAt.UTC().Format("02.01.2006 15:04 UTC"), "VerificationID": job.ChallengeID.String()})
	if err == nil {
		return "sent", "", 0
	}
	var smtpErr *textproto.Error
	if errors.As(err, &smtpErr) && smtpErr.Code >= 500 && smtpErr.Code < 600 {
		return "failed", "smtp_permanent", 0
	}
	if job.Attempts >= job.MaxAttempts {
		return "failed", "attempts_exhausted", 0
	}
	delay := retryDelay(job.Attempts)
	if !time.Now().Add(delay).Before(job.ExpiresAt) {
		return "cancelled", "expired", 0
	}
	return "pending", "smtp_temporary", delay
}
