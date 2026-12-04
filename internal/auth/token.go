package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/munchdash/go-backend/internal/user"
)

var ErrInvalidToken = errors.New("invalid access token")

const (
	secretLength   = 40
	secretAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
)

// AccessToken is a row of personal_access_tokens, compatible with Laravel Sanctum.
type AccessToken struct {
	ID        int64
	UserID    int64
	Name      string
	ExpiresAt *time.Time
}

type TokenService struct {
	db  *pgxpool.Pool
	ttl time.Duration
	now func() time.Time
}

func NewTokenService(db *pgxpool.Pool, ttl time.Duration) *TokenService {
	return &TokenService{db: db, ttl: ttl, now: time.Now}
}

// Create stores a hashed token for the user and returns the plain-text "{id}|{secret}" value.
func (s *TokenService) Create(ctx context.Context, userID int64, name string) (string, error) {
	secret := generateSecret()

	var expiresAt *time.Time
	if s.ttl > 0 {
		t := s.now().Add(s.ttl)
		expiresAt = &t
	}

	var id int64
	err := s.db.QueryRow(ctx, `
		INSERT INTO personal_access_tokens (tokenable_type, tokenable_id, name, token, abilities, expires_at)
		VALUES ($1, $2, $3, $4, '["*"]', $5)
		RETURNING id`,
		user.ModelType, userID, name, HashSecret(secret), expiresAt,
	).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("create access token: %w", err)
	}

	return fmt.Sprintf("%d|%s", id, secret), nil
}

// Resolve looks up the token behind a plain-text bearer value and records its use.
func (s *TokenService) Resolve(ctx context.Context, plainText string) (*AccessToken, error) {
	id, secret, ok := ParsePlainTextToken(plainText)
	if !ok {
		return nil, ErrInvalidToken
	}

	query := `SELECT id, tokenable_id, name, token, expires_at FROM personal_access_tokens
		WHERE tokenable_type = $1 AND `
	args := []any{user.ModelType}
	if id > 0 {
		query += `id = $2`
		args = append(args, id)
	} else {
		query += `token = $2`
		args = append(args, HashSecret(secret))
	}

	var token AccessToken
	var storedHash string
	err := s.db.QueryRow(ctx, query, args...).Scan(&token.ID, &token.UserID, &token.Name, &storedHash, &token.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, fmt.Errorf("resolve access token: %w", err)
	}

	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(HashSecret(secret))) != 1 {
		return nil, ErrInvalidToken
	}
	if token.ExpiresAt != nil && !s.now().Before(*token.ExpiresAt) {
		return nil, ErrInvalidToken
	}

	if _, err := s.db.Exec(ctx, `UPDATE personal_access_tokens SET last_used_at = NOW() WHERE id = $1`, token.ID); err != nil {
		return nil, fmt.Errorf("touch access token: %w", err)
	}

	return &token, nil
}

func (s *TokenService) Delete(ctx context.Context, tokenID int64) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM personal_access_tokens WHERE id = $1`, tokenID); err != nil {
		return fmt.Errorf("delete access token: %w", err)
	}

	return nil
}

// ParsePlainTextToken splits a Sanctum "{id}|{secret}" token. A bare secret (no id) is also
// accepted, matching Sanctum's lookup behaviour; id is 0 in that case.
func ParsePlainTextToken(plainText string) (id int64, secret string, ok bool) {
	idPart, secretPart, hasID := strings.Cut(plainText, "|")
	if !hasID {
		return 0, plainText, plainText != ""
	}

	id, err := strconv.ParseInt(idPart, 10, 64)
	if err != nil || id <= 0 || secretPart == "" {
		return 0, "", false
	}

	return id, secretPart, true
}

func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func generateSecret() string {
	return generateRandomString(secretLength)
}

func generateRandomString(length int) string {
	// 248 is the largest multiple of len(secretAlphabet) below 256; rejecting bytes above it keeps the distribution uniform.
	const limit = 248

	out := make([]byte, 0, length)
	buf := make([]byte, length)
	for len(out) < length {
		_, _ = rand.Read(buf)
		for _, b := range buf {
			if b < limit && len(out) < length {
				out = append(out, secretAlphabet[int(b)%len(secretAlphabet)])
			}
		}
	}

	return string(out)
}
