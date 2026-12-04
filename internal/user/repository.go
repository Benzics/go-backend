package user

import (
	"context"
	"errors"
	"fmt"
	"strings"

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

const searchCondition = `name ILIKE $1 ESCAPE '\' OR email ILIKE $1 ESCAPE '\' OR phone ILIKE $1 ESCAPE '\'`

var sortColumns = map[string]string{
	"id":         "id",
	"name":       "name",
	"email":      "email",
	"phone":      "phone",
	"role":       "role",
	"status":     "status",
	"created_at": "created_at",
	"updated_at": "updated_at",
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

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

func (r *Repository) FindByPhone(ctx context.Context, phone string) (*User, error) {
	return r.findOne(ctx, `SELECT `+columns+` FROM users WHERE phone = $1`, phone)
}

type ListParams struct {
	Search        string
	SortField     string
	SortDirection string
	Page          int
	PerPage       int
}

func (r *Repository) List(ctx context.Context, params ListParams) ([]*User, int64, error) {
	page := max(params.Page, 1)
	perPage := max(params.PerPage, 1)
	search := strings.TrimSpace(params.Search)

	var (
		where string
		args  []any
	)
	if search != "" {
		where = ` WHERE ` + searchCondition
		args = append(args, likePattern(search))
	}

	var total int64
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM users`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count users: %w", err)
	}

	offset := int64(page-1) * int64(perPage)
	if total == 0 || offset >= total {
		return []*User{}, total, nil
	}

	limitPlaceholder := len(args) + 1
	offsetPlaceholder := len(args) + 2
	query := fmt.Sprintf(
		`SELECT %s FROM users%s ORDER BY %s LIMIT $%d OFFSET $%d`,
		columns,
		where,
		orderByClause(params.SortField, params.SortDirection),
		limitPlaceholder,
		offsetPlaceholder,
	)
	args = append(args, perPage, offset)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()

	users := make([]*User, 0, perPage)
	for rows.Next() {
		u, err := scan(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan user: %w", err)
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list users rows: %w", err)
	}

	return users, total, nil
}

type UpdateParams struct {
	Name         *string
	Email        *string
	Phone        *string
	PasswordHash *string
	Role         *Role
	Status       *Status
}

func (r *Repository) Update(ctx context.Context, id int64, params UpdateParams) (*User, error) {
	setClauses := make([]string, 0, 7)
	args := make([]any, 0, 7)

	add := func(column string, value any) {
		args = append(args, value)
		setClauses = append(setClauses, fmt.Sprintf("%s = $%d", column, len(args)))
	}

	if params.Name != nil {
		add("name", *params.Name)
	}
	if params.Email != nil {
		add("email", *params.Email)
	}
	if params.Phone != nil {
		if *params.Phone == "" {
			add("phone", nil)
		} else {
			add("phone", *params.Phone)
		}
	}
	if params.PasswordHash != nil {
		add("password", *params.PasswordHash)
	}
	if params.Role != nil {
		add("role", *params.Role)
	}
	if params.Status != nil {
		add("status", *params.Status)
	}

	if len(setClauses) == 0 {
		return r.FindByID(ctx, id)
	}

	setClauses = append(setClauses, "updated_at = NOW()")
	args = append(args, id)

	query := fmt.Sprintf(
		`UPDATE users SET %s WHERE id = $%d RETURNING %s`,
		strings.Join(setClauses, ", "),
		len(args),
		columns,
	)

	u, err := scan(r.db.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
			return nil, ErrEmailTaken
		}
		return nil, fmt.Errorf("update user: %w", err)
	}

	return u, nil
}

func (r *Repository) UpdatePassword(ctx context.Context, id int64, passwordHash, rememberToken string) error {
	tag, err := r.db.Exec(ctx,
		`UPDATE users SET password = $1, remember_token = $2, updated_at = NOW() WHERE id = $3`,
		passwordHash, rememberToken, id,
	)
	if err != nil {
		return fmt.Errorf("update user password: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}

	return nil
}

func (r *Repository) MarkEmailVerified(ctx context.Context, id int64) (*User, error) {
	u, err := scan(r.db.QueryRow(ctx, `
		UPDATE users
		SET email_verified_at = COALESCE(email_verified_at, NOW()),
		    updated_at = NOW()
		WHERE id = $1
		RETURNING `+columns,
		id,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("mark email verified: %w", err)
	}

	return u, nil
}

func (r *Repository) Delete(ctx context.Context, id int64) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete user tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `DELETE FROM users WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("delete user: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}

	if _, err := tx.Exec(ctx,
		`DELETE FROM personal_access_tokens WHERE tokenable_type = $1 AND tokenable_id = $2`,
		ModelType, id,
	); err != nil {
		return fmt.Errorf("delete user access tokens: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete user tx: %w", err)
	}

	return nil
}

func (r *Repository) Search(ctx context.Context, query string, limit int) ([]SearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return []SearchResult{}, nil
	}
	if limit <= 0 {
		limit = 10
	}

	rows, err := r.db.Query(ctx,
		`SELECT id, name, email FROM users WHERE `+searchCondition+` ORDER BY id DESC LIMIT $2`,
		likePattern(query), limit,
	)
	if err != nil {
		return nil, fmt.Errorf("search users: %w", err)
	}
	defer rows.Close()

	results := make([]SearchResult, 0, limit)
	for rows.Next() {
		var item SearchResult
		if err := rows.Scan(&item.ID, &item.Name, &item.Email); err != nil {
			return nil, fmt.Errorf("scan user search result: %w", err)
		}
		results = append(results, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search users rows: %w", err)
	}

	return results, nil
}

func likePattern(search string) string {
	return "%" + likeEscaper.Replace(search) + "%"
}

func orderByClause(field, direction string) string {
	col, ok := sortColumns[strings.ToLower(strings.TrimSpace(field))]
	if !ok {
		return "id DESC"
	}

	var dir string
	switch strings.ToLower(strings.TrimSpace(direction)) {
	case "asc":
		dir = "ASC"
	case "desc":
		dir = "DESC"
	default:
		return "id DESC"
	}

	if col == "id" {
		return "id " + dir
	}

	return col + " " + dir + ", id DESC"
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
