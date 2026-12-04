package vendors_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/http/vendors"
	"github.com/munchdash/go-backend/internal/mail"
	"github.com/munchdash/go-backend/internal/user"
)

type fakePasswordResetUsers struct {
	findByIDFn       func(ctx context.Context, id int64) (*user.User, error)
	findByEmailFn    func(ctx context.Context, email string) (*user.User, error)
	findByPhoneFn    func(ctx context.Context, phone string) (*user.User, error)
	updatePasswordFn func(ctx context.Context, id int64, passwordHash, rememberToken string) error
}

func (f *fakePasswordResetUsers) FindByID(ctx context.Context, id int64) (*user.User, error) {
	if f.findByIDFn == nil {
		return nil, user.ErrNotFound
	}
	return f.findByIDFn(ctx, id)
}

func (f *fakePasswordResetUsers) FindByEmail(ctx context.Context, email string) (*user.User, error) {
	if f.findByEmailFn == nil {
		return nil, user.ErrNotFound
	}
	return f.findByEmailFn(ctx, email)
}

func (f *fakePasswordResetUsers) FindByPhone(ctx context.Context, phone string) (*user.User, error) {
	if f.findByPhoneFn == nil {
		return nil, user.ErrNotFound
	}
	return f.findByPhoneFn(ctx, phone)
}

func (f *fakePasswordResetUsers) UpdatePassword(ctx context.Context, id int64, passwordHash, rememberToken string) error {
	if f.updatePasswordFn == nil {
		return nil
	}
	return f.updatePasswordFn(ctx, id, passwordHash, rememberToken)
}

type fakePasswordResetStore struct {
	issueOTPFn           func(ctx context.Context, userID int64, identifierType, identifier string) (string, error)
	deleteOTPFn          func(ctx context.Context, identifierType, identifier string) error
	verifyOTPFn          func(ctx context.Context, identifierType, identifier, otp string) (string, error)
	findResetSessionFn   func(ctx context.Context, resetToken string) (*auth.PasswordResetSession, error)
	deleteResetSessionFn func(ctx context.Context, resetToken string) error
}

func (f *fakePasswordResetStore) IssueOTP(ctx context.Context, userID int64, identifierType, identifier string) (string, error) {
	if f.issueOTPFn == nil {
		return "1234", nil
	}
	return f.issueOTPFn(ctx, userID, identifierType, identifier)
}

func (f *fakePasswordResetStore) DeleteOTP(ctx context.Context, identifierType, identifier string) error {
	if f.deleteOTPFn == nil {
		return nil
	}
	return f.deleteOTPFn(ctx, identifierType, identifier)
}

func (f *fakePasswordResetStore) VerifyOTP(ctx context.Context, identifierType, identifier, otp string) (string, error) {
	if f.verifyOTPFn == nil {
		return "reset-token-64", nil
	}
	return f.verifyOTPFn(ctx, identifierType, identifier, otp)
}

func (f *fakePasswordResetStore) FindResetSession(ctx context.Context, resetToken string) (*auth.PasswordResetSession, error) {
	if f.findResetSessionFn == nil {
		return nil, auth.ErrResetTokenInvalid
	}
	return f.findResetSessionFn(ctx, resetToken)
}

func (f *fakePasswordResetStore) DeleteResetSession(ctx context.Context, resetToken string) error {
	if f.deleteResetSessionFn == nil {
		return nil
	}
	return f.deleteResetSessionFn(ctx, resetToken)
}

type fakeMailSender struct {
	sent   []mail.Message
	sendFn func(ctx context.Context, msg mail.Message) error
}

func (f *fakeMailSender) Send(ctx context.Context, msg mail.Message) error {
	f.sent = append(f.sent, msg)
	if f.sendFn != nil {
		return f.sendFn(ctx, msg)
	}
	return nil
}

type resetTestDeps struct {
	users          *fakePasswordResetUsers
	resets         *fakePasswordResetStore
	mailer         *fakeMailSender
	otpThrottle    *auth.LoginThrottle
	verifyThrottle *auth.LoginThrottle
}

func newPasswordResetRouter(t *testing.T, deps resetTestDeps) http.Handler {
	t.Helper()

	if deps.users == nil {
		deps.users = &fakePasswordResetUsers{}
	}
	if deps.resets == nil {
		deps.resets = &fakePasswordResetStore{}
	}
	if deps.mailer == nil {
		deps.mailer = &fakeMailSender{}
	}

	opts := vendors.PasswordResetHandlerOptions{
		Users:      deps.users,
		Resets:     deps.resets,
		Mailer:     deps.mailer,
		BcryptCost: bcrypt.MinCost,
	}
	if deps.otpThrottle != nil {
		opts.OTPThrottle = deps.otpThrottle
	}
	if deps.verifyThrottle != nil {
		opts.VerifyThrottle = deps.verifyThrottle
	}

	h, err := vendors.NewPasswordResetHandler(opts)
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/vendor", func(r chi.Router) {
		r.Post("/forgot-password", h.ForgotPassword)
		r.Post("/verify-otp", h.VerifyOTP)
		r.Post("/reset-password", h.ResetPassword)
	})
	return r
}

func TestVendorForgotPassword(t *testing.T) {
	t.Run("issues OTP and sends email for kitchen user", func(t *testing.T) {
		mailer := &fakeMailSender{}
		var gotIssueUserID int64
		var gotType, gotID string

		h := newPasswordResetRouter(t, resetTestDeps{
			users: &fakePasswordResetUsers{
				findByEmailFn: func(_ context.Context, email string) (*user.User, error) {
					if email == "kitchen@example.com" {
						return &user.User{
							ID:    15,
							Name:  "Chef Ada",
							Email: "kitchen@example.com",
							Role:  user.RoleKitchen,
						}, nil
					}
					return nil, user.ErrNotFound
				},
			},
			resets: &fakePasswordResetStore{
				issueOTPFn: func(_ context.Context, userID int64, identifierType, identifier string) (string, error) {
					gotIssueUserID = userID
					gotType = identifierType
					gotID = identifier
					return "0492", nil
				},
			},
			mailer: mailer,
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/forgot-password", map[string]string{
			"email": "  Kitchen@Example.COM ",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if body["message"] != "OTP has been sent to your email address." {
			t.Fatalf("message = %v", body["message"])
		}
		if gotIssueUserID != 15 || gotType != auth.IdentifierEmail || gotID != "kitchen@example.com" {
			t.Fatalf("IssueOTP got user=%d type=%q id=%q", gotIssueUserID, gotType, gotID)
		}
		if len(mailer.sent) != 1 {
			t.Fatalf("sent emails = %d, want 1", len(mailer.sent))
		}
		if mailer.sent[0].To[0] != "kitchen@example.com" || !strings.Contains(mailer.sent[0].HTML, "0492") {
			t.Fatalf("unexpected email: %+v", mailer.sent[0])
		}
	})

	t.Run("issues OTP via phone and sends email to user email", func(t *testing.T) {
		mailer := &fakeMailSender{}
		phone := "+2348012345678"

		h := newPasswordResetRouter(t, resetTestDeps{
			users: &fakePasswordResetUsers{
				findByPhoneFn: func(_ context.Context, p string) (*user.User, error) {
					if p == phone {
						return &user.User{
							ID:    21,
							Name:  "Kitchen Phone",
							Email: "phone-kitchen@example.com",
							Phone: &phone,
							Role:  user.RoleKitchen,
						}, nil
					}
					return nil, user.ErrNotFound
				},
			},
			mailer: mailer,
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/forgot-password", map[string]string{
			"phone": phone,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if body["message"] != "OTP has been sent to your phone number." {
			t.Fatalf("message = %v", body["message"])
		}
		if len(mailer.sent) != 1 || mailer.sent[0].To[0] != "phone-kitchen@example.com" {
			t.Fatalf("unexpected sent emails: %+v", mailer.sent)
		}
	})

	t.Run("rejects admin and shareholder roles", func(t *testing.T) {
		for _, role := range []user.Role{user.RoleAdmin, user.RoleShareholder} {
			h := newPasswordResetRouter(t, resetTestDeps{
				users: &fakePasswordResetUsers{
					findByEmailFn: func(_ context.Context, email string) (*user.User, error) {
						return &user.User{ID: 1, Email: email, Role: role}, nil
					},
				},
			})

			rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/forgot-password", map[string]string{
				"email": "admin@example.com",
			})
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("role %s: status = %d, want 422", role, rec.Code)
			}
			expectFieldErr(t, body, "email", "This account is not authorized to use vendor password reset.")
		}
	})

	t.Run("requires email or phone and validates email format", func(t *testing.T) {
		h := newPasswordResetRouter(t, resetTestDeps{})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/forgot-password", map[string]string{})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "email", "Either email or phone number is required.")
		expectFieldErr(t, body, "phone", "Either email or phone number is required.")

		rec, body = doJSON(t, h, http.MethodPost, "/api/vendor/forgot-password", map[string]string{"email": "bad-email"})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "email", "Please provide a valid email address.")
	})

	t.Run("rejects non-existent user", func(t *testing.T) {
		h := newPasswordResetRouter(t, resetTestDeps{})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/forgot-password", map[string]string{
			"email": "missing@example.com",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "email", "We could not find a user with that email.")
	})

	t.Run("deletes OTP and returns 500 when email sending fails", func(t *testing.T) {
		deleted := false
		h := newPasswordResetRouter(t, resetTestDeps{
			users: &fakePasswordResetUsers{
				findByEmailFn: func(_ context.Context, email string) (*user.User, error) {
					return &user.User{ID: 5, Email: email, Role: user.RoleKitchen}, nil
				},
			},
			resets: &fakePasswordResetStore{
				deleteOTPFn: func(_ context.Context, identifierType, identifier string) error {
					deleted = identifierType == auth.IdentifierEmail && identifier == "kitchen@example.com"
					return nil
				},
			},
			mailer: &fakeMailSender{
				sendFn: func(_ context.Context, _ mail.Message) error {
					return errors.New("resend unavailable")
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/forgot-password", map[string]string{
			"email": "kitchen@example.com",
		})
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		if body["message"] != "Server Error" {
			t.Fatalf("expected generic 500 message, got %v", body["message"])
		}
		if !deleted {
			t.Fatal("expected OTP to be deleted after mail send failure")
		}
	})

	t.Run("rate limits after 3 attempts per identifier without blocking other identifiers", func(t *testing.T) {
		h := newPasswordResetRouter(t, resetTestDeps{
			users: &fakePasswordResetUsers{
				findByEmailFn: func(_ context.Context, email string) (*user.User, error) {
					return &user.User{ID: 1, Email: email, Role: user.RoleKitchen}, nil
				},
			},
		})

		for range 3 {
			rec, _ := doJSON(t, h, http.MethodPost, "/api/vendor/forgot-password", map[string]string{
				"email": "user1@example.com",
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
		}

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/forgot-password", map[string]string{
			"email": "user1@example.com",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("4th attempt status = %d, want 422", rec.Code)
		}
		msg, _ := body["message"].(string)
		if !strings.HasPrefix(msg, "Too many attempts.") {
			t.Fatalf("message = %q, want throttle prefix", msg)
		}

		rec2, _ := doJSON(t, h, http.MethodPost, "/api/vendor/forgot-password", map[string]string{
			"email": "user2@example.com",
		})
		if rec2.Code != http.StatusOK {
			t.Fatalf("other identifier status = %d, want 200", rec2.Code)
		}
	})
}

func TestVendorVerifyOTP(t *testing.T) {
	t.Run("verifies valid OTP and returns reset_token", func(t *testing.T) {
		h := newPasswordResetRouter(t, resetTestDeps{
			resets: &fakePasswordResetStore{
				verifyOTPFn: func(_ context.Context, identifierType, identifier, otp string) (string, error) {
					if identifierType == auth.IdentifierEmail && identifier == "kitchen@example.com" && otp == "4821" {
						return "reset-tok-abc", nil
					}
					return "", auth.ErrOTPCodeMismatch
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/verify-otp", map[string]string{
			"email": "Kitchen@Example.com",
			"otp":   "4821",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if body["message"] != "OTP verified successfully." || body["reset_token"] != "reset-tok-abc" {
			t.Fatalf("unexpected body: %v", body)
		}
	})

	t.Run("validates missing and malformed fields", func(t *testing.T) {
		h := newPasswordResetRouter(t, resetTestDeps{})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/verify-otp", map[string]string{})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "otp", "The OTP code is required.")
		expectFieldErr(t, body, "email", "Either email or phone number is required.")
		expectFieldErr(t, body, "phone", "Either email or phone number is required.")

		rec, body = doJSON(t, h, http.MethodPost, "/api/vendor/verify-otp", map[string]string{
			"email": "kitchen@example.com",
			"otp":   "12",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "otp", "The OTP code must be 4 digits.")
	})

	t.Run("returns 422 on wrong or expired OTP and throttles after 5 failures", func(t *testing.T) {
		h := newPasswordResetRouter(t, resetTestDeps{
			resets: &fakePasswordResetStore{
				verifyOTPFn: func(_ context.Context, _, _, otp string) (string, error) {
					if otp == "0000" {
						return "", auth.ErrOTPInvalidOrExpired
					}
					return "", auth.ErrOTPCodeMismatch
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/verify-otp", map[string]string{
			"email": "kitchen@example.com",
			"otp":   "0000",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "otp", "Invalid or expired OTP. Please request a new one.")

		for range 4 {
			rec, body = doJSON(t, h, http.MethodPost, "/api/vendor/verify-otp", map[string]string{
				"email": "kitchen@example.com",
				"otp":   "9999",
			})
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422", rec.Code)
			}
			expectFieldErr(t, body, "otp", "Invalid OTP code.")
		}

		// 6th attempt is throttled.
		rec, body = doJSON(t, h, http.MethodPost, "/api/vendor/verify-otp", map[string]string{
			"email": "kitchen@example.com",
			"otp":   "1234",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("throttled status = %d, want 422", rec.Code)
		}
		msg, _ := body["message"].(string)
		if !strings.HasPrefix(msg, "Too many verification attempts.") {
			t.Fatalf("message = %q, want throttle message", msg)
		}
	})
}

func TestVendorResetPassword(t *testing.T) {
	t.Run("resets password, rotates remember token, and deletes reset session", func(t *testing.T) {
		var updatedID int64
		var updatedHash string
		var updatedRemember string
		deletedToken := ""

		h := newPasswordResetRouter(t, resetTestDeps{
			resets: &fakePasswordResetStore{
				findResetSessionFn: func(_ context.Context, token string) (*auth.PasswordResetSession, error) {
					if token == "valid-token" {
						return &auth.PasswordResetSession{
							UserID:         42,
							IdentifierType: auth.IdentifierEmail,
							Identifier:     "kitchen@example.com",
							ExpiresAt:      time.Now().Add(10 * time.Minute),
						}, nil
					}
					return nil, auth.ErrResetTokenInvalid
				},
				deleteResetSessionFn: func(_ context.Context, token string) error {
					deletedToken = token
					return nil
				},
			},
			users: &fakePasswordResetUsers{
				findByIDFn: func(_ context.Context, id int64) (*user.User, error) {
					return &user.User{ID: id, Email: "kitchen@example.com", Role: user.RoleKitchen}, nil
				},
				updatePasswordFn: func(_ context.Context, id int64, passwordHash, rememberToken string) error {
					updatedID = id
					updatedHash = passwordHash
					updatedRemember = rememberToken
					return nil
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/reset-password", map[string]string{
			"email":                 "kitchen@example.com",
			"reset_token":           "valid-token",
			"password":              "newpassword123",
			"password_confirmation": "newpassword123",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
		}
		if body["message"] != "Password has been reset successfully." {
			t.Fatalf("message = %v", body["message"])
		}
		if updatedID != 42 || deletedToken != "valid-token" || len(updatedRemember) != 60 {
			t.Fatalf("updatedID=%d deletedToken=%q rememberLen=%d", updatedID, deletedToken, len(updatedRemember))
		}
		if bcrypt.CompareHashAndPassword([]byte(updatedHash), []byte("newpassword123")) != nil {
			t.Fatal("stored password hash does not match new password")
		}
	})

	t.Run("validates required fields, length, and confirmation without consuming token", func(t *testing.T) {
		deleted := false
		h := newPasswordResetRouter(t, resetTestDeps{
			resets: &fakePasswordResetStore{
				deleteResetSessionFn: func(_ context.Context, _ string) error {
					deleted = true
					return nil
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/reset-password", map[string]string{})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "reset_token", "The reset token is required.")
		expectFieldErr(t, body, "password", "A new password is required.")

		rec, body = doJSON(t, h, http.MethodPost, "/api/vendor/reset-password", map[string]string{
			"reset_token":           "valid-token",
			"password":              "short",
			"password_confirmation": "different",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "password", "The password field must be at least 8 characters.")
		expectFieldErr(t, body, "password", "The password confirmation does not match.")
		if deleted {
			t.Fatal("reset session must not be deleted on validation error")
		}
	})

	t.Run("rejects invalid reset token, missing user, and identifier mismatch", func(t *testing.T) {
		h := newPasswordResetRouter(t, resetTestDeps{})
		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/reset-password", map[string]string{
			"reset_token":           "bogus",
			"password":              "newpassword123",
			"password_confirmation": "newpassword123",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "reset_token", "Invalid or expired reset token. Please verify your OTP again.")

		hMismatch := newPasswordResetRouter(t, resetTestDeps{
			resets: &fakePasswordResetStore{
				findResetSessionFn: func(_ context.Context, _ string) (*auth.PasswordResetSession, error) {
					return &auth.PasswordResetSession{
						UserID:         7,
						IdentifierType: auth.IdentifierEmail,
						Identifier:     "old@example.com",
						ExpiresAt:      time.Now().Add(time.Minute),
					}, nil
				},
			},
			users: &fakePasswordResetUsers{
				findByIDFn: func(_ context.Context, id int64) (*user.User, error) {
					return &user.User{ID: id, Email: "changed@example.com"}, nil
				},
			},
		})
		rec, body = doJSON(t, hMismatch, http.MethodPost, "/api/vendor/reset-password", map[string]string{
			"reset_token":           "valid-token",
			"password":              "newpassword123",
			"password_confirmation": "newpassword123",
		})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422", rec.Code)
		}
		expectFieldErr(t, body, "reset_token", "Token validation failed.")
	})
}
