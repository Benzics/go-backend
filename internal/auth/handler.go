package auth

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	adminTokenName = "admin-token"

	msgFailed      = "These credentials do not match our records."
	msgDeactivated = "Your account has been deactivated. Please contact support."
	msgEmailTaken  = "The email has already been taken."
)

type HandlerOptions struct {
	Users      *user.Repository
	Tokens     *TokenService
	Throttle   *LoginThrottle
	Cookie     CookieConfig
	BcryptCost int
}

type Handler struct {
	users      *user.Repository
	tokens     *TokenService
	throttle   *LoginThrottle
	cookie     CookieConfig
	bcryptCost int
	// dummyHash is compared against when the email is unknown, so response timing doesn't reveal which emails exist.
	dummyHash []byte
}

func NewHandler(opts HandlerOptions) (*Handler, error) {
	dummyHash, err := bcrypt.GenerateFromPassword([]byte("munchdash-dummy-password"), opts.BcryptCost)
	if err != nil {
		return nil, fmt.Errorf("create dummy hash: %w", err)
	}

	return &Handler{
		users:      opts.Users,
		tokens:     opts.Tokens,
		throttle:   opts.Throttle,
		cookie:     opts.Cookie,
		bcryptCost: opts.BcryptCost,
		dummyHash:  dummyHash,
	}, nil
}

type loginRequest struct {
	Email    string `json:"email" validate:"required,email"`
	Password string `json:"password" validate:"required"`
}

// loginResponse deliberately omits the token: browsers receive it only as an httpOnly cookie.
type loginResponse struct {
	User *user.User `json:"user"`
}

// AdminLogin handles POST /api/admin/login.
func (h *Handler) AdminLogin(w http.ResponseWriter, r *http.Request) {
	var in loginRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}
	in.Email = normalizeEmail(in.Email)

	throttleKey := in.Email + "|" + clientIP(r)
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
		hash = []byte(u.Password)
	}
	passwordMatches := bcrypt.CompareHashAndPassword(hash, []byte(in.Password)) == nil

	// Non-admins get the generic failure so the endpoint does not reveal which emails exist.
	if u == nil || !passwordMatches || !u.IsAdmin() {
		h.throttle.Hit(throttleKey)
		api.Error(w, r, emailError(msgFailed))
		return
	}

	if !u.CanAccessSystem() {
		h.throttle.Hit(throttleKey)
		api.Error(w, r, emailError(msgDeactivated))
		return
	}

	h.throttle.Clear(throttleKey)

	token, err := h.tokens.Create(r.Context(), u.ID, adminTokenName)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	h.cookie.Set(w, token)
	api.JSON(w, http.StatusOK, loginResponse{User: u})
}

// AdminLogout handles POST /api/admin/logout by revoking the current token and clearing the auth cookie.
func (h *Handler) AdminLogout(w http.ResponseWriter, r *http.Request) {
	token, ok := TokenFromContext(r.Context())
	if !ok {
		api.Unauthenticated(w)
		return
	}

	if err := h.tokens.Delete(r.Context(), token.ID); err != nil {
		api.Error(w, r, err)
		return
	}

	h.cookie.Clear(w)
	api.NoContent(w)
}

// CurrentUser handles GET /api/admin/user, returning the authenticated user as a bare object like Laravel did.
func (h *Handler) CurrentUser(w http.ResponseWriter, r *http.Request) {
	u, ok := UserFromContext(r.Context())
	if !ok {
		api.Unauthenticated(w)
		return
	}

	api.JSON(w, http.StatusOK, u)
}

type registerRequest struct {
	Name                 string  `json:"name" validate:"required,max=255"`
	Email                string  `json:"email" validate:"required,email,max=255"`
	Phone                *string `json:"phone" validate:"omitempty,max=20"`
	Password             string  `json:"password" validate:"required,min=6,max=255"`
	PasswordConfirmation string  `json:"password_confirmation" validate:"eqfield=Password"`
}

type registerResponse struct {
	User *user.User `json:"user"`
}

// AdminRegister handles POST /api/admin/register. Only authenticated admins can create admins.
func (h *Handler) AdminRegister(w http.ResponseWriter, r *http.Request) {
	var in registerRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), h.bcryptCost)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	u, err := h.users.Create(r.Context(), user.CreateParams{
		Name:         strings.TrimSpace(in.Name),
		Email:        normalizeEmail(in.Email),
		Phone:        in.Phone,
		PasswordHash: string(hash),
		Role:         user.RoleAdmin,
		Status:       user.StatusActive,
	})
	if errors.Is(err, user.ErrEmailTaken) {
		api.Error(w, r, emailError(msgEmailTaken))
		return
	}
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusCreated, registerResponse{User: u})
}

func emailError(message string) api.ValidationErrors {
	return api.ValidationErrors{"email": {message}}
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}

	return host
}
