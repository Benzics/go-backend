package router

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/go-chi/httprate"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/customer"
	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/user"
)

type Pinger interface {
	Ping(ctx context.Context) error
}

type Options struct {
	DB                 Pinger
	Users              *user.Repository
	Tokens             *auth.TokenService
	AuthHandler        *auth.Handler
	UserHandler        *user.Handler
	CustomerHandler    *customer.Handler
	AuthCookie         auth.CookieConfig
	CORSAllowedOrigins []string
	APIRateLimit       int
	RequestTimeout     time.Duration
}

func New(opts Options) (http.Handler, error) {
	csrf, err := crossOriginProtection(opts.CORSAllowedOrigins)
	if err != nil {
		return nil, err
	}

	r := chi.NewRouter()

	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(opts.RequestTimeout))
	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   opts.CORSAllowedOrigins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   []string{"Accept", "Authorization", "Content-Type", "X-Requested-With"},
		AllowCredentials: true,
		MaxAge:           300,
	}))
	r.Use(csrf.Handler)

	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		api.Message(w, http.StatusNotFound, "Not Found")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, _ *http.Request) {
		api.Message(w, http.StatusMethodNotAllowed, "Method Not Allowed")
	})

	r.Get("/health", health(opts.DB))

	r.Route("/api", func(r chi.Router) {
		if opts.APIRateLimit > 0 {
			r.Use(httprate.LimitByIP(opts.APIRateLimit, time.Minute))
		}

		r.Route("/admin", func(r chi.Router) {
			r.Post("/login", opts.AuthHandler.AdminLogin)

			r.Group(func(r chi.Router) {
				r.Use(auth.Authenticate(opts.Tokens, opts.Users, opts.AuthCookie))

				// Any authenticated user may log out, so a deactivated or demoted admin can still clear their session.
				r.Post("/logout", opts.AuthHandler.AdminLogout)

				r.Group(func(r chi.Router) {
					r.Use(auth.RequireRole(user.RoleAdmin))

					r.Get("/user", opts.AuthHandler.CurrentUser)
					r.Post("/register", opts.AuthHandler.AdminRegister)

					if opts.UserHandler != nil {
						r.Route("/users", func(r chi.Router) {
							r.Get("/", opts.UserHandler.AdminList)
							r.Post("/add", opts.UserHandler.AdminStore)
							r.Get("/search", opts.UserHandler.AdminSearch)
							r.Put("/{id}", opts.UserHandler.AdminUpdate)
							r.Delete("/{id}", opts.UserHandler.AdminDestroy)
						})
					}

					if opts.CustomerHandler != nil {
						r.Route("/customers", func(r chi.Router) {
							r.Get("/", opts.CustomerHandler.AdminList)
							r.Route("/{id}", func(r chi.Router) {
								r.Get("/", opts.CustomerHandler.AdminView)
								r.Get("/orders", opts.CustomerHandler.AdminOrders)
								r.Get("/addresses", opts.CustomerHandler.AdminAddresses)
								r.Post("/addresses", opts.CustomerHandler.AdminStoreAddress)
								r.Put("/addresses/{addressId}", opts.CustomerHandler.AdminUpdateAddress)
								r.Delete("/addresses/{addressId}", opts.CustomerHandler.AdminDestroyAddress)
								r.Post("/activate", opts.CustomerHandler.AdminActivate)
								r.Post("/deactivate", opts.CustomerHandler.AdminDeactivate)
							})
						})
					}
				})
			})
		})
	})

	return r, nil
}

// crossOriginProtection rejects state-changing browser requests from origins other than the
// trusted frontends. This is the CSRF defence for cookie-based auth.
func crossOriginProtection(trustedOrigins []string) (*http.CrossOriginProtection, error) {
	csrf := http.NewCrossOriginProtection()
	for _, origin := range trustedOrigins {
		if err := csrf.AddTrustedOrigin(origin); err != nil {
			return nil, fmt.Errorf("trusted origin %q: %w", origin, err)
		}
	}

	csrf.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		api.Message(w, http.StatusForbidden, "Cross-origin request rejected.")
	}))

	return csrf, nil
}

func health(db Pinger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		if err := db.Ping(ctx); err != nil {
			api.JSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "database": "down"})
			return
		}

		api.JSON(w, http.StatusOK, map[string]string{"status": "ok", "database": "up"})
	}
}
