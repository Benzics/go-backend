package auth

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/user"
)

type contextKey int

const (
	userKey contextKey = iota
	tokenKey
)

func UserFromContext(ctx context.Context) (*user.User, bool) {
	u, ok := ctx.Value(userKey).(*user.User)
	return u, ok
}

func TokenFromContext(ctx context.Context) (*AccessToken, bool) {
	t, ok := ctx.Value(tokenKey).(*AccessToken)
	return t, ok
}

// Authenticate resolves the access token and stores the token and its user on the request context.
// Browsers send the token in the httpOnly auth cookie; non-browser clients (e.g. mobile apps) may
// send it as a bearer token, which takes precedence.
func Authenticate(tokens *TokenService, users *user.Repository, cookie CookieConfig) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			plainText, fromCookie, ok := credential(r, cookie.Name)
			if !ok {
				api.Unauthenticated(w)
				return
			}

			unauthenticated := func() {
				if fromCookie {
					cookie.Clear(w)
				}
				api.Unauthenticated(w)
			}

			token, err := tokens.Resolve(r.Context(), plainText)
			if errors.Is(err, ErrInvalidToken) {
				unauthenticated()
				return
			}
			if err != nil {
				api.Error(w, r, err)
				return
			}

			u, err := users.FindByID(r.Context(), token.UserID)
			if errors.Is(err, user.ErrNotFound) {
				unauthenticated()
				return
			}
			if err != nil {
				api.Error(w, r, err)
				return
			}

			ctx := context.WithValue(r.Context(), userKey, u)
			ctx = context.WithValue(ctx, tokenKey, token)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireRole allows active users whose role is in roles. Must run after Authenticate.
func RequireRole(roles ...user.Role) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			u, ok := UserFromContext(r.Context())
			if !ok {
				api.Unauthenticated(w)
				return
			}

			if !u.CanAccessSystem() || !slices.Contains(roles, u.Role) {
				api.Forbidden(w)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func credential(r *http.Request, cookieName string) (token string, fromCookie bool, ok bool) {
	if token, ok := bearerToken(r); ok {
		return token, false, true
	}

	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return "", false, false
	}

	return c.Value, true, true
}

func bearerToken(r *http.Request) (string, bool) {
	scheme, token, found := strings.Cut(r.Header.Get("Authorization"), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}

	token = strings.TrimSpace(token)
	return token, token != ""
}
