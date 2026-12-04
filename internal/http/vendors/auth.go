package vendors

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	defaultDeviceName = "vendor-token"

	msgFailed      = "These credentials do not match our records."
	msgNotVendor   = "You do not have access to the vendor system."
	msgDeactivated = "Your account has been deactivated. Please contact support."
	msgEmailTaken  = "The email has already been taken."
)

type UserFinder interface {
	FindByEmail(ctx context.Context, email string) (*user.User, error)
}

type VendorRegistrar interface {
	RegisterVendor(ctx context.Context, params kitchen.RegisterVendorParams, audit kitchen.AuditMetadata) (*user.User, *kitchen.Kitchen, error)
}

type TokenManager interface {
	Create(ctx context.Context, userID int64, name string) (string, error)
	Delete(ctx context.Context, tokenID int64) error
}

type LoginThrottler interface {
	TooManyAttempts(key string) (bool, time.Duration)
	Hit(key string)
	Clear(key string)
}

type AuthHandlerOptions struct {
	Users        UserFinder
	Kitchens     VendorRegistrar
	Tokens       TokenManager
	Throttle     LoginThrottler
	CurrentUser  func(context.Context) (*user.User, bool)
	CurrentToken func(context.Context) (*auth.AccessToken, bool)
	BcryptCost   int
}

type AuthHandler struct {
	users        UserFinder
	kitchens     VendorRegistrar
	tokens       TokenManager
	throttle     LoginThrottler
	currentUser  func(context.Context) (*user.User, bool)
	currentToken func(context.Context) (*auth.AccessToken, bool)
	bcryptCost   int
	// dummyHash is compared against when the email is unknown, so response timing doesn't reveal which emails exist.
	dummyHash []byte
}

func NewAuthHandler(opts AuthHandlerOptions) (*AuthHandler, error) {
	if opts.Users == nil {
		return nil, errors.New("vendor auth handler: Users finder is required")
	}
	if opts.Kitchens == nil {
		return nil, errors.New("vendor auth handler: Kitchens registrar is required")
	}
	if opts.Tokens == nil {
		return nil, errors.New("vendor auth handler: Tokens manager is required")
	}
	if opts.Throttle == nil {
		return nil, errors.New("vendor auth handler: Throttle is required")
	}

	cost := opts.BcryptCost
	if cost <= 0 {
		cost = bcrypt.DefaultCost
	}

	dummyHash, err := bcrypt.GenerateFromPassword([]byte("munchdash-dummy-password"), cost)
	if err != nil {
		return nil, fmt.Errorf("create dummy hash: %w", err)
	}

	currentUser := opts.CurrentUser
	if currentUser == nil {
		currentUser = auth.UserFromContext
	}
	currentToken := opts.CurrentToken
	if currentToken == nil {
		currentToken = auth.TokenFromContext
	}

	return &AuthHandler{
		users:        opts.Users,
		kitchens:     opts.Kitchens,
		tokens:       opts.Tokens,
		throttle:     opts.Throttle,
		currentUser:  currentUser,
		currentToken: currentToken,
		bcryptCost:   cost,
		dummyHash:    dummyHash,
	}, nil
}

type registerRequest struct {
	Name                 string `json:"name" validate:"required,max=255"`
	KitchenName          string `json:"kitchen_name" validate:"required,max=255"`
	Email                string `json:"email" validate:"required,email,max=255"`
	Password             string `json:"password" validate:"required,min=8,max=72"`
	PasswordConfirmation string `json:"password_confirmation" validate:"eqfield=Password"`
	DeviceName           string `json:"device_name" validate:"omitempty,max=255"`
}

type loginRequest struct {
	Email      string `json:"email" validate:"required,email"`
	Password   string `json:"password" validate:"required"`
	Remember   bool   `json:"remember"`
	DeviceName string `json:"device_name" validate:"omitempty,max=255"`
}

type authResponse struct {
	Token string     `json:"token"`
	User  *user.User `json:"user"`
}

// Register handles POST /api/vendor/register.
func (h *AuthHandler) Register(w http.ResponseWriter, r *http.Request) {
	var in registerRequest
	if err := api.Decode(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	in.Name = strings.TrimSpace(in.Name)
	in.KitchenName = strings.TrimSpace(in.KitchenName)
	in.Email = normalizeEmail(in.Email)
	in.DeviceName = strings.TrimSpace(in.DeviceName)

	if err := api.Validate(&in); err != nil {
		api.Error(w, r, err)
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), h.bcryptCost)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	u, _, err := h.kitchens.RegisterVendor(r.Context(), kitchen.RegisterVendorParams{
		Name:         in.Name,
		KitchenName:  in.KitchenName,
		Email:        in.Email,
		PasswordHash: string(hash),
	}, auditMetadata(r))
	if errors.Is(err, user.ErrEmailTaken) {
		api.Error(w, r, emailError(msgEmailTaken))
		return
	}
	if err != nil {
		api.Error(w, r, err)
		return
	}

	token, err := h.tokens.Create(r.Context(), u.ID, normalizeDeviceName(in.DeviceName))
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, authResponse{Token: token, User: u})
}

// Login handles POST /api/vendor/login.
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	var in loginRequest
	if err := api.Decode(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}
	in.Email = normalizeEmail(in.Email)
	in.DeviceName = strings.TrimSpace(in.DeviceName)

	if err := api.Validate(&in); err != nil {
		api.Error(w, r, err)
		return
	}

	throttleKey := "vendor|" + in.Email + "|" + clientIP(r)
	if locked, retryAfter := h.throttle.TooManyAttempts(throttleKey); locked {
		seconds := int(math.Ceil(retryAfter.Seconds()))
		api.Error(w, r, emailError(fmt.Sprintf("Too many login attempts. Please try again in %d seconds.", seconds)))
		return
	}

	u, err := h.users.FindByEmail(r.Context(), in.Email)
	if err != nil && !errors.Is(err, user.ErrNotFound) {
		api.Error(w, r, err)
		return
	}

	hash := h.dummyHash
	if u != nil {
		hash = normalizeBcryptHash(u.Password)
	}
	passwordMatches := bcrypt.CompareHashAndPassword(hash, []byte(in.Password)) == nil

	if u == nil || !passwordMatches {
		h.throttle.Hit(throttleKey)
		api.Error(w, r, emailError(msgFailed))
		return
	}

	if !u.IsKitchen() {
		h.throttle.Hit(throttleKey)
		api.Error(w, r, emailError(msgNotVendor))
		return
	}

	if !u.CanAccessSystem() {
		h.throttle.Hit(throttleKey)
		api.Error(w, r, emailError(msgDeactivated))
		return
	}

	h.throttle.Clear(throttleKey)

	token, err := h.tokens.Create(r.Context(), u.ID, normalizeDeviceName(in.DeviceName))
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, authResponse{Token: token, User: u})
}

// Logout handles POST /api/vendor/logout by revoking the current bearer access token.
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	token, ok := h.currentToken(r.Context())
	if !ok {
		api.Unauthenticated(w)
		return
	}

	if err := h.tokens.Delete(r.Context(), token.ID); err != nil {
		api.Error(w, r, err)
		return
	}

	api.NoContent(w)
}

// CurrentUser handles GET /api/vendor/user, returning the authenticated vendor user as a bare object.
func (h *AuthHandler) CurrentUser(w http.ResponseWriter, r *http.Request) {
	u, ok := h.currentUser(r.Context())
	if !ok {
		api.Unauthenticated(w)
		return
	}

	api.JSON(w, http.StatusOK, u)
}

func emailError(message string) api.ValidationErrors {
	return api.ValidationErrors{"email": {message}}
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func normalizeDeviceName(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return defaultDeviceName
	}
	return trimmed
}

// normalizeBcryptHash converts Laravel's $2y$ bcrypt prefix to $2a$ for cross-implementation verification.
func normalizeBcryptHash(hash string) []byte {
	if strings.HasPrefix(hash, "$2y$") {
		return []byte("$2a$" + hash[4:])
	}
	return []byte(hash)
}

func auditMetadata(r *http.Request) kitchen.AuditMetadata {
	return kitchen.AuditMetadata{
		URL:       r.URL.RequestURI(),
		IPAddress: clientIP(r),
		UserAgent: r.UserAgent(),
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}
