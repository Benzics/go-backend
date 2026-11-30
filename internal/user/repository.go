package user

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrNotFound   = errors.New("user not found")
	ErrEmailTaken = errors.New("email already taken")
)

const uniqueViolation = "23505"

const columns = `id, name, email, phone, email_verified_at, password, role, status,
	delivery_status, onboarding_complete, remember_token, created_at, updated_at`

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

type CreateParams struct {
	Name         string
	Email        string
	Phone        *string
	PasswordHash string
	Role         Role
	Status       Status
}

func (r *Repository) Create(ctx context.Context, params CreateParams) (*User, error) {
	if params.Status == "" {
		params.Status = StatusActive
	}
	if params.Role == "" {
		params.Role = RoleCustomer
	}

	row := r.db.QueryRow(ctx, `
		INSERT INTO users (name, email, phone, password, role, status)
		VALUES ($1, $2, $3, $4, $5, $6)
		RETURNING `+columns,
		params.Name, params.Email, params.Phone, params.PasswordHash, params.Role, params.Status,
	)

	u, err := scan(row)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
			return nil, ErrEmailTaken
		}
		return nil, fmt.Errorf("create user: %w", err)
	}

	return u, nil
}

func (r *Repository) FindByID(ctx context.Context, id int64) (*User, error) {
	return r.findOne(ctx, `SELECT `+columns+` FROM users WHERE id = $1`, id)
}

func (r *Repository) FindByEmail(ctx context.Context, email string) (*User, error) {
	return r.findOne(ctx, `SELECT `+columns+` FROM users WHERE email = $1`, email)
}

func (r *Repository) findOne(ctx context.Context, query string, args ...any) (*User, error) {
	u, err := scan(r.db.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find user: %w", err)
	}

	return u, nil
}

func scan(row pgx.Row) (*User, error) {
	var u User
	err := row.Scan(
		&u.ID, &u.Name, &u.Email, &u.Phone, &u.EmailVerifiedAt, &u.Password, &u.Role, &u.Status,
		&u.DeliveryStatus, &u.OnboardingComplete, &u.RememberToken, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	return &u, nil
}
