package config

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"
)

type Config struct {
	AppEnv             string   `env:"APP_ENV" envDefault:"local"`
	HTTPAddr           string   `env:"HTTP_ADDR" envDefault:":8080"`
	DatabaseURL        string   `env:"DATABASE_URL,required"`
	CORSAllowedOrigins []string `env:"CORS_ALLOWED_ORIGINS" envSeparator:"," envDefault:"http://localhost:3000"`
	BcryptCost         int      `env:"BCRYPT_COST" envDefault:"12"`
	// TokenTTL of 0 means tokens never expire and the auth cookie only lives for the browser session.
	TokenTTL         time.Duration `env:"TOKEN_TTL" envDefault:"168h"`
	APIRateLimit     int           `env:"API_RATE_LIMIT" envDefault:"60"`
	LoginMaxAttempts int           `env:"LOGIN_MAX_ATTEMPTS" envDefault:"5"`
	LoginDecay       time.Duration `env:"LOGIN_DECAY" envDefault:"1m"`
	ShutdownTimeout  time.Duration `env:"SHUTDOWN_TIMEOUT" envDefault:"15s"`
	RequestTimeout   time.Duration `env:"REQUEST_TIMEOUT" envDefault:"30s"`

	AuthCookieName     string `env:"AUTH_COOKIE_NAME" envDefault:"munchdash_admin_token"`
	AuthCookieDomain   string `env:"AUTH_COOKIE_DOMAIN"`
	AuthCookieSecure   bool   `env:"AUTH_COOKIE_SECURE" envDefault:"true"`
	AuthCookieSameSite string `env:"AUTH_COOKIE_SAMESITE" envDefault:"lax"`

	StorageDir string `env:"STORAGE_DIR" envDefault:"./storage/app/public"`

	ResendKey    string `env:"RESEND_KEY"`
	MailFrom     string `env:"MAIL_FROM" envDefault:"info@munchdashng.com"`
	MailFromName string `env:"MAIL_FROM_NAME" envDefault:"MunchDash"`
}

// Load reads configuration from the environment, loading a .env file first if one exists.
func Load() (Config, error) {
	_ = godotenv.Load()

	cfg, err := env.ParseAs[Config]()
	if err != nil {
		return Config{}, fmt.Errorf("load config: %w", err)
	}

	sameSite, err := ParseSameSite(cfg.AuthCookieSameSite)
	if err != nil {
		return Config{}, err
	}
	if sameSite == http.SameSiteNoneMode && !cfg.AuthCookieSecure {
		return Config{}, errors.New("load config: AUTH_COOKIE_SAMESITE=none requires AUTH_COOKIE_SECURE=true")
	}
	if strings.TrimSpace(cfg.MailFrom) == "" {
		return Config{}, errors.New("load config: MAIL_FROM is required")
	}
	if cfg.IsProduction() && strings.TrimSpace(cfg.ResendKey) == "" {
		return Config{}, errors.New("load config: RESEND_KEY is required in production")
	}

	return cfg, nil
}

func (c Config) IsProduction() bool {
	return c.AppEnv == "production"
}

func (c Config) FormattedMailFrom() string {
	from := strings.TrimSpace(c.MailFrom)
	if from == "" || strings.Contains(from, "<") {
		return from
	}
	name := strings.TrimSpace(c.MailFromName)
	if name == "" {
		return from
	}
	return fmt.Sprintf("%s <%s>", name, from)
}

func ParseSameSite(value string) (http.SameSite, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "lax", "":
		return http.SameSiteLaxMode, nil
	case "strict":
		return http.SameSiteStrictMode, nil
	case "none":
		return http.SameSiteNoneMode, nil
	default:
		return 0, fmt.Errorf("load config: invalid AUTH_COOKIE_SAMESITE %q (want lax, strict or none)", value)
	}
}
