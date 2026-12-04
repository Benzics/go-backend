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
	"github.com/munchdash/go-backend/internal/http/admin"
	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/http/vendors"
	"github.com/munchdash/go-backend/internal/user"
)

type Pinger interface {
	Ping(ctx context.Context) error
}

type AppConfigProvider interface {
	AppConfig(ctx context.Context) (map[string]string, error)
}

type Options struct {
	DB                 Pinger
	Users              *user.Repository
	Tokens             *auth.TokenService
	AppConfig          AppConfigProvider
	Admin              admin.Handlers
	Vendors            vendors.Handlers
	Storage            http.Handler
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

	if opts.Storage != nil {
		r.Handle("/storage/*", opts.Storage)
	}

	r.Route("/api", func(r chi.Router) {
		if opts.AppConfig != nil {
			r.Group(func(r chi.Router) {
				if opts.APIRateLimit > 0 {
					r.Use(httprate.LimitByIP(opts.APIRateLimit, time.Minute))
				}

				r.Route("/app-config", func(r chi.Router) {
					r.Get("/", appConfig(opts.AppConfig))
				})
			})
		}

		r.Route("/admin", func(r chi.Router) {
			if opts.Storage != nil {
				r.Handle("/storage/*", http.StripPrefix("/api/admin", opts.Storage))
			}

			r.Group(func(r chi.Router) {
				if opts.APIRateLimit > 0 {
					r.Use(httprate.LimitByIP(opts.APIRateLimit, time.Minute))
				}

				admin.RegisterRoutes(r, admin.RouteOptions{
					Users:      opts.Users,
					Tokens:     opts.Tokens,
					AuthCookie: opts.AuthCookie,
					Handlers:   opts.Admin,
				})
			})
		})

		r.Route("/vendor", func(r chi.Router) {
			r.Group(func(r chi.Router) {
				if opts.APIRateLimit > 0 {
					r.Use(httprate.LimitByIP(opts.APIRateLimit, time.Minute))
				}

				vendors.RegisterRoutes(r, vendors.RouteOptions{
					Users:      opts.Users,
					Tokens:     opts.Tokens,
					AuthCookie: opts.AuthCookie,
					Handlers:   opts.Vendors,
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

func appConfig(provider AppConfigProvider) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cfg, err := provider.AppConfig(r.Context())
		if err != nil {
			api.Error(w, r, err)
			return
		}
		if cfg == nil {
			cfg = map[string]string{}
		}

		api.JSON(w, http.StatusOK, cfg)
	}
}
