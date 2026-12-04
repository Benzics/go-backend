package vendors

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/mail"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	defaultOTPRequestMaxAttempts = 3
	defaultOTPRequestDecay       = time.Minute
	defaultOTPVerifyMaxAttempts  = 5
	defaultOTPVerifyDecay        = time.Minute

	msgIdentifierRequired      = "Either email or phone number is required."
	msgInvalidEmail            = "Please provide a valid email address."
	msgResetNotAuthorized      = "This account is not authorized to use vendor password reset."
	msgOTPRequired             = "The OTP code is required."
	msgOTPSize                 = "The OTP code must be 4 digits."
	msgOTPInvalidOrExpired     = "Invalid or expired OTP. Please request a new one."
	msgOTPCodeMismatch         = "Invalid OTP code."
	msgResetTokenRequired      = "The reset token is required."
	msgResetTokenInvalid       = "Invalid or expired reset token. Please verify your OTP again."
	msgResetUserNotFound       = "User not found."
	msgResetTokenMismatch      = "Token validation failed."
	msgNewPasswordRequired     = "A new password is required."
	msgPasswordConfirmMismatch = "The password confirmation does not match."
)

type PasswordResetUserStore interface {
	FindByID(ctx context.Context, id int64) (*user.User, error)
	FindByEmail(ctx context.Context, email string) (*user.User, error)
	FindByPhone(ctx context.Context, phone string) (*user.User, error)
	UpdatePassword(ctx context.Context, id int64, passwordHash, rememberToken string) error
}

type PasswordResetStore interface {
	IssueOTP(ctx context.Context, userID int64, identifierType, identifier string) (string, error)
	DeleteOTP(ctx context.Context, identifierType, identifier string) error
	VerifyOTP(ctx context.Context, identifierType, identifier, otp string) (string, error)
	FindResetSession(ctx context.Context, resetToken string) (*auth.PasswordResetSession, error)
	DeleteResetSession(ctx context.Context, resetToken string) error
}

type MailSender interface {
	Send(ctx context.Context, msg mail.Message) error
}

type PasswordResetHandlerOptions struct {
	Users          PasswordResetUserStore
	Resets         PasswordResetStore
	Mailer         MailSender
	OTPThrottle    LoginThrottler
	VerifyThrottle LoginThrottler
	BcryptCost     int
}

type PasswordResetHandler struct {
	users          PasswordResetUserStore
	resets         PasswordResetStore
	mailer         MailSender
	otpThrottle    LoginThrottler
	verifyThrottle LoginThrottler
	bcryptCost     int
}

func NewPasswordResetHandler(opts PasswordResetHandlerOptions) (*PasswordResetHandler, error) {
	if opts.Users == nil {
		return nil, errors.New("vendor password reset handler: Users store is required")
	}
	if opts.Resets == nil {
		return nil, errors.New("vendor password reset handler: Resets store is required")
	}
	if opts.Mailer == nil {
		return nil, errors.New("vendor password reset handler: Mailer is required")
	}

	otpThrottle := opts.OTPThrottle
	if otpThrottle == nil {
		otpThrottle = auth.NewLoginThrottle(defaultOTPRequestMaxAttempts, defaultOTPRequestDecay)
	}
	verifyThrottle := opts.VerifyThrottle
	if verifyThrottle == nil {
		verifyThrottle = auth.NewLoginThrottle(defaultOTPVerifyMaxAttempts, defaultOTPVerifyDecay)
	}

	cost := opts.BcryptCost
	if cost <= 0 {
		cost = bcrypt.DefaultCost
	}

	return &PasswordResetHandler{
		users:          opts.Users,
		resets:         opts.Resets,
		mailer:         opts.Mailer,
		otpThrottle:    otpThrottle,
		verifyThrottle: verifyThrottle,
		bcryptCost:     cost,
	}, nil
}

type forgotPasswordRequest struct {
	Email string `json:"email"`
	Phone string `json:"phone"`
}

type verifyOTPRequest struct {
	OTP   string `json:"otp"`
	Email string `json:"email"`
	Phone string `json:"phone"`
}

type verifyOTPResponse struct {
	Message    string `json:"message"`
	ResetToken string `json:"reset_token"`
}

type resetPasswordRequest struct {
	ResetToken           string `json:"reset_token"`
	Password             string `json:"password"`
	PasswordConfirmation string `json:"password_confirmation"`
}

type emailFormatCheck struct {
	Email string `json:"email" validate:"email,max=255"`
}

// ForgotPassword handles POST /api/vendor/forgot-password.
func (h *PasswordResetHandler) ForgotPassword(w http.ResponseWriter, r *http.Request) {
	var in forgotPasswordRequest
	if err := api.Decode(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	in.Email = normalizeEmail(in.Email)
	in.Phone = strings.TrimSpace(in.Phone)

	errs := api.ValidationErrors{}
	validateIdentifierFields(errs, in.Email, in.Phone)
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	identifierType, identifier := resolveIdentifier(in.Email, in.Phone)

	throttleKey := "otp_request_" + identifier + "|" + clientIP(r)
	if locked, retryAfter := h.otpThrottle.TooManyAttempts(throttleKey); locked {
		seconds := max(int(math.Ceil(retryAfter.Seconds())), 1)
		api.Error(w, r, emailError(fmt.Sprintf("Too many attempts. Please try again in %d seconds.", seconds)))
		return
	}

	u, err := h.findUserByIdentifier(r.Context(), identifierType, identifier)
	if errors.Is(err, user.ErrNotFound) {
		api.Error(w, r, api.ValidationErrors{
			identifierType: {"We could not find a user with that " + identifierType + "."},
		})
		return
	}
	if err != nil {
		api.Error(w, r, err)
		return
	}

	if !u.CanUseVendorPasswordReset() {
		api.Error(w, r, api.ValidationErrors{
			identifierType: {msgResetNotAuthorized},
		})
		return
	}

	otp, err := h.resets.IssueOTP(r.Context(), u.ID, identifierType, identifier)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	msg := mail.PasswordResetOTPMessage(u.Email, u.Name, otp, auth.PasswordResetOTPTTL)
	if err := h.mailer.Send(r.Context(), msg); err != nil {
		_ = h.resets.DeleteOTP(r.Context(), identifierType, identifier)
		api.Error(w, r, fmt.Errorf("send password reset otp email: %w", err))
		return
	}

	h.otpThrottle.Hit(throttleKey)

	target := "email address"
	if identifierType == auth.IdentifierPhone {
		target = "phone number"
	}
	api.Message(w, http.StatusOK, "OTP has been sent to your "+target+".")
}

// VerifyOTP handles POST /api/vendor/verify-otp.
func (h *PasswordResetHandler) VerifyOTP(w http.ResponseWriter, r *http.Request) {
	var in verifyOTPRequest
	if err := api.Decode(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	in.OTP = strings.TrimSpace(in.OTP)
	in.Email = normalizeEmail(in.Email)
	in.Phone = strings.TrimSpace(in.Phone)

	errs := api.ValidationErrors{}
	if in.OTP == "" {
		errs.Add("otp", msgOTPRequired)
	} else if utf8.RuneCountInString(in.OTP) != 4 {
		errs.Add("otp", msgOTPSize)
	}
	validateIdentifierFields(errs, in.Email, in.Phone)
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	identifierType, identifier := resolveIdentifier(in.Email, in.Phone)

	throttleKey := "otp_verify_" + identifier + "|" + clientIP(r)
	if locked, retryAfter := h.verifyThrottle.TooManyAttempts(throttleKey); locked {
		seconds := max(int(math.Ceil(retryAfter.Seconds())), 1)
		api.Error(w, r, api.ValidationErrors{
			"otp": {fmt.Sprintf("Too many verification attempts. Please try again in %d seconds.", seconds)},
		})
		return
	}

	resetToken, err := h.resets.VerifyOTP(r.Context(), identifierType, identifier, in.OTP)
	switch {
	case errors.Is(err, auth.ErrOTPInvalidOrExpired):
		h.verifyThrottle.Hit(throttleKey)
		api.Error(w, r, api.ValidationErrors{"otp": {msgOTPInvalidOrExpired}})
		return
	case errors.Is(err, auth.ErrOTPCodeMismatch):
		h.verifyThrottle.Hit(throttleKey)
		api.Error(w, r, api.ValidationErrors{"otp": {msgOTPCodeMismatch}})
		return
	case err != nil:
		api.Error(w, r, err)
		return
	}

	h.verifyThrottle.Clear(throttleKey)

	api.JSON(w, http.StatusOK, verifyOTPResponse{
		Message:    "OTP verified successfully.",
		ResetToken: resetToken,
	})
}

// ResetPassword handles POST /api/vendor/reset-password.
func (h *PasswordResetHandler) ResetPassword(w http.ResponseWriter, r *http.Request) {
	var in resetPasswordRequest
	if err := api.Decode(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	in.ResetToken = strings.TrimSpace(in.ResetToken)

	errs := api.ValidationErrors{}
	if in.ResetToken == "" {
		errs.Add("reset_token", msgResetTokenRequired)
	}
	if in.Password == "" {
		errs.Add("password", msgNewPasswordRequired)
	} else {
		if utf8.RuneCountInString(in.Password) < 8 {
			errs.Add("password", "The password field must be at least 8 characters.")
		}
		if len(in.Password) > 72 {
			errs.Add("password", "The password field must not be greater than 72 characters.")
		}
		if in.Password != in.PasswordConfirmation {
			errs.Add("password", msgPasswordConfirmMismatch)
		}
	}
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	session, err := h.resets.FindResetSession(r.Context(), in.ResetToken)
	if errors.Is(err, auth.ErrResetTokenInvalid) {
		api.Error(w, r, api.ValidationErrors{"reset_token": {msgResetTokenInvalid}})
		return
	}
	if err != nil {
		api.Error(w, r, err)
		return
	}

	u, err := h.users.FindByID(r.Context(), session.UserID)
	if errors.Is(err, user.ErrNotFound) {
		api.Error(w, r, api.ValidationErrors{"reset_token": {msgResetUserNotFound}})
		return
	}
	if err != nil {
		api.Error(w, r, err)
		return
	}

	if !matchesIdentifier(u, session.IdentifierType, session.Identifier) {
		api.Error(w, r, api.ValidationErrors{"reset_token": {msgResetTokenMismatch}})
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), h.bcryptCost)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	if err := h.resets.DeleteResetSession(r.Context(), in.ResetToken); err != nil {
		if errors.Is(err, auth.ErrResetTokenInvalid) {
			api.Error(w, r, api.ValidationErrors{"reset_token": {msgResetTokenInvalid}})
			return
		}
		api.Error(w, r, err)
		return
	}

	if err := h.users.UpdatePassword(r.Context(), u.ID, string(hash), auth.GenerateRememberToken()); err != nil {
		if errors.Is(err, user.ErrNotFound) {
			api.Error(w, r, api.ValidationErrors{"reset_token": {msgResetUserNotFound}})
			return
		}
		api.Error(w, r, err)
		return
	}

	api.Message(w, http.StatusOK, "Password has been reset successfully.")
}

func (h *PasswordResetHandler) findUserByIdentifier(ctx context.Context, identifierType, identifier string) (*user.User, error) {
	if identifierType == auth.IdentifierPhone {
		return h.users.FindByPhone(ctx, identifier)
	}
	return h.users.FindByEmail(ctx, identifier)
}

func validateIdentifierFields(errs api.ValidationErrors, email, phone string) {
	if email == "" && phone == "" {
		errs.Add("email", msgIdentifierRequired)
		errs.Add("phone", msgIdentifierRequired)
		return
	}

	if email != "" {
		if err := api.Validate(&emailFormatCheck{Email: email}); err != nil {
			if utf8.RuneCountInString(email) > 255 {
				errs.Add("email", "The email field must not be greater than 255 characters.")
			} else {
				errs.Add("email", msgInvalidEmail)
			}
		}
	}

	if phone != "" && utf8.RuneCountInString(phone) > 20 {
		errs.Add("phone", "The phone field must not be greater than 20 characters.")
	}
}

func resolveIdentifier(email, phone string) (string, string) {
	if email != "" {
		return auth.IdentifierEmail, email
	}
	return auth.IdentifierPhone, phone
}

func matchesIdentifier(u *user.User, identifierType, identifier string) bool {
	switch identifierType {
	case auth.IdentifierEmail:
		return normalizeEmail(u.Email) == identifier
	case auth.IdentifierPhone:
		return u.Phone != nil && strings.TrimSpace(*u.Phone) == identifier
	default:
		return false
	}
}
