package email

import (
	"bytes"
	"context"
	"fmt"
	"html/template"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
)

type SMTPSender struct {
	from        string
	password    string
	username    string
	tlsMode     string
	host        string
	port        int
	templateDir string
}

func NewSMTPSender(from, password, host string, port int, templateDir string) (*SMTPSender, error) {
	mode := "starttls"
	if port == 465 {
		mode = "implicit"
	}
	username := ""
	if password != "" {
		username = from
	}
	return NewSMTPSenderWithOptions(from, username, password, host, port, templateDir, mode)
}

func NewSMTPSenderWithOptions(from, username, password, host string, port int, templateDir, tlsMode string) (*SMTPSender, error) {
	if tlsMode == "" {
		tlsMode = "starttls"
		if port == 465 {
			tlsMode = "implicit"
		}
	}
	if err := validateSMTPSettings(host, from, username, password, tlsMode, port); err != nil {
		return nil, err
	}
	if templateDir == "" {
		return nil, fmt.Errorf("SMTP template directory is required")
	}
	for _, name := range []string{"verify_email.html", "password_reset.html", "email_login_second_factor.html", "email_password_change_second_factor.html", "email_factor_enrollment.html", "email_factor_management.html", "email_contact_change.html"} {
		if _, err := template.ParseFiles(filepath.Join(templateDir, name)); err != nil {
			return nil, fmt.Errorf("auth email template unavailable: %w", err)
		}
	}
	return &SMTPSender{from: from, username: username, password: password, host: host, port: port, templateDir: templateDir, tlsMode: tlsMode}, nil
}

func (s *SMTPSender) SendTemplate(ctx context.Context, to, templateName string, data interface{}) error {
	tmplPath := filepath.Join(s.templateDir, templateName+".html")

	slog.Debug("Reading email template", "path", tmplPath)

	tmplBytes, err := os.ReadFile(tmplPath)
	if err != nil {
		slog.Error("Failed to read template file", "path", tmplPath, "error", err)
		return fmt.Errorf("failed to read template %s: %w", tmplPath, err)
	}

	tmpl, err := template.New(templateName).Parse(string(tmplBytes))
	if err != nil {
		return fmt.Errorf("failed to parse template %s: %w", tmplPath, err)
	}

	var body bytes.Buffer
	if err := tmpl.Execute(&body, data); err != nil {
		return fmt.Errorf("failed to execute template %s: %w", tmplPath, err)
	}

	return s.Send(ctx, interfaces.NotifyMessage{
		To:      to,
		Subject: s.subjectFromTemplate(templateName),
		Body:    body.String(),
		IsHTML:  true,
	})
}

func (e *SMTPSender) SendWelcomeEmail(ctx context.Context, to, username string) error {
	return e.SendTemplate(ctx, to, "welcome", map[string]interface{}{
		"Username": username,
	})
}

func (s *SMTPSender) subjectFromTemplate(templateName string) string {
	switch templateName {
	case "verify_email":
		return "Подтверждение email в GeoGuide"
	case "welcome":
		return "Добро пожаловать в GeoGuide!"
	case "review_moderation":
		return "Ваш отзыв прошел модерацию"
	case "password_reset":
		return "Восстановление пароля"
	case "email_login_second_factor":
		return "GeoGuide: код подтверждения входа"
	case "email_contact_change":
		return "GeoGuide: подтверждение нового email"
	case "email_factor_management":
		return "GeoGuide: подтверждение изменения второго фактора"
	case "email_factor_enrollment":
		return "GeoGuide: подключение двухфакторной аутентификации"
	case "email_password_change_second_factor":
		return "GeoGuide: код подтверждения смены пароля"
	case "login_notification":
		return "Уведомление о входе в аккаунт"
	default:
		return "Уведомление от GeoGuide"
	}
}

func (e *SMTPSender) SendUserBlockedNotification(ctx context.Context, to, username, reason string) error {
	return e.SendTemplate(ctx, to, "user_blocked", map[string]interface{}{
		"Username": username,
		"Reason":   reason,
		"Time":     time.Now().Format("02.01.2006 15:04:05"),
	})
}

func (e *SMTPSender) SendUserUnblockedNotification(ctx context.Context, to, username string) error {
	return e.SendTemplate(ctx, to, "user_unblocked", map[string]interface{}{
		"Username": username,
		"Time":     time.Now().Format("02.01.2006 15:04:05"),
	})
}

func (s *SMTPSender) SendLoginNotification(ctx context.Context, to, username, ip, userAgent string) error {
	return s.SendTemplate(ctx, to, "login_notification", map[string]interface{}{
		"Username":  username,
		"IP":        ip,
		"UserAgent": userAgent,
		"Time":      time.Now().Format("02.01.2006 15:04:05"),
	})
}

func (s *SMTPSender) SendVerificationEmail(
	ctx context.Context,
	to, code string,
) error {
	err := s.SendTemplate(ctx, to, "verify_email",
		map[string]interface{}{
			"Code": code,
			"TTL":  time.Now().UTC().Add(15 * time.Minute).Format("02.01.2006 15:04 UTC"),
		},
	)

	if err != nil {
		return fmt.Errorf("send verification email: %w", err)
	}

	return nil
}
