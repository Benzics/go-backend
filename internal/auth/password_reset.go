package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	PasswordResetOTPTTL   = 10 * time.Minute
	PasswordResetTokenTTL = 15 * time.Minute

	IdentifierEmail = "email"
	IdentifierPhone = "phone"

	resetTokenLength    = 64
	rememberTokenLength = 60
)

var (
	ErrOTPInvalidOrExpired = errors.New("invalid or expired OTP")
	ErrOTPCodeMismatch     = errors.New("invalid OTP code")
	ErrResetTokenInvalid   = errors.New("invalid or expired reset token")
)

// PasswordResetSession represents a verified OTP session authorizing a password update.
type PasswordResetSession struct {
	UserID         int64
	IdentifierType string
	Identifier     string
	ExpiresAt      time.Time
}

// PasswordResetService persists hashed OTPs and reset tokens in PostgreSQL.
type PasswordResetService struct {
	db       *pgxpool.Pool
	otpTTL   time.Duration
	tokenTTL time.Duration
	now      func() time.Time
}

func NewPasswordResetService(db *pgxpool.Pool) *PasswordResetService {
	return &PasswordResetService{
		db:       db,
		otpTTL:   PasswordResetOTPTTL,
		tokenTTL: PasswordResetTokenTTL,
		now:      time.Now,
	}
}

// GenerateRememberToken returns a random 60-character alphanumeric remember token.
func GenerateRememberToken() string {
	return generateRandomString(rememberTokenLength)
}

// IssueOTP generates a 4-digit numeric OTP, stores its SHA-256 hash, and returns the plain OTP.
func (s *PasswordResetService) IssueOTP(ctx context.Context, userID int64, identifierType, identifier string) (string, error) {
	otp, err := generateNumericOTP()
	if err != nil {
		return "", fmt.Errorf("generate otp: %w", err)
	}

	expiresAt := s.now().Add(s.otpTTL)

	_, err = s.db.Exec(ctx, `
		INSERT INTO password_reset_otps (identifier_type, identifier, user_id, otp_hash, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, NOW())
		ON CONFLICT (identifier_type, identifier) DO UPDATE
		SET user_id = EXCLUDED.user_id,
		    otp_hash = EXCLUDED.otp_hash,
		    expires_at = EXCLUDED.expires_at,
		    created_at = NOW()`,
		identifierType, identifier, userID, HashSecret(otp), expiresAt,
	)
	if err != nil {
		return "", fmt.Errorf("store password reset otp: %w", err)
	}

	return otp, nil
}

// DeleteOTP removes any pending OTP for the given identifier.
func (s *PasswordResetService) DeleteOTP(ctx context.Context, identifierType, identifier string) error {
	if _, err := s.db.Exec(ctx,
		`DELETE FROM password_reset_otps WHERE identifier_type = $1 AND identifier = $2`,
		identifierType, identifier,
	); err != nil {
		return fmt.Errorf("delete password reset otp: %w", err)
	}

	return nil
}

// VerifyOTP validates the OTP, consumes it atomically, and issues a 64-character reset token.
func (s *PasswordResetService) VerifyOTP(ctx context.Context, identifierType, identifier, otp string) (string, error) {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin verify otp tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		userID    int64
		stored    string
		expiresAt time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT user_id, otp_hash, expires_at
		FROM password_reset_otps
		WHERE identifier_type = $1 AND identifier = $2
		FOR UPDATE`,
		identifierType, identifier,
	).Scan(&userID, &stored, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrOTPInvalidOrExpired
	}
	if err != nil {
		return "", fmt.Errorf("find password reset otp: %w", err)
	}

	now := s.now()
	if !now.Before(expiresAt) {
		if _, delErr := tx.Exec(ctx,
			`DELETE FROM password_reset_otps WHERE identifier_type = $1 AND identifier = $2`,
			identifierType, identifier,
		); delErr != nil {
			return "", fmt.Errorf("delete expired otp: %w", delErr)
		}
		if commitErr := tx.Commit(ctx); commitErr != nil {
			return "", fmt.Errorf("commit expired otp cleanup: %w", commitErr)
		}
		return "", ErrOTPInvalidOrExpired
	}

	if subtle.ConstantTimeCompare([]byte(stored), []byte(HashSecret(otp))) != 1 {
		return "", ErrOTPCodeMismatch
	}

	resetToken := generateRandomString(resetTokenLength)
	tokenExpiresAt := now.Add(s.tokenTTL)

	if _, err := tx.Exec(ctx, `
		INSERT INTO password_reset_sessions (token_hash, user_id, identifier_type, identifier, expires_at)
		VALUES ($1, $2, $3, $4, $5)`,
		HashSecret(resetToken), userID, identifierType, identifier, tokenExpiresAt,
	); err != nil {
		return "", fmt.Errorf("store password reset session: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`DELETE FROM password_reset_otps WHERE identifier_type = $1 AND identifier = $2`,
		identifierType, identifier,
	); err != nil {
		return "", fmt.Errorf("delete consumed otp: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit verify otp tx: %w", err)
	}

	return resetToken, nil
}

// FindResetSession looks up an active (non-expired) reset session by its plain-text reset token.
func (s *PasswordResetService) FindResetSession(ctx context.Context, resetToken string) (*PasswordResetSession, error) {
	if resetToken == "" {
		return nil, ErrResetTokenInvalid
	}

	tokenHash := HashSecret(resetToken)
	var session PasswordResetSession
	err := s.db.QueryRow(ctx, `
		SELECT user_id, identifier_type, identifier, expires_at
		FROM password_reset_sessions
		WHERE token_hash = $1`,
		tokenHash,
	).Scan(&session.UserID, &session.IdentifierType, &session.Identifier, &session.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrResetTokenInvalid
	}
	if err != nil {
		return nil, fmt.Errorf("find password reset session: %w", err)
	}

	if !s.now().Before(session.ExpiresAt) {
		_, _ = s.db.Exec(ctx, `DELETE FROM password_reset_sessions WHERE token_hash = $1`, tokenHash)
		return nil, ErrResetTokenInvalid
	}

	return &session, nil
}

// DeleteResetSession consumes a reset token so it cannot be reused.
func (s *PasswordResetService) DeleteResetSession(ctx context.Context, resetToken string) error {
	tag, err := s.db.Exec(ctx,
		`DELETE FROM password_reset_sessions WHERE token_hash = $1 AND expires_at > $2`,
		HashSecret(resetToken), s.now(),
	)
	if err != nil {
		return fmt.Errorf("delete password reset session: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrResetTokenInvalid
	}

	return nil
}

func generateNumericOTP() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(10000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%04d", n.Int64()), nil
}
