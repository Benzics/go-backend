package admin

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	defaultPerPage = 20
	maxPerPage     = 100

	msgEmailTaken = "The email has already been taken."
)

// Handlers groups all admin HTTP controllers.
type Handlers struct {
	Auth         *AuthHandler
	Users        *UserHandler
	Customers    *CustomerHandler
	Riders       *RiderHandler
	Kitchens     *KitchenHandler
	KYB          *KYBHandler
	Orders       *OrderHandler
	Transactions *TransactionHandler
	Settings     *SettingHandler
}

// RouteOptions configures the /api/admin route group.
type RouteOptions struct {
	Users      *user.Repository
	Tokens     *auth.TokenService
	AuthCookie auth.CookieConfig
	Handlers   Handlers
}

// RegisterRoutes mounts all admin endpoints onto the given sub-router.
func RegisterRoutes(r chi.Router, opts RouteOptions) {
	if opts.Handlers.Auth != nil {
		r.Post("/login", opts.Handlers.Auth.Login)
	}

	r.Group(func(r chi.Router) {
		r.Use(auth.Authenticate(opts.Tokens, opts.Users, opts.AuthCookie))

		// Any authenticated user may log out, so a deactivated or demoted admin can still clear their session.
		if opts.Handlers.Auth != nil {
			r.Post("/logout", opts.Handlers.Auth.Logout)
		}

		r.Group(func(r chi.Router) {
			r.Use(auth.RequireRole(user.RoleAdmin))

			if opts.Handlers.Auth != nil {
				r.Get("/user", opts.Handlers.Auth.CurrentUser)
				r.Post("/register", opts.Handlers.Auth.Register)
			}

			if opts.Handlers.Users != nil {
				r.Route("/users", func(r chi.Router) {
					r.Get("/", opts.Handlers.Users.List)
					r.Post("/add", opts.Handlers.Users.Store)
					r.Get("/search", opts.Handlers.Users.Search)
					r.Put("/{id}", opts.Handlers.Users.Update)
					r.Delete("/{id}", opts.Handlers.Users.Destroy)
				})
			}

			if opts.Handlers.Customers != nil {
				r.Route("/customers", func(r chi.Router) {
					r.Get("/", opts.Handlers.Customers.List)
					r.Route("/{id}", func(r chi.Router) {
						r.Get("/", opts.Handlers.Customers.View)
						r.Get("/orders", opts.Handlers.Customers.Orders)
						r.Get("/addresses", opts.Handlers.Customers.Addresses)
						r.Post("/addresses", opts.Handlers.Customers.StoreAddress)
						r.Put("/addresses/{addressId}", opts.Handlers.Customers.UpdateAddress)
						r.Delete("/addresses/{addressId}", opts.Handlers.Customers.DestroyAddress)
						r.Post("/activate", opts.Handlers.Customers.Activate)
						r.Post("/deactivate", opts.Handlers.Customers.Deactivate)
					})
				})
			}

			if opts.Handlers.Riders != nil {
				r.Route("/riders", func(r chi.Router) {
					r.Get("/", opts.Handlers.Riders.List)
					r.Route("/{id}", func(r chi.Router) {
						r.Get("/", opts.Handlers.Riders.View)
						r.Get("/orders", opts.Handlers.Riders.Orders)
						r.Post("/activate", opts.Handlers.Riders.Activate)
						r.Post("/deactivate", opts.Handlers.Riders.Deactivate)
						r.Put("/delivery-status", opts.Handlers.Riders.UpdateDeliveryStatus)
					})
				})
			}

			if opts.Handlers.Kitchens != nil {
				r.Route("/kitchens", func(r chi.Router) {
					r.Get("/", opts.Handlers.Kitchens.List)
					r.Post("/add", opts.Handlers.Kitchens.Store)
					r.Route("/{slug}", func(r chi.Router) {
						r.Get("/", opts.Handlers.Kitchens.Show)
						r.Put("/", opts.Handlers.Kitchens.Update)
						r.Delete("/", opts.Handlers.Kitchens.Destroy)

						r.Route("/menus", func(r chi.Router) {
							r.Get("/", opts.Handlers.Kitchens.ListMenus)
							r.Post("/", opts.Handlers.Kitchens.StoreMenu)
							r.Route("/{menuSlug}", func(r chi.Router) {
								r.Get("/", opts.Handlers.Kitchens.ShowMenu)
								r.Put("/", opts.Handlers.Kitchens.UpdateMenu)
								r.Delete("/", opts.Handlers.Kitchens.DestroyMenu)
								r.Get("/products", opts.Handlers.Kitchens.ListMenuProducts)
							})
						})

						r.Route("/products/{productSlug}", func(r chi.Router) {
							r.Put("/", opts.Handlers.Kitchens.UpdateProduct)
							r.Delete("/", opts.Handlers.Kitchens.DestroyProduct)
						})
					})
				})

				r.Post("/products", opts.Handlers.Kitchens.StoreProduct)
			}

			if opts.Handlers.Orders != nil {
				r.Route("/orders", func(r chi.Router) {
					r.Get("/", opts.Handlers.Orders.List)
					r.Get("/statistics", opts.Handlers.Orders.Statistics)
					r.Get("/status/{status}", opts.Handlers.Orders.ByStatus)
					r.Route("/{id}", func(r chi.Router) {
						r.Get("/", opts.Handlers.Orders.Show)
						r.Put("/status", opts.Handlers.Orders.UpdateStatus)
						r.Put("/rider", opts.Handlers.Orders.AssignRider)
					})
				})
			}

			if opts.Handlers.Transactions != nil {
				r.Route("/transactions", func(r chi.Router) {
					r.Get("/", opts.Handlers.Transactions.List)
					r.Get("/{uuid}", opts.Handlers.Transactions.Show)
				})
			}

			if opts.Handlers.Settings != nil {
				r.Route("/settings", func(r chi.Router) {
					r.Get("/", opts.Handlers.Settings.Index)
					r.Put("/", opts.Handlers.Settings.Update)
				})
			}

			if opts.Handlers.KYB != nil {
				r.Route("/kyb", func(r chi.Router) {
					r.Get("/", opts.Handlers.KYB.List)
					r.Route("/{id}", func(r chi.Router) {
						r.Get("/", opts.Handlers.KYB.Show)
						r.Post("/approve", opts.Handlers.KYB.Approve)
						r.Post("/disapprove", opts.Handlers.KYB.Disapprove)
					})
				})
			}
		})
	})
}

func parseURLID(r *http.Request, param string) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, param), 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}

	return id, true
}

func parseSort(raw string) (field, direction string) {
	field, direction, ok := strings.Cut(raw, ":")
	if !ok {
		return "", ""
	}

	return strings.TrimSpace(field), strings.TrimSpace(direction)
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}
