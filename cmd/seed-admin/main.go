package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/munchdash/go-backend/internal/config"
	"github.com/munchdash/go-backend/internal/database"
	"github.com/munchdash/go-backend/internal/user"
)

func main() {
	if err := run(); err != nil {
		slog.Error("seed admin failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	name := flag.String("name", "", "admin full name")
	email := flag.String("email", "", "admin email")
	password := flag.String("password", "", "admin password (or set SEED_ADMIN_PASSWORD)")
	flag.Parse()

	if *password == "" {
		*password = os.Getenv("SEED_ADMIN_PASSWORD")
	}

	*name = strings.TrimSpace(*name)
	*email = strings.ToLower(strings.TrimSpace(*email))

	if *name == "" || *email == "" {
		return errors.New("-name and -email are required")
	}
	if len(*password) < 6 {
		return errors.New("password must be at least 6 characters")
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	ctx := context.Background()
	pool, err := database.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	hash, err := bcrypt.GenerateFromPassword([]byte(*password), cfg.BcryptCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}

	u, err := user.NewRepository(pool).Create(ctx, user.CreateParams{
		Name:         *name,
		Email:        *email,
		PasswordHash: string(hash),
		Role:         user.RoleAdmin,
		Status:       user.StatusActive,
	})
	if errors.Is(err, user.ErrEmailTaken) {
		return fmt.Errorf("a user with email %s already exists", *email)
	}
	if err != nil {
		return err
	}

	slog.Info("admin created", "id", u.ID, "email", u.Email)
	return nil
}
