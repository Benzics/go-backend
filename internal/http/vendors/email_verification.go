package vendors

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/mail"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	defaultEmailVerifySendMaxAttempts  = 1
	defaultEmailVerifySendDecay        = 60 * time.Second
	defaultEmailVerifyCheckMaxAttempts = 5
	defaultEmailVerifyCheckDecay       = 5 * time.Minute

	msgVerificationOTPRequired = "The verification code is required."
	msgVerificationOTPSize     = "The verification code must be 4 digits."
	msgVerificationOTPExpired  = "Invalid or expired verification code. Please request a new one."
	msgVerificationOTPMismatch = "Invalid verification code."
)

type EmailVerificationUserStore interface {
	MarkEmailVerified(ctx context.Context, id int64) (*user.User, error)
}

type EmailVerificationStore interface {
	IssueOTP(ctx context.Context, userID int64, email string) (string, error)
	DeleteOTP(ctx context.Context, userID int64) error
	VerifyOTP(ctx context.Context, userID int64, email, otp string) error
}

type EmailVerificationHandlerOptions struct {
	Users          EmailVerificationUserStore
	Verifications  EmailVerificationStore
	Mailer         MailSender
	SendThrottle   LoginThrottler
	VerifyThrottle LoginThrottler
	CurrentUser    func(context.Context) (*user.User, bool)
}

type EmailVerificationHandler struct {
	users          EmailVerificationUserStore
	verifications  EmailVerificationStore
	mailer         MailSender
	sendThrottle   LoginThrottler
	verifyThrottle LoginThrottler
	currentUser    func(context.Context) (*user.User, bool)
}

func NewEmailVerificationHandler(opts EmailVerificationHandlerOptions) (*EmailVerificationHandler, error) {
	if opts.Users == nil {
		return nil, errors.New("vendor email verification handler: Users store is required")
	}
	if opts.Verifications == nil {
		return nil, errors.New("vendor email verification handler: Verifications store is required")
	}
	if opts.Mailer == nil {
		return nil, errors.New("vendor email verification handler: Mailer is required")
	}

	sendThrottle := opts.SendThrottle
	if sendThrottle == nil {
		sendThrottle = auth.NewLoginThrottle(defaultEmailVerifySendMaxAttempts, defaultEmailVerifySendDecay)
	}
	verifyThrottle := opts.VerifyThrottle
	if verifyThrottle == nil {
		verifyThrottle = auth.NewLoginThrottle(defaultEmailVerifyCheckMaxAttempts, defaultEmailVerifyCheckDecay)
	}
	currentUser := opts.CurrentUser
	if currentUser == nil {
		currentUser = auth.UserFromContext
	}

	return &EmailVerificationHandler{
		users:          opts.Users,
		verifications:  opts.Verifications,
		mailer:         opts.Mailer,
		sendThrottle:   sendThrottle,
		verifyThrottle: verifyThrottle,
		currentUser:    currentUser,
	}, nil
}

type sendVerificationCodeResponse struct {
	Message         string `json:"message"`
	AlreadyVerified bool   `json:"already_verified,omitempty"`
	RetryAfter      int    `json:"retry_after,omitempty"`
}

type verifyEmailRequest struct {
	OTP string `json:"otp"`
}

type verifyEmailResponse struct {
	Message string     `json:"message"`
	User    *user.User `json:"user"`
}

// SendCode handles POST /api/vendor/email/verification-code.
func (h *EmailVerificationHandler) SendCode(w http.ResponseWriter, r *http.Request) {
	u, ok := h.currentUser(r.Context())
	if !ok {
		api.Unauthenticated(w)
		return
	}

	if u.IsEmailVerified() {
		api.JSON(w, http.StatusOK, sendVerificationCodeResponse{
			Message:         "Your email address is already verified.",
			AlreadyVerified: true,
		})
		return
	}

	throttleKey := emailVerifySendThrottleKey(u.ID)
	if locked, retryAfter := h.sendThrottle.TooManyAttempts(throttleKey); locked {
		seconds := max(int(math.Ceil(retryAfter.Seconds())), 1)
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		api.JSON(w, http.StatusTooManyRequests, sendVerificationCodeResponse{
			Message:    fmt.Sprintf("Please wait %d seconds before requesting a new code.", seconds),
			RetryAfter: seconds,
		})
		return
	}

	otp, err := h.verifications.IssueOTP(r.Context(), u.ID, normalizeEmail(u.Email))
	if err != nil {
		api.Error(w, r, err)
		return
	}

	msg := mail.EmailVerificationOTPMessage(u.Email, u.Name, otp, auth.EmailVerificationOTPTTL)
	if err := h.mailer.Send(r.Context(), msg); err != nil {
		_ = h.verifications.DeleteOTP(r.Context(), u.ID)
		api.Error(w, r, fmt.Errorf("send email verification otp: %w", err))
		return
	}

	h.sendThrottle.Hit(throttleKey)

	api.JSON(w, http.StatusOK, sendVerificationCodeResponse{
		Message:    "Verification code has been sent to your email address.",
		RetryAfter: int(defaultEmailVerifySendDecay.Seconds()),
	})
}

// Verify handles POST /api/vendor/email/verify.
func (h *EmailVerificationHandler) Verify(w http.ResponseWriter, r *http.Request) {
	u, ok := h.currentUser(r.Context())
	if !ok {
		api.Unauthenticated(w)
		return
	}

	var in verifyEmailRequest
	if err := api.Decode(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	in.OTP = strings.TrimSpace(in.OTP)

	errs := api.ValidationErrors{}
	if in.OTP == "" {
		errs.Add("otp", msgVerificationOTPRequired)
	} else if !isFourDigitNumeric(in.OTP) {
		errs.Add("otp", msgVerificationOTPSize)
	}
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	if u.IsEmailVerified() {
		api.JSON(w, http.StatusOK, verifyEmailResponse{
			Message: "Your email address is already verified.",
			User:    u,
		})
		return
	}

	throttleKey := emailVerifyCheckThrottleKey(u.ID)
	if locked, retryAfter := h.verifyThrottle.TooManyAttempts(throttleKey); locked {
		seconds := max(int(math.Ceil(retryAfter.Seconds())), 1)
		api.Error(w, r, api.ValidationErrors{
			"otp": {fmt.Sprintf("Too many verification attempts. Please try again in %d seconds.", seconds)},
		})
		return
	}

	err := h.verifications.VerifyOTP(r.Context(), u.ID, normalizeEmail(u.Email), in.OTP)
	switch {
	case errors.Is(err, auth.ErrOTPInvalidOrExpired):
		h.verifyThrottle.Hit(throttleKey)
		api.Error(w, r, api.ValidationErrors{"otp": {msgVerificationOTPExpired}})
		return
	case errors.Is(err, auth.ErrOTPCodeMismatch):
		h.verifyThrottle.Hit(throttleKey)
		api.Error(w, r, api.ValidationErrors{"otp": {msgVerificationOTPMismatch}})
		return
	case err != nil:
		api.Error(w, r, err)
		return
	}

	h.verifyThrottle.Clear(throttleKey)
	h.sendThrottle.Clear(emailVerifySendThrottleKey(u.ID))

	updated, err := h.users.MarkEmailVerified(r.Context(), u.ID)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, verifyEmailResponse{
		Message: "Email verified successfully.",
		User:    updated,
	})
}

func emailVerifySendThrottleKey(userID int64) string {
	return fmt.Sprintf("email_verify_send_%d", userID)
}

func emailVerifyCheckThrottleKey(userID int64) string {
	return fmt.Sprintf("email_verify_check_%d", userID)
}

func isFourDigitNumeric(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
