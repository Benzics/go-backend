package rider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/munchdash/go-backend/internal/user"
)

const userColumns = `id, name, email, phone, email_verified_at, password, role, status,
	delivery_status, onboarding_complete, remember_token, created_at, updated_at`

const searchCondition = `(name ILIKE $2 ESCAPE '\' OR email ILIKE $2 ESCAPE '\' OR phone ILIKE $2 ESCAPE '\')`

var riderSortColumns = map[string]string{
	"id":              "id",
	"name":            "name",
	"email":           "email",
	"phone":           "phone",
	"role":            "role",
	"status":          "status",
	"delivery_status": "delivery_status",
	"created_at":      "created_at",
	"updated_at":      "updated_at",
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

type ListParams struct {
	Search        string
	SortField     string
	SortDirection string
	Page          int
	PerPage       int
}

func (r *Repository) List(ctx context.Context, params ListParams) ([]*user.User, int64, error) {
	page := max(params.Page, 1)
	perPage := max(params.PerPage, 1)
	search := strings.TrimSpace(params.Search)

	where := ` WHERE role = $1`
	args := []any{user.RoleRider}
	if search != "" {
		where += ` AND ` + searchCondition
		args = append(args, likePattern(search))
	}

	var total int64
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM users`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count riders: %w", err)
	}

	offset := int64(page-1) * int64(perPage)
	if total == 0 || offset >= total {
		return []*user.User{}, total, nil
	}

	limitPlaceholder := len(args) + 1
	offsetPlaceholder := len(args) + 2
	query := fmt.Sprintf(
		`SELECT %s FROM users%s ORDER BY %s LIMIT $%d OFFSET $%d`,
		userColumns,
		where,
		riderOrderByClause(params.SortField, params.SortDirection),
		limitPlaceholder,
		offsetPlaceholder,
	)
	args = append(args, perPage, offset)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list riders: %w", err)
	}
	defer rows.Close()

	riders := make([]*user.User, 0, perPage)
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan rider: %w", err)
		}
		riders = append(riders, u)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list riders rows: %w", err)
	}

	return riders, total, nil
}

func (r *Repository) FindByID(ctx context.Context, id int64) (*user.User, error) {
	u, err := scanUser(r.db.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find rider: %w", err)
	}
	if u.Role != user.RoleRider {
		return nil, ErrNotRider
	}

	return u, nil
}

func (r *Repository) Activate(ctx context.Context, id int64) (*user.User, error) {
	if _, err := r.FindByID(ctx, id); err != nil {
		return nil, err
	}

	u, err := scanUser(r.db.QueryRow(ctx, `
		UPDATE users
		SET status = $1, updated_at = NOW()
		WHERE id = $2 AND role = $3
		RETURNING `+userColumns,
		user.StatusActive, id, user.RoleRider,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("activate rider: %w", err)
	}

	return u, nil
}

func (r *Repository) Deactivate(ctx context.Context, id int64) (*user.User, error) {
	if _, err := r.FindByID(ctx, id); err != nil {
		return nil, err
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin deactivate rider tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	u, err := scanUser(tx.QueryRow(ctx, `
		UPDATE users
		SET status = $1, updated_at = NOW()
		WHERE id = $2 AND role = $3
		RETURNING `+userColumns,
		user.StatusInactive, id, user.RoleRider,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("deactivate rider: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`DELETE FROM personal_access_tokens WHERE tokenable_type = $1 AND tokenable_id = $2`,
		user.ModelType, id,
	); err != nil {
		return nil, fmt.Errorf("revoke rider tokens: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit deactivate rider tx: %w", err)
	}

	return u, nil
}

func (r *Repository) UpdateDeliveryStatus(ctx context.Context, id int64, status DeliveryStatus) (*user.User, error) {
	if _, err := r.FindByID(ctx, id); err != nil {
		return nil, err
	}

	u, err := scanUser(r.db.QueryRow(ctx, `
		UPDATE users
		SET delivery_status = $1, updated_at = NOW()
		WHERE id = $2 AND role = $3
		RETURNING `+userColumns,
		status, id, user.RoleRider,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("update rider delivery status: %w", err)
	}

	return u, nil
}

func likePattern(search string) string {
	return "%" + likeEscaper.Replace(search) + "%"
}

func riderOrderByClause(field, direction string) string {
	col, ok := riderSortColumns[strings.ToLower(strings.TrimSpace(field))]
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

func scanUser(row pgx.Row) (*user.User, error) {
	var u user.User
	err := row.Scan(
		&u.ID, &u.Name, &u.Email, &u.Phone, &u.EmailVerifiedAt, &u.Password, &u.Role, &u.Status,
		&u.DeliveryStatus, &u.OnboardingComplete, &u.RememberToken, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	return &u, nil
}
