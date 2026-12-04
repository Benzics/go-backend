package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const EmailVerificationOTPTTL = 10 * time.Minute

// EmailVerificationService persists hashed email verification OTPs in PostgreSQL.
type EmailVerificationService struct {
	db     *pgxpool.Pool
	otpTTL time.Duration
	now    func() time.Time
}

func NewEmailVerificationService(db *pgxpool.Pool) *EmailVerificationService {
	return &EmailVerificationService{
		db:     db,
		otpTTL: EmailVerificationOTPTTL,
		now:    time.Now,
	}
}

// IssueOTP generates a 4-digit numeric OTP, stores its SHA-256 hash, and returns the plain OTP.
func (s *EmailVerificationService) IssueOTP(ctx context.Context, userID int64, email string) (string, error) {
	otp, err := generateNumericOTP()
	if err != nil {
		return "", fmt.Errorf("generate email verification otp: %w", err)
	}

	expiresAt := s.now().Add(s.otpTTL)
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))

	_, err = s.db.Exec(ctx, `
		INSERT INTO email_verification_otps (user_id, email, otp_hash, expires_at, created_at)
		VALUES ($1, $2, $3, $4, NOW())
		ON CONFLICT (user_id) DO UPDATE
		SET email = EXCLUDED.email,
		    otp_hash = EXCLUDED.otp_hash,
		    expires_at = EXCLUDED.expires_at,
		    created_at = NOW()`,
		userID, normalizedEmail, HashSecret(otp), expiresAt,
	)
	if err != nil {
		return "", fmt.Errorf("store email verification otp: %w", err)
	}

	return otp, nil
}

// DeleteOTP removes any pending email verification OTP for the user.
func (s *EmailVerificationService) DeleteOTP(ctx context.Context, userID int64) error {
	if _, err := s.db.Exec(ctx,
		`DELETE FROM email_verification_otps WHERE user_id = $1`,
		userID,
	); err != nil {
		return fmt.Errorf("delete email verification otp: %w", err)
	}

	return nil
}

// VerifyOTP validates the OTP for the user's current email and consumes it atomically.
func (s *EmailVerificationService) VerifyOTP(ctx context.Context, userID int64, email, otp string) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin verify email otp tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		storedEmail string
		storedHash  string
		expiresAt   time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT email, otp_hash, expires_at
		FROM email_verification_otps
		WHERE user_id = $1
		FOR UPDATE`,
		userID,
	).Scan(&storedEmail, &storedHash, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrOTPInvalidOrExpired
	}
	if err != nil {
		return fmt.Errorf("find email verification otp: %w", err)
	}

	now := s.now()
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	if !now.Before(expiresAt) || strings.ToLower(strings.TrimSpace(storedEmail)) != normalizedEmail {
		if _, delErr := tx.Exec(ctx,
			`DELETE FROM email_verification_otps WHERE user_id = $1`,
			userID,
		); delErr != nil {
			return fmt.Errorf("delete stale email verification otp: %w", delErr)
		}
		if commitErr := tx.Commit(ctx); commitErr != nil {
			return fmt.Errorf("commit stale email verification otp cleanup: %w", commitErr)
		}
		return ErrOTPInvalidOrExpired
	}

	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(HashSecret(otp))) != 1 {
		return ErrOTPCodeMismatch
	}

	if _, err := tx.Exec(ctx,
		`DELETE FROM email_verification_otps WHERE user_id = $1`,
		userID,
	); err != nil {
		return fmt.Errorf("delete consumed email verification otp: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit verify email otp tx: %w", err)
	}

	return nil
}
