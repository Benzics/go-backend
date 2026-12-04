package mail_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/munchdash/go-backend/internal/mail"
)

func TestResendSender(t *testing.T) {
	t.Run("sends email payload to Resend /emails endpoint", func(t *testing.T) {
		var gotAuth string
		var gotContentType string
		var gotMethod string
		var gotPath string
		var gotBody map[string]any

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotAuth = r.Header.Get("Authorization")
			gotContentType = r.Header.Get("Content-Type")
			gotMethod = r.Method
			gotPath = r.URL.Path

			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Errorf("decode request body: %v", err)
			}

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"email_123"}`))
		}))
		defer srv.Close()

		sender, err := mail.NewResendSender("re_test_key", "MunchDash <info@munchdashng.com>", mail.WithBaseURL(srv.URL))
		if err != nil {
			t.Fatalf("NewResendSender: %v", err)
		}

		msg := mail.PasswordResetOTPMessage("chef@example.com", "Chef Ada", "4821", 10*time.Minute)
		if err := sender.Send(context.Background(), msg); err != nil {
			t.Fatalf("Send: %v", err)
		}

		if gotMethod != http.MethodPost || gotPath != "/emails" {
			t.Fatalf("request = %s %s, want POST /emails", gotMethod, gotPath)
		}
		if gotAuth != "Bearer re_test_key" {
			t.Fatalf("Authorization = %q, want Bearer re_test_key", gotAuth)
		}
		if gotContentType != "application/json" {
			t.Fatalf("Content-Type = %q, want application/json", gotContentType)
		}
		if gotBody["from"] != "MunchDash <info@munchdashng.com>" {
			t.Fatalf("from = %v", gotBody["from"])
		}
		if gotBody["subject"] != "Password Reset OTP" {
			t.Fatalf("subject = %v", gotBody["subject"])
		}
		to, _ := gotBody["to"].([]any)
		if len(to) != 1 || to[0] != "chef@example.com" {
			t.Fatalf("to = %v", gotBody["to"])
		}
		htmlBody, _ := gotBody["html"].(string)
		textBody, _ := gotBody["text"].(string)
		if !strings.Contains(htmlBody, "4821") || !strings.Contains(textBody, "4821") {
			t.Fatalf("expected OTP 4821 in html and text bodies")
		}
	})

	t.Run("returns descriptive error on non-2xx Resend API response", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"statusCode":422,"name":"validation_error","message":"The domain is not verified."}`))
		}))
		defer srv.Close()

		sender, err := mail.NewResendSender("re_secret_123", "info@munchdashng.com", mail.WithBaseURL(srv.URL))
		if err != nil {
			t.Fatal(err)
		}

		err = sender.Send(context.Background(), mail.Message{
			To:      []string{"chef@example.com"},
			Subject: "Test",
			Text:    "Body",
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if !strings.Contains(err.Error(), "The domain is not verified.") {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.Contains(err.Error(), "re_secret_123") {
			t.Fatalf("error must not leak api key: %v", err)
		}
	})

	t.Run("validates constructor arguments and message fields", func(t *testing.T) {
		if _, err := mail.NewResendSender("", "info@munchdashng.com"); err == nil {
			t.Fatal("expected error for empty api key")
		}
		if _, err := mail.NewResendSender("re_key", ""); err == nil {
			t.Fatal("expected error for empty from address")
		}

		sender, err := mail.NewResendSender("re_key", "info@munchdashng.com")
		if err != nil {
			t.Fatal(err)
		}
		if err := sender.Send(context.Background(), mail.Message{Subject: "S", Text: "T"}); err == nil {
			t.Fatal("expected error for missing recipients")
		}
		if err := sender.Send(context.Background(), mail.Message{To: []string{"a@b.com"}, Text: "T"}); err == nil {
			t.Fatal("expected error for missing subject")
		}
		if err := sender.Send(context.Background(), mail.Message{To: []string{"a@b.com"}, Subject: "S"}); err == nil {
			t.Fatal("expected error for missing body")
		}
	})
}

func TestPasswordResetOTPMessageEscapesHTML(t *testing.T) {
	msg := mail.PasswordResetOTPMessage("chef@example.com", `<script>alert("x")</script>`, "0042", 10*time.Minute)
	if strings.Contains(msg.HTML, "<script>") {
		t.Fatalf("expected HTML to escape recipient name: %s", msg.HTML)
	}
	if !strings.Contains(msg.HTML, "&lt;script&gt;") {
		t.Fatalf("expected escaped script tag in HTML: %s", msg.HTML)
	}
	if !strings.Contains(msg.HTML, "0042") || !strings.Contains(msg.Text, "0042") {
		t.Fatalf("expected zero-padded OTP 0042 to be preserved")
	}
}
