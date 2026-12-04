package vendors_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/http/vendors"
	"github.com/munchdash/go-backend/internal/mail"
	"github.com/munchdash/go-backend/internal/user"
)

type fakeEmailVerificationUsers struct {
	markVerifiedFn func(ctx context.Context, id int64) (*user.User, error)
}

func (f *fakeEmailVerificationUsers) MarkEmailVerified(ctx context.Context, id int64) (*user.User, error) {
	if f.markVerifiedFn == nil {
		now := time.Now().UTC()
		return &user.User{
			ID:              id,
			Name:            "Chef Ada",
			Email:           "kitchen@example.com",
			Role:            user.RoleKitchen,
			Status:          user.StatusActive,
			EmailVerifiedAt: &now,
		}, nil
	}
	return f.markVerifiedFn(ctx, id)
}

type fakeEmailVerificationStore struct {
	issueOTPFn  func(ctx context.Context, userID int64, email string) (string, error)
	deleteOTPFn func(ctx context.Context, userID int64) error
	verifyOTPFn func(ctx context.Context, userID int64, email, otp string) error
}

func (f *fakeEmailVerificationStore) IssueOTP(ctx context.Context, userID int64, email string) (string, error) {
	if f.issueOTPFn == nil {
		return "4829", nil
	}
	return f.issueOTPFn(ctx, userID, email)
}

func (f *fakeEmailVerificationStore) DeleteOTP(ctx context.Context, userID int64) error {
	if f.deleteOTPFn == nil {
		return nil
	}
	return f.deleteOTPFn(ctx, userID)
}

func (f *fakeEmailVerificationStore) VerifyOTP(ctx context.Context, userID int64, email, otp string) error {
	if f.verifyOTPFn == nil {
		return nil
	}
	return f.verifyOTPFn(ctx, userID, email, otp)
}

type emailVerifyTestDeps struct {
	users          *fakeEmailVerificationUsers
	verifications  *fakeEmailVerificationStore
	mailer         *fakeMailSender
	sendThrottle   *auth.LoginThrottle
	verifyThrottle *auth.LoginThrottle
	currentUser    *user.User
}

func newEmailVerificationRouter(t *testing.T, deps emailVerifyTestDeps) http.Handler {
	t.Helper()

	if deps.users == nil {
		deps.users = &fakeEmailVerificationUsers{}
	}
	if deps.verifications == nil {
		deps.verifications = &fakeEmailVerificationStore{}
	}
	if deps.mailer == nil {
		deps.mailer = &fakeMailSender{}
	}

	opts := vendors.EmailVerificationHandlerOptions{
		Users:         deps.users,
		Verifications: deps.verifications,
		Mailer:        deps.mailer,
		CurrentUser: func(context.Context) (*user.User, bool) {
			if deps.currentUser == nil {
				return nil, false
			}
			return deps.currentUser, true
		},
	}
	if deps.sendThrottle != nil {
		opts.SendThrottle = deps.sendThrottle
	}
	if deps.verifyThrottle != nil {
		opts.VerifyThrottle = deps.verifyThrottle
	}

	h, err := vendors.NewEmailVerificationHandler(opts)
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/vendor", func(r chi.Router) {
		r.Post("/email/verification-code", h.SendCode)
		r.Post("/email/verify", h.Verify)
	})
	return r
}

func TestVendorEmailVerificationSendCode(t *testing.T) {
	t.Run("requires authenticated user", func(t *testing.T) {
		h := newEmailVerificationRouter(t, emailVerifyTestDeps{})

		rec, _ := doJSON(t, h, http.MethodPost, "/api/vendor/email/verification-code", nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("returns already_verified when email is already confirmed", func(t *testing.T) {
		verifiedAt := time.Now().UTC()
		mailer := &fakeMailSender{}
		issueCalled := false

		h := newEmailVerificationRouter(t, emailVerifyTestDeps{
			currentUser: &user.User{
				ID:              10,
				Name:            "Chef Ada",
				Email:           "kitchen@example.com",
				Role:            user.RoleKitchen,
				EmailVerifiedAt: &verifiedAt,
			},
			mailer: mailer,
			verifications: &fakeEmailVerificationStore{
				issueOTPFn: func(context.Context, int64, string) (string, error) {
					issueCalled = true
					return "1234", nil
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/email/verification-code", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if issueCalled {
			t.Fatal("expected IssueOTP not to be called for already verified user")
		}
		if len(mailer.sent) != 0 {
			t.Fatalf("expected no email sent, got %d", len(mailer.sent))
		}
		if body["already_verified"] != true {
			t.Fatalf("already_verified = %v, want true", body["already_verified"])
		}
	})

	t.Run("issues 4-digit OTP, emails vendor, and enforces resend cooldown", func(t *testing.T) {
		mailer := &fakeMailSender{}
		var gotUserID int64
		var gotEmail string

		h := newEmailVerificationRouter(t, emailVerifyTestDeps{
			currentUser: &user.User{
				ID:    15,
				Name:  "Chef Ada",
				Email: "Kitchen@Example.com",
				Role:  user.RoleKitchen,
			},
			mailer: mailer,
			verifications: &fakeEmailVerificationStore{
				issueOTPFn: func(_ context.Context, userID int64, email string) (string, error) {
					gotUserID = userID
					gotEmail = email
					return "4829", nil
				},
			},
			sendThrottle: auth.NewLoginThrottle(1, 60*time.Second),
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/email/verification-code", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if gotUserID != 15 || gotEmail != "kitchen@example.com" {
			t.Fatalf("IssueOTP called with (%d, %q), want (15, %q)", gotUserID, gotEmail, "kitchen@example.com")
		}
		if len(mailer.sent) != 1 {
			t.Fatalf("sent emails = %d, want 1", len(mailer.sent))
		}
		if !strings.Contains(mailer.sent[0].Text, "4829") {
			t.Fatalf("email text missing OTP: %q", mailer.sent[0].Text)
		}
		if retryAfter, _ := body["retry_after"].(float64); retryAfter != 60 {
			t.Fatalf("retry_after = %v, want 60", body["retry_after"])
		}

		// Immediate second request should hit resend cooldown.
		second, _ := doJSON(t, h, http.MethodPost, "/api/vendor/email/verification-code", nil)
		if second.Code != http.StatusTooManyRequests {
			t.Fatalf("second status = %d, want 429: %s", second.Code, second.Body.String())
		}
		if second.Header().Get("Retry-After") == "" {
			t.Fatal("expected Retry-After header on 429 response")
		}
	})

	t.Run("deletes OTP when mail delivery fails", func(t *testing.T) {
		deletedUserID := int64(0)
		h := newEmailVerificationRouter(t, emailVerifyTestDeps{
			currentUser: &user.User{
				ID:    22,
				Name:  "Chef Ada",
				Email: "kitchen@example.com",
				Role:  user.RoleKitchen,
			},
			mailer: &fakeMailSender{
				sendFn: func(context.Context, mail.Message) error {
					return errors.New("resend unavailable")
				},
			},
			verifications: &fakeEmailVerificationStore{
				deleteOTPFn: func(_ context.Context, userID int64) error {
					deletedUserID = userID
					return nil
				},
			},
		})

		rec, _ := doJSON(t, h, http.MethodPost, "/api/vendor/email/verification-code", nil)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500: %s", rec.Code, rec.Body.String())
		}
		if deletedUserID != 22 {
			t.Fatalf("DeleteOTP userID = %d, want 22", deletedUserID)
		}
	})
}

func TestVendorEmailVerificationVerify(t *testing.T) {
	t.Run("requires authenticated user", func(t *testing.T) {
		h := newEmailVerificationRouter(t, emailVerifyTestDeps{})

		rec, _ := doJSON(t, h, http.MethodPost, "/api/vendor/email/verify", map[string]string{"otp": "1234"})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("validates OTP format", func(t *testing.T) {
		cases := []struct {
			name    string
			otp     string
			wantMsg string
		}{
			{
				name:    "missing otp",
				otp:     "",
				wantMsg: "The verification code is required.",
			},
			{
				name:    "too short",
				otp:     "123",
				wantMsg: "The verification code must be 4 digits.",
			},
			{
				name:    "too long",
				otp:     "12345",
				wantMsg: "The verification code must be 4 digits.",
			},
			{
				name:    "non numeric",
				otp:     "12ab",
				wantMsg: "The verification code must be 4 digits.",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				h := newEmailVerificationRouter(t, emailVerifyTestDeps{
					currentUser: &user.User{
						ID:    30,
						Name:  "Chef Ada",
						Email: "kitchen@example.com",
						Role:  user.RoleKitchen,
					},
				})

				rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/email/verify", map[string]string{"otp": tc.otp})
				if rec.Code != http.StatusUnprocessableEntity {
					t.Fatalf("status = %d, want 422: %s", rec.Code, rec.Body.String())
				}
				expectFieldErr(t, body, "otp", tc.wantMsg)
			})
		}
	})

	t.Run("verifies OTP and marks email verified", func(t *testing.T) {
		verifiedAt := time.Now().UTC().Truncate(time.Second)
		var gotUserID int64
		var gotEmail, gotOTP string
		markedID := int64(0)

		h := newEmailVerificationRouter(t, emailVerifyTestDeps{
			currentUser: &user.User{
				ID:    41,
				Name:  "Chef Ada",
				Email: "Kitchen@Example.com",
				Role:  user.RoleKitchen,
			},
			verifications: &fakeEmailVerificationStore{
				verifyOTPFn: func(_ context.Context, userID int64, email, otp string) error {
					gotUserID = userID
					gotEmail = email
					gotOTP = otp
					return nil
				},
			},
			users: &fakeEmailVerificationUsers{
				markVerifiedFn: func(_ context.Context, id int64) (*user.User, error) {
					markedID = id
					return &user.User{
						ID:              id,
						Name:            "Chef Ada",
						Email:           "Kitchen@Example.com",
						Role:            user.RoleKitchen,
						Status:          user.StatusActive,
						EmailVerifiedAt: &verifiedAt,
					}, nil
				},
			},
		})

		rec, body := doJSON(t, h, http.MethodPost, "/api/vendor/email/verify", map[string]string{"otp": " 4829 "})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if gotUserID != 41 || gotEmail != "kitchen@example.com" || gotOTP != "4829" {
			t.Fatalf("VerifyOTP called with (%d, %q, %q), want (41, %q, %q)", gotUserID, gotEmail, gotOTP, "kitchen@example.com", "4829")
		}
		if markedID != 41 {
			t.Fatalf("MarkEmailVerified id = %d, want 41", markedID)
		}

		userObj, ok := body["user"].(map[string]any)
		if !ok {
			t.Fatalf("expected user object in response: %v", body)
		}
		if userObj["email_verified_at"] == nil {
			t.Fatalf("expected non-nil email_verified_at in user response: %v", userObj)
		}
	})

	t.Run("rejects wrong and expired codes and throttles repeated failures", func(t *testing.T) {
		h := newEmailVerificationRouter(t, emailVerifyTestDeps{
			currentUser: &user.User{
				ID:    55,
				Name:  "Chef Ada",
				Email: "kitchen@example.com",
				Role:  user.RoleKitchen,
			},
			verifications: &fakeEmailVerificationStore{
				verifyOTPFn: func(_ context.Context, _ int64, _, otp string) error {
					if otp == "0000" {
						return auth.ErrOTPInvalidOrExpired
					}
					return auth.ErrOTPCodeMismatch
				},
			},
			verifyThrottle: auth.NewLoginThrottle(2, time.Minute),
		})

		rec1, body1 := doJSON(t, h, http.MethodPost, "/api/vendor/email/verify", map[string]string{"otp": "1111"})
		if rec1.Code != http.StatusUnprocessableEntity {
			t.Fatalf("rec1 status = %d, want 422", rec1.Code)
		}
		expectFieldErr(t, body1, "otp", "Invalid verification code.")

		rec2, body2 := doJSON(t, h, http.MethodPost, "/api/vendor/email/verify", map[string]string{"otp": "0000"})
		if rec2.Code != http.StatusUnprocessableEntity {
			t.Fatalf("rec2 status = %d, want 422", rec2.Code)
		}
		expectFieldErr(t, body2, "otp", "Invalid or expired verification code. Please request a new one.")

		rec3, body3 := doJSON(t, h, http.MethodPost, "/api/vendor/email/verify", map[string]string{"otp": "2222"})
		if rec3.Code != http.StatusUnprocessableEntity {
			t.Fatalf("rec3 status = %d, want 422", rec3.Code)
		}
		errs, _ := body3["errors"].(map[string]any)
		otpErrs, _ := errs["otp"].([]any)
		if len(otpErrs) == 0 || !strings.Contains(otpErrs[0].(string), "Too many verification attempts") {
			t.Fatalf("expected throttle message, got %v", body3)
		}
	})
}
