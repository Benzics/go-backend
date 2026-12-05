package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/munchdash/go-backend/internal/auth"
	"github.com/munchdash/go-backend/internal/config"
	"github.com/munchdash/go-backend/internal/customer"
	"github.com/munchdash/go-backend/internal/database"
	"github.com/munchdash/go-backend/internal/http/admin"
	"github.com/munchdash/go-backend/internal/http/router"
	"github.com/munchdash/go-backend/internal/http/vendors"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/mail"
	"github.com/munchdash/go-backend/internal/order"
	"github.com/munchdash/go-backend/internal/rider"
	"github.com/munchdash/go-backend/internal/setting"
	"github.com/munchdash/go-backend/internal/storage"
	"github.com/munchdash/go-backend/internal/transaction"
	"github.com/munchdash/go-backend/internal/user"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	if cfg.IsProduction() {
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := database.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	users := user.NewRepository(pool)
	customers := customer.NewRepository(pool)
	riders := rider.NewRepository(pool)
	kitchens := kitchen.NewRepository(pool)
	orders := order.NewRepository(pool)
	transactions := transaction.NewRepository(pool)
	settings := setting.NewCachedStore(setting.NewRepository(pool), setting.AppConfigCacheTTL)
	tokens := auth.NewTokenService(pool, cfg.TokenTTL)
	passwordResets := auth.NewPasswordResetService(pool)
	emailVerifications := auth.NewEmailVerificationService(pool)
	throttle := auth.NewLoginThrottle(cfg.LoginMaxAttempts, cfg.LoginDecay)

	var baseMailer mail.Sender
	if strings.TrimSpace(cfg.ResendKey) != "" {
		baseMailer, err = mail.NewResendSender(cfg.ResendKey, cfg.FormattedMailFrom())
		if err != nil {
			return err
		}
	} else {
		baseMailer = mail.NewLogSender()
	}

	mailer, err := mail.NewAsyncSender(baseMailer)
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if closeErr := mailer.Close(closeCtx); closeErr != nil {
			slog.Error("failed to drain outbound email queue", "error", closeErr)
		}
	}()

	localStorage, err := storage.NewLocalStore(cfg.StorageDir)
	if err != nil {
		return err
	}

	sameSite, err := config.ParseSameSite(cfg.AuthCookieSameSite)
	if err != nil {
		return err
	}

	cookie := auth.CookieConfig{
		Name:     cfg.AuthCookieName,
		Domain:   cfg.AuthCookieDomain,
		Secure:   cfg.AuthCookieSecure,
		SameSite: sameSite,
		MaxAge:   cfg.TokenTTL,
	}

	adminAuthHandler, err := admin.NewAuthHandler(admin.AuthHandlerOptions{
		Users:      users,
		Tokens:     tokens,
		Throttle:   throttle,
		Cookie:     cookie,
		BcryptCost: cfg.BcryptCost,
	})
	if err != nil {
		return err
	}

	adminUserHandler, err := admin.NewUserHandler(admin.UserHandlerOptions{
		Users:       users,
		CurrentUser: auth.UserFromContext,
		BcryptCost:  cfg.BcryptCost,
	})
	if err != nil {
		return err
	}

	adminCustomerHandler, err := admin.NewCustomerHandler(admin.CustomerHandlerOptions{
		Customers: customers,
	})
	if err != nil {
		return err
	}

	adminRiderHandler, err := admin.NewRiderHandler(admin.RiderHandlerOptions{
		Riders: riders,
	})
	if err != nil {
		return err
	}

	adminKitchenHandler, err := admin.NewKitchenHandler(admin.KitchenHandlerOptions{
		Kitchens:    kitchens,
		Images:      localStorage,
		CurrentUser: auth.UserFromContext,
	})
	if err != nil {
		return err
	}

	adminKYBHandler, err := admin.NewKYBHandler(admin.KYBHandlerOptions{
		KYB:         kitchens,
		Mailer:      mailer,
		CurrentUser: auth.UserFromContext,
	})
	if err != nil {
		return err
	}

	adminOrderHandler, err := admin.NewOrderHandler(admin.OrderHandlerOptions{
		Orders:      orders,
		CurrentUser: auth.UserFromContext,
	})
	if err != nil {
		return err
	}

	adminTransactionHandler, err := admin.NewTransactionHandler(admin.TransactionHandlerOptions{
		Transactions: transactions,
	})
	if err != nil {
		return err
	}

	adminSettingHandler, err := admin.NewSettingHandler(admin.SettingHandlerOptions{
		Settings: settings,
	})
	if err != nil {
		return err
	}

	vendorThrottle := auth.NewLoginThrottle(cfg.LoginMaxAttempts, cfg.LoginDecay)
	vendorAuthHandler, err := vendors.NewAuthHandler(vendors.AuthHandlerOptions{
		Users:      users,
		Kitchens:   kitchens,
		Tokens:     tokens,
		Throttle:   vendorThrottle,
		BcryptCost: cfg.BcryptCost,
	})
	if err != nil {
		return err
	}

	vendorPasswordResetHandler, err := vendors.NewPasswordResetHandler(vendors.PasswordResetHandlerOptions{
		Users:      users,
		Resets:     passwordResets,
		Mailer:     mailer,
		BcryptCost: cfg.BcryptCost,
	})
	if err != nil {
		return err
	}

	vendorEmailVerificationHandler, err := vendors.NewEmailVerificationHandler(vendors.EmailVerificationHandlerOptions{
		Users:         users,
		Verifications: emailVerifications,
		Mailer:        mailer,
	})
	if err != nil {
		return err
	}

	vendorKitchenProfileHandler, err := vendors.NewKitchenProfileHandler(vendors.KitchenProfileHandlerOptions{
		Kitchens: kitchens,
		Images:   localStorage,
	})
	if err != nil {
		return err
	}

	vendorKitchenKYBHandler, err := vendors.NewKitchenKYBHandler(vendors.KitchenKYBHandlerOptions{
		Kitchens:  kitchens,
		Documents: localStorage,
	})
	if err != nil {
		return err
	}

	vendorAppConfigHandler, err := vendors.NewAppConfigHandler(vendors.AppConfigHandlerOptions{
		Config: settings,
	})
	if err != nil {
		return err
	}

	handler, err := router.New(router.Options{
		DB:        pool,
		Users:     users,
		Tokens:    tokens,
		AppConfig: settings,
		Admin: admin.Handlers{
			Auth:         adminAuthHandler,
			Users:        adminUserHandler,
			Customers:    adminCustomerHandler,
			Riders:       adminRiderHandler,
			Kitchens:     adminKitchenHandler,
			KYB:          adminKYBHandler,
			Orders:       adminOrderHandler,
			Transactions: adminTransactionHandler,
			Settings:     adminSettingHandler,
		},
		Vendors: vendors.Handlers{
			Auth:              vendorAuthHandler,
			PasswordReset:     vendorPasswordResetHandler,
			EmailVerification: vendorEmailVerificationHandler,
			KitchenProfile:    vendorKitchenProfileHandler,
			KitchenKYB:        vendorKitchenKYBHandler,
			AppConfig:         vendorAppConfigHandler,
		},
		Storage:            localStorage.HTTPHandler(),
		AuthCookie:         cookie,
		CORSAllowedOrigins: cfg.CORSAllowedOrigins,
		APIRateLimit:       cfg.APIRateLimit,
		RequestTimeout:     cfg.RequestTimeout,
	})
	if err != nil {
		return err
	}

	server := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		slog.Info("http server listening", "addr", cfg.HTTPAddr, "env", cfg.AppEnv)
		serverErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		slog.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	shutdownErr := server.Shutdown(shutdownCtx)
	mailErr := mailer.Close(shutdownCtx)
	return errors.Join(shutdownErr, mailErr)
}
