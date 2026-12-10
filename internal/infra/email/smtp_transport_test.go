package email

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/Neratus/geoguide/internal/domain/interfaces"
)

func TestSMTPSettings(t *testing.T) {
	for _, tc := range []struct {
		host, user, pass, mode string
		valid                  bool
	}{
		{"mailhog", "", "", "plain", true},
		{"smtp.example.com", "", "", "plain", false},
		{"mailhog", "user", "secret", "plain", false},
		{"smtp.example.com", "user", "secret", "starttls", true},
		{"smtp.example.com", "user", "", "starttls", false},
		{"smtp.example.com", "", "", "implicit", true},
	} {
		err := validateSMTPSettings(tc.host, "sender@example.com", tc.user, tc.pass, tc.mode, 1025)
		if (err == nil) != tc.valid {
			t.Errorf("host=%s mode=%s: %v", tc.host, tc.mode, err)
		}
	}
}

func TestSMTPHonorsContextDeadline(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan struct{})
	defer close(done)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		<-done
	}()
	sender := &SMTPSender{from: "sender@example.com", host: "127.0.0.1", port: listener.Addr().(*net.TCPAddr).Port, tlsMode: "plain"}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = sender.Send(ctx, interfaces.NotifyMessage{To: "receiver@example.com", Subject: "test", Body: "test"})
	if err == nil {
		t.Fatal("SMTP unexpectedly succeeded")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("SMTP did not honor deadline")
	}
}
