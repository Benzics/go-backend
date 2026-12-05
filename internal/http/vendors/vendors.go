package vendors

import (
	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/user"
)

// Handlers groups all vendor HTTP controllers.
type Handlers struct {
	Auth              *AuthHandler
	PasswordReset     *PasswordResetHandler
	EmailVerification *EmailVerificationHandler
	KitchenProfile    *KitchenProfileHandler
	KitchenKYB        *KitchenKYBHandler
	AppConfig         *AppConfigHandler
}

// RouteOptions configures the /api/vendor route group.
type RouteOptions struct {
	Users      *user.Repository
	Tokens     *auth.TokenService
	AuthCookie auth.CookieConfig
	Handlers   Handlers
}

// RegisterRoutes mounts all vendor endpoints onto the given sub-router.
func RegisterRoutes(r chi.Router, opts RouteOptions) {
	if opts.Handlers.Auth != nil {
		r.Post("/register", opts.Handlers.Auth.Register)
		r.Post("/login", opts.Handlers.Auth.Login)
	}
	if opts.Handlers.PasswordReset != nil {
		r.Post("/forgot-password", opts.Handlers.PasswordReset.ForgotPassword)
		r.Post("/verify-otp", opts.Handlers.PasswordReset.VerifyOTP)
		r.Post("/reset-password", opts.Handlers.PasswordReset.ResetPassword)
	}

	r.Group(func(r chi.Router) {
		r.Use(auth.Authenticate(opts.Tokens, opts.Users, opts.AuthCookie))

		// Any authenticated user may log out, so a deactivated vendor can still revoke their token.
		if opts.Handlers.Auth != nil {
			r.Post("/logout", opts.Handlers.Auth.Logout)
		}

		r.Group(func(r chi.Router) {
			r.Use(auth.RequireRole(user.RoleKitchen))

			if opts.Handlers.Auth != nil {
				r.Get("/user", opts.Handlers.Auth.CurrentUser)
			}

			if opts.Handlers.EmailVerification != nil {
				r.Post("/email/verification-code", opts.Handlers.EmailVerification.SendCode)
				r.Post("/email/verify", opts.Handlers.EmailVerification.Verify)
			}

			if opts.Handlers.KitchenProfile != nil {
				r.Get("/kitchen", opts.Handlers.KitchenProfile.Show)
				r.Post("/kitchen/profile", opts.Handlers.KitchenProfile.Update)
				r.Put("/kitchen/profile", opts.Handlers.KitchenProfile.Update)
				r.Post("/kitchen/payout", opts.Handlers.KitchenProfile.UpdatePayout)
				r.Put("/kitchen/payout", opts.Handlers.KitchenProfile.UpdatePayout)
			}

			if opts.Handlers.KitchenKYB != nil {
				r.Post("/kitchen/business-verification", opts.Handlers.KitchenKYB.Submit)
				r.Put("/kitchen/business-verification", opts.Handlers.KitchenKYB.Submit)
			}

			if opts.Handlers.AppConfig != nil {
				r.Route("/app-config", func(r chi.Router) {
					r.Get("/", opts.Handlers.AppConfig.Show)
				})
			}
		})
	})
}
