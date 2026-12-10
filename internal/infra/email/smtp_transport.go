package email

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
)

const smtpTimeout = 20 * time.Second

func validateSMTPAddress(value string) error {
	if strings.ContainsAny(value, "\r\n") {
		return errors.New("invalid SMTP address")
	}
	address, err := mail.ParseAddress(value)
	if err != nil || address.Name != "" || address.Address != value {
		return errors.New("invalid SMTP address")
	}
	return nil
}

func (s *SMTPSender) Send(ctx context.Context, msg interfaces.NotifyMessage) error {
	if err := validateSMTPAddress(msg.To); err != nil {
		return err
	}
	if strings.ContainsAny(msg.Subject, "\r\n") {
		return errors.New("invalid email subject")
	}
	ctx, cancel := context.WithTimeout(ctx, smtpTimeout)
	defer cancel()
	address := net.JoinHostPort(s.host, strconv.Itoa(s.port))
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return fmt.Errorf("SMTP connect: %w", err)
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	rawConn := conn
	stop := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	defer stop()
	tlsConfig := &tls.Config{ServerName: s.host, MinVersion: tls.VersionTLS12}
	if s.tlsMode == "implicit" {
		secure := tls.Client(conn, tlsConfig)
		if err := secure.HandshakeContext(ctx); err != nil {
			return err
		}
		conn = secure
	}
	client, err := smtp.NewClient(conn, s.host)
	if err != nil {
		return err
	}
	defer client.Close()
	if s.tlsMode == "starttls" {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("SMTP server does not offer STARTTLS")
		}
		if err := client.StartTLS(tlsConfig); err != nil {
			return err
		}
	}
	if s.username != "" {
		if err := client.Auth(smtp.PlainAuth("", s.username, s.password, s.host)); err != nil {
			return err
		}
	}
	if err := client.Mail(s.from); err != nil {
		return err
	}
	if err := client.Rcpt(msg.To); err != nil {
		return err
	}
	writer, err := client.Data()
	if err != nil {
		return err
	}
	contentType := "text/plain"
	if msg.IsHTML {
		contentType = "text/html"
	}
	_, err = fmt.Fprintf(writer, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: %s; charset=UTF-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n", s.from, msg.To, mime.BEncoding.Encode("UTF-8", msg.Subject), time.Now().Format(time.RFC1123Z), contentType)
	if err != nil {
		return err
	}
	body := quotedprintable.NewWriter(writer)
	if _, err := io.WriteString(body, msg.Body); err != nil {
		return err
	}
	if err := body.Close(); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	// DATA accepted: QUIT failure must not turn an accepted message into a retry.
	_ = client.Quit()
	return nil
}

// Keep all SMTP credentials out of plaintext sessions.
func validateSMTPSettings(host, from, username, password, mode string, port int) error {
	if host == "" || port < 1 || port > 65535 {
		return errors.New("invalid SMTP endpoint")
	}
	if err := validateSMTPAddress(from); err != nil {
		return err
	}
	switch mode {
	case "plain":
		if host != "mailhog" && host != "localhost" && host != "127.0.0.1" && host != "::1" {
			return errors.New("plaintext SMTP permitted only for local mail testing")
		}
		if username != "" || password != "" {
			return errors.New("SMTP credentials require TLS")
		}
	case "starttls", "implicit":
		if (username == "") != (password == "") {
			return errors.New("SMTP username and password must both be configured")
		}
	default:
		return errors.New("invalid SMTP TLS mode")
	}
	return nil
}
