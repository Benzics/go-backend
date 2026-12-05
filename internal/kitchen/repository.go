package kitchen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/munchdash/go-backend/internal/user"
)

const (
	uniqueViolation     = "23505"
	foreignKeyViolation = "23503"
	maxSlugAttempts     = 100
)

const kitchenSelectColumns = `
	k.id, k.user_id, k.name, k.slug, k.description, k.address, k.city, k.state,
	k.latitude::text, k.longitude::text, k.cover_photo, k.profile_photo, k.is_active,
	k.profile_completed_at, k.bank_name, k.bank_account_name, k.bank_account_number,
	k.payout_completed_at, k.is_business_registered, k.business_verification_status,
	k.business_verification_completed_at, k.business_verified_at, k.created_at, k.updated_at`

const kitchenReturningColumns = `
	id, user_id, name, slug, description, address, city, state,
	latitude::text, longitude::text, cover_photo, profile_photo, is_active,
	profile_completed_at, bank_name, bank_account_name, bank_account_number,
	payout_completed_at, is_business_registered, business_verification_status,
	business_verification_completed_at, business_verified_at, created_at, updated_at`

const ownerSelectColumns = `
	u.id, u.name, u.email, u.phone, u.email_verified_at, u.role, u.status,
	u.delivery_status, u.onboarding_complete, u.created_at, u.updated_at`

const kitchenSearchCondition = `(
	k.name ILIKE $1 ESCAPE '\'
	OR k.slug ILIKE $1 ESCAPE '\'
	OR k.address ILIKE $1 ESCAPE '\'
	OR k.city ILIKE $1 ESCAPE '\'
	OR k.state ILIKE $1 ESCAPE '\'
	OR k.description ILIKE $1 ESCAPE '\'
	OR u.name ILIKE $1 ESCAPE '\'
	OR u.email ILIKE $1 ESCAPE '\'
)`

var kitchenSortColumns = map[string]string{
	"id":         "k.id",
	"name":       "k.name",
	"address":    "k.address",
	"city":       "k.city",
	"state":      "k.state",
	"is_active":  "k.is_active",
	"created_at": "k.created_at",
	"updated_at": "k.updated_at",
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

func (r *Repository) List(ctx context.Context, params ListParams) ([]*Kitchen, int64, error) {
	page := max(params.Page, 1)
	perPage := max(params.PerPage, 1)
	search := strings.TrimSpace(params.Search)

	var (
		where string
		args  []any
	)
	if search != "" {
		where = ` WHERE ` + kitchenSearchCondition
		args = append(args, likePattern(search))
	}

	var total int64
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM kitchens k JOIN users u ON u.id = k.user_id`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count kitchens: %w", err)
	}

	offset := int64(page-1) * int64(perPage)
	if total == 0 || offset >= total {
		return []*Kitchen{}, total, nil
	}

	limitPlaceholder := len(args) + 1
	offsetPlaceholder := len(args) + 2
	query := fmt.Sprintf(
		`SELECT %s, %s FROM kitchens k JOIN users u ON u.id = k.user_id%s ORDER BY %s LIMIT $%d OFFSET $%d`,
		kitchenSelectColumns,
		ownerSelectColumns,
		where,
		kitchenOrderByClause(params.SortField, params.SortDirection),
		limitPlaceholder,
		offsetPlaceholder,
	)
	args = append(args, perPage, offset)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list kitchens: %w", err)
	}
	defer rows.Close()

	kitchens := make([]*Kitchen, 0, perPage)
	for rows.Next() {
		k, err := scanKitchenWithUser(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan kitchen: %w", err)
		}
		kitchens = append(kitchens, k)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list kitchens rows: %w", err)
	}

	return kitchens, total, nil
}

// FindBySlug returns a kitchen with its owner and audit trail (including audit users) eager-loaded.
func (r *Repository) FindBySlug(ctx context.Context, slug string) (*Kitchen, error) {
	k, err := scanKitchenWithUser(r.db.QueryRow(ctx,
		`SELECT `+kitchenSelectColumns+`, `+ownerSelectColumns+`
		 FROM kitchens k
		 JOIN users u ON u.id = k.user_id
		 WHERE k.slug = $1`,
		slug,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find kitchen by slug: %w", err)
	}

	audits, err := r.loadAudits(ctx, k.ID)
	if err != nil {
		return nil, err
	}
	k.Audits = &audits

	latestKYB, err := r.findLatestKYBByKitchenID(ctx, r.db, k.ID)
	if err != nil {
		return nil, err
	}
	k.LatestKYB = latestKYB

	return k, nil
}

// FindByUserID returns the primary kitchen belonging to the given vendor user.
func (r *Repository) FindByUserID(ctx context.Context, userID int64) (*Kitchen, error) {
	k, err := scanKitchen(r.db.QueryRow(ctx,
		`SELECT `+kitchenReturningColumns+`
		 FROM kitchens
		 WHERE user_id = $1
		 ORDER BY id ASC
		 LIMIT 1`,
		userID,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find kitchen by user id: %w", err)
	}

	latestKYB, err := r.findLatestKYBByKitchenID(ctx, r.db, k.ID)
	if err != nil {
		return nil, err
	}
	k.LatestKYB = latestKYB

	return k, nil
}

type RegisterVendorParams struct {
	Name         string
	KitchenName  string
	Email        string
	PasswordHash string
}

// RegisterVendor atomically creates a kitchen user account and its initial kitchen record.
func (r *Repository) RegisterVendor(ctx context.Context, params RegisterVendorParams, audit AuditMetadata) (*user.User, *Kitchen, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin register vendor tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var u user.User
	err = tx.QueryRow(ctx, `
		INSERT INTO users (name, email, password, role, status)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, name, email, phone, email_verified_at, password, role, status,
		          delivery_status, onboarding_complete, remember_token, created_at, updated_at`,
		params.Name, params.Email, params.PasswordHash, user.RoleKitchen, user.StatusActive,
	).Scan(
		&u.ID, &u.Name, &u.Email, &u.Phone, &u.EmailVerifiedAt, &u.Password, &u.Role, &u.Status,
		&u.DeliveryStatus, &u.OnboardingComplete, &u.RememberToken, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
			return nil, nil, user.ErrEmailTaken
		}
		return nil, nil, fmt.Errorf("register vendor user: %w", err)
	}

	var k *Kitchen
	baseSlug := Slugify(params.KitchenName)
	for attempt := 0; attempt < 5; attempt++ {
		slug, err := nextKitchenSlug(ctx, tx, baseSlug)
		if err != nil {
			return nil, nil, err
		}

		sp, err := tx.Begin(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("begin kitchen slug savepoint: %w", err)
		}

		k, err = scanKitchen(sp.QueryRow(ctx, `
			INSERT INTO kitchens (user_id, name, slug, address, is_active)
			VALUES ($1, $2, $3, '', TRUE)
			RETURNING `+kitchenReturningColumns,
			u.ID, params.KitchenName, slug,
		))
		if err != nil {
			_ = sp.Rollback(ctx)
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == uniqueViolation {
				continue
			}
			return nil, nil, fmt.Errorf("register vendor kitchen: %w", err)
		}

		if err := sp.Commit(ctx); err != nil {
			return nil, nil, fmt.Errorf("commit kitchen slug savepoint: %w", err)
		}
		break
	}
	if k == nil {
		return nil, nil, fmt.Errorf("register vendor kitchen: could not allocate unique slug")
	}

	if audit.UserID == nil {
		uid := u.ID
		audit.UserID = &uid
	}
	if err := insertAudit(ctx, tx, "created", k.ID, map[string]any{}, kitchenAuditSnapshot(k), audit); err != nil {
		return nil, nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("commit register vendor tx: %w", err)
	}

	k.User = &u
	return &u, k, nil
}

type CreateParams struct {
	UserID       int64
	Name         string
	Description  *string
	Address      string
	City         *string
	State        *string
	Latitude     *string
	Longitude    *string
	CoverPhoto   *string
	ProfilePhoto *string
	IsActive     bool
}

func (r *Repository) Create(ctx context.Context, params CreateParams, audit AuditMetadata) (*Kitchen, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create kitchen tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	owner, err := findOwner(ctx, tx, params.UserID)
	if err != nil {
		return nil, err
	}

	slug, err := nextKitchenSlug(ctx, tx, Slugify(params.Name))
	if err != nil {
		return nil, err
	}

	k, err := scanKitchen(tx.QueryRow(ctx, `
		INSERT INTO kitchens (
			user_id, name, slug, description, address, city, state,
			latitude, longitude, cover_photo, profile_photo, is_active
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8::numeric, $9::numeric, $10, $11, $12)
		RETURNING `+kitchenReturningColumns,
		params.UserID, params.Name, slug, params.Description, params.Address,
		params.City, params.State, params.Latitude, params.Longitude,
		params.CoverPhoto, params.ProfilePhoto, params.IsActive,
	))
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == foreignKeyViolation {
			return nil, ErrOwnerNotFound
		}
		return nil, fmt.Errorf("create kitchen: %w", err)
	}

	if err := insertAudit(ctx, tx, "created", k.ID, map[string]any{}, kitchenAuditSnapshot(k), audit); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create kitchen tx: %w", err)
	}

	k.User = owner
	return k, nil
}

type UpdateParams struct {
	UserID               *int64
	Name                 *string
	Description          NullableField[string]
	Address              *string
	City                 NullableField[string]
	State                NullableField[string]
	Latitude             NullableField[string]
	Longitude            NullableField[string]
	CoverPhoto           NullableField[string]
	ProfilePhoto         NullableField[string]
	IsActive             *bool
	MarkProfileCompleted bool
	BankName             NullableField[string]
	BankAccountName      NullableField[string]
	BankAccountNumber    NullableField[string]
	MarkPayoutCompleted  bool
}

func (r *Repository) Update(ctx context.Context, slug string, params UpdateParams, audit AuditMetadata) (*Kitchen, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update kitchen tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	existing, err := scanKitchenWithUser(tx.QueryRow(ctx,
		`SELECT `+kitchenSelectColumns+`, `+ownerSelectColumns+`
		 FROM kitchens k
		 JOIN users u ON u.id = k.user_id
		 WHERE k.slug = $1`,
		slug,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find kitchen for update: %w", err)
	}

	owner := existing.User
	if params.UserID != nil && *params.UserID != existing.UserID {
		owner, err = findOwner(ctx, tx, *params.UserID)
		if err != nil {
			return nil, err
		}
	}

	setClauses, args := buildKitchenUpdateClauses(params)
	if len(setClauses) == 0 {
		return existing, nil
	}

	setClauses = append(setClauses, "updated_at = NOW()")
	args = append(args, existing.ID)
	query := fmt.Sprintf(
		`UPDATE kitchens SET %s WHERE id = $%d RETURNING %s`,
		strings.Join(setClauses, ", "),
		len(args),
		kitchenReturningColumns,
	)

	updated, err := scanKitchen(tx.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == foreignKeyViolation {
			return nil, ErrOwnerNotFound
		}
		return nil, fmt.Errorf("update kitchen: %w", err)
	}

	oldValues, newValues := diffKitchenAudit(existing, updated)
	if len(newValues) > 0 {
		if err := insertAudit(ctx, tx, "updated", updated.ID, oldValues, newValues, audit); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update kitchen tx: %w", err)
	}

	updated.User = owner
	return updated, nil
}

// UpdateByUserID updates the primary kitchen belonging to userID and returns the updated kitchen
// along with any replaced or removed photo storage paths for post-commit cleanup.
func (r *Repository) UpdateByUserID(ctx context.Context, userID int64, params UpdateParams, audit AuditMetadata) (*Kitchen, []string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("begin update vendor kitchen tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	existing, err := scanKitchen(tx.QueryRow(ctx,
		`SELECT `+kitchenReturningColumns+`
		 FROM kitchens
		 WHERE user_id = $1
		 ORDER BY id ASC
		 LIMIT 1
		 FOR UPDATE`,
		userID,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("find vendor kitchen for update: %w", err)
	}

	setClauses, args := buildKitchenUpdateClauses(params)
	if len(setClauses) == 0 {
		return existing, nil, nil
	}

	setClauses = append(setClauses, "updated_at = NOW()")
	args = append(args, existing.ID)
	query := fmt.Sprintf(
		`UPDATE kitchens SET %s WHERE id = $%d RETURNING %s`,
		strings.Join(setClauses, ", "),
		len(args),
		kitchenReturningColumns,
	)

	updated, err := scanKitchen(tx.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("update vendor kitchen: %w", err)
	}

	if audit.UserID == nil {
		uid := userID
		audit.UserID = &uid
	}
	oldValues, newValues := diffKitchenAudit(existing, updated)
	if len(newValues) > 0 {
		if err := insertAudit(ctx, tx, "updated", updated.ID, oldValues, newValues, audit); err != nil {
			return nil, nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, fmt.Errorf("commit update vendor kitchen tx: %w", err)
	}

	return updated, replacedPhotoPaths(existing, updated), nil
}

func (r *Repository) Delete(ctx context.Context, slug string, audit AuditMetadata) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin delete kitchen tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	existing, err := scanKitchen(tx.QueryRow(ctx,
		`SELECT `+kitchenReturningColumns+` FROM kitchens WHERE slug = $1`,
		slug,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("find kitchen for delete: %w", err)
	}

	tag, err := tx.Exec(ctx, `DELETE FROM kitchens WHERE id = $1`, existing.ID)
	if err != nil {
		return fmt.Errorf("delete kitchen: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}

	if err := insertAudit(ctx, tx, "deleted", existing.ID, kitchenAuditSnapshot(existing), map[string]any{}, audit); err != nil {
		return err
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit delete kitchen tx: %w", err)
	}

	return nil
}

func (r *Repository) findKitchenBySlug(ctx context.Context, q queryRower, slug string) (*Kitchen, error) {
	k, err := scanKitchen(q.QueryRow(ctx,
		`SELECT `+kitchenReturningColumns+` FROM kitchens WHERE slug = $1`,
		slug,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find kitchen by slug: %w", err)
	}
	return k, nil
}

func (r *Repository) loadAudits(ctx context.Context, kitchenID int64) ([]Audit, error) {
	rows, err := r.db.Query(ctx, `
		SELECT
			a.id, a.user_type, a.user_id, a.event, a.auditable_type, a.auditable_id,
			a.old_values, a.new_values, a.url, a.ip_address, a.user_agent, a.tags,
			a.created_at, a.updated_at,
			`+ownerSelectColumns+`
		FROM audits a
		LEFT JOIN users u ON u.id = a.user_id
		WHERE a.auditable_type = $1 AND a.auditable_id = $2
		ORDER BY a.created_at DESC, a.id DESC`,
		ModelType, kitchenID,
	)
	if err != nil {
		return nil, fmt.Errorf("load kitchen audits: %w", err)
	}
	defer rows.Close()

	audits := []Audit{}
	for rows.Next() {
		a, err := scanAudit(rows)
		if err != nil {
			return nil, fmt.Errorf("scan kitchen audit: %w", err)
		}
		audits = append(audits, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("load kitchen audits rows: %w", err)
	}

	return audits, nil
}

type queryRower interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func findOwner(ctx context.Context, q queryRower, userID int64) (*user.User, error) {
	var u user.User
	err := q.QueryRow(ctx, `
		SELECT id, name, email, phone, email_verified_at, role, status,
		       delivery_status, onboarding_complete, created_at, updated_at
		FROM users
		WHERE id = $1`,
		userID,
	).Scan(
		&u.ID, &u.Name, &u.Email, &u.Phone, &u.EmailVerifiedAt, &u.Role, &u.Status,
		&u.DeliveryStatus, &u.OnboardingComplete, &u.CreatedAt, &u.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrOwnerNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find kitchen owner: %w", err)
	}
	return &u, nil
}

func nextKitchenSlug(ctx context.Context, q queryRower, base string) (string, error) {
	for attempt := 1; attempt <= maxSlugAttempts; attempt++ {
		slug := candidateSlug(base, attempt)
		var exists bool
		if err := q.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM kitchens WHERE slug = $1)`, slug).Scan(&exists); err != nil {
			return "", fmt.Errorf("check kitchen slug: %w", err)
		}
		if !exists {
			return slug, nil
		}
	}
	return fmt.Sprintf("%s-%d", base, time.Now().UnixNano()), nil
}

func insertAudit(ctx context.Context, tx pgx.Tx, event string, kitchenID int64, oldValues, newValues map[string]any, meta AuditMetadata) error {
	oldJSON, err := json.Marshal(oldValues)
	if err != nil {
		return fmt.Errorf("marshal audit old_values: %w", err)
	}
	newJSON, err := json.Marshal(newValues)
	if err != nil {
		return fmt.Errorf("marshal audit new_values: %w", err)
	}

	var userType *string
	if meta.UserID != nil {
		t := user.ModelType
		userType = &t
	}

	_, err = tx.Exec(ctx, `
		INSERT INTO audits (
			user_type, user_id, event, auditable_type, auditable_id,
			old_values, new_values, url, ip_address, user_agent
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		userType, meta.UserID, event, ModelType, kitchenID,
		string(oldJSON), string(newJSON),
		nullableText(meta.URL, 0),
		nullableText(meta.IPAddress, 45),
		nullableText(meta.UserAgent, 1023),
	)
	if err != nil {
		return fmt.Errorf("insert kitchen audit: %w", err)
	}
	return nil
}

func nullableText(value string, maxLen int) *string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	if maxLen > 0 && len(trimmed) > maxLen {
		trimmed = trimmed[:maxLen]
	}
	return &trimmed
}

func kitchenAuditSnapshot(k *Kitchen) map[string]any {
	return map[string]any{
		"id":                                 k.ID,
		"user_id":                            k.UserID,
		"name":                               k.Name,
		"slug":                               derefOrNil(k.Slug),
		"description":                        derefOrNil(k.Description),
		"address":                            k.Address,
		"city":                               derefOrNil(k.City),
		"state":                              derefOrNil(k.State),
		"latitude":                           derefOrNil(k.Latitude),
		"longitude":                          derefOrNil(k.Longitude),
		"cover_photo":                        derefOrNil(k.CoverPhoto),
		"profile_photo":                      derefOrNil(k.ProfilePhoto),
		"is_active":                          k.IsActive,
		"profile_completed_at":               derefTimeOrNil(k.ProfileCompletedAt),
		"bank_name":                          derefOrNil(k.BankName),
		"bank_account_name":                  derefOrNil(k.BankAccountName),
		"bank_account_number":                maskAccountNumber(k.BankAccountNumber),
		"payout_completed_at":                derefTimeOrNil(k.PayoutCompletedAt),
		"is_business_registered":             k.IsBusinessRegistered,
		"business_verification_status":       string(k.BusinessVerificationStatus),
		"business_verification_completed_at": derefTimeOrNil(k.BusinessVerificationCompletedAt),
		"business_verified_at":               derefTimeOrNil(k.BusinessVerifiedAt),
	}
}

func maskAccountNumber(s *string) any {
	if s == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*s)
	if trimmed == "" {
		return nil
	}
	runes := []rune(trimmed)
	if len(runes) <= 4 {
		return strings.Repeat("*", len(runes))
	}
	return strings.Repeat("*", len(runes)-4) + string(runes[len(runes)-4:])
}

func diffKitchenAudit(before, after *Kitchen) (oldValues, newValues map[string]any) {
	oldValues = map[string]any{}
	newValues = map[string]any{}

	beforeMap := kitchenAuditSnapshot(before)
	afterMap := kitchenAuditSnapshot(after)

	for key, afterVal := range afterMap {
		if key == "id" {
			continue
		}
		beforeVal := beforeMap[key]
		if beforeVal != afterVal {
			oldValues[key] = beforeVal
			newValues[key] = afterVal
		}
	}

	return oldValues, newValues
}

func derefOrNil(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func derefTimeOrNil(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func replacedPhotoPaths(before, after *Kitchen) []string {
	var paths []string
	if before.CoverPhoto != nil && *before.CoverPhoto != "" {
		if after.CoverPhoto == nil || *after.CoverPhoto != *before.CoverPhoto {
			paths = append(paths, *before.CoverPhoto)
		}
	}
	if before.ProfilePhoto != nil && *before.ProfilePhoto != "" {
		if after.ProfilePhoto == nil || *after.ProfilePhoto != *before.ProfilePhoto {
			paths = append(paths, *before.ProfilePhoto)
		}
	}
	return paths
}

func buildKitchenUpdateClauses(params UpdateParams) ([]string, []any) {
	setClauses := make([]string, 0, 11)
	args := make([]any, 0, 12)

	add := func(column string, value any) {
		args = append(args, value)
		setClauses = append(setClauses, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	addNumeric := func(column string, value *string) {
		args = append(args, value)
		setClauses = append(setClauses, fmt.Sprintf("%s = $%d::numeric", column, len(args)))
	}

	if params.UserID != nil {
		add("user_id", *params.UserID)
	}
	if params.Name != nil {
		add("name", *params.Name)
	}
	if params.Description.Set {
		add("description", params.Description.Value)
	}
	if params.Address != nil {
		add("address", *params.Address)
	}
	if params.City.Set {
		add("city", params.City.Value)
	}
	if params.State.Set {
		add("state", params.State.Value)
	}
	if params.Latitude.Set {
		addNumeric("latitude", params.Latitude.Value)
	}
	if params.Longitude.Set {
		addNumeric("longitude", params.Longitude.Value)
	}
	if params.CoverPhoto.Set {
		add("cover_photo", params.CoverPhoto.Value)
	}
	if params.ProfilePhoto.Set {
		add("profile_photo", params.ProfilePhoto.Value)
	}
	if params.IsActive != nil {
		add("is_active", *params.IsActive)
	}
	if params.MarkProfileCompleted {
		setClauses = append(setClauses, "profile_completed_at = COALESCE(profile_completed_at, NOW())")
	}
	if params.BankName.Set {
		add("bank_name", params.BankName.Value)
	}
	if params.BankAccountName.Set {
		add("bank_account_name", params.BankAccountName.Value)
	}
	if params.BankAccountNumber.Set {
		add("bank_account_number", params.BankAccountNumber.Value)
	}
	if params.MarkPayoutCompleted {
		setClauses = append(setClauses, "payout_completed_at = COALESCE(payout_completed_at, NOW())")
	}

	return setClauses, args
}

func likePattern(search string) string {
	return "%" + likeEscaper.Replace(search) + "%"
}

func kitchenOrderByClause(field, direction string) string {
	col, ok := kitchenSortColumns[strings.ToLower(strings.TrimSpace(field))]
	if !ok {
		return "k.id DESC"
	}

	var dir string
	switch strings.ToLower(strings.TrimSpace(direction)) {
	case "asc":
		dir = "ASC"
	case "desc":
		dir = "DESC"
	default:
		return "k.id DESC"
	}

	if col == "k.id" {
		return "k.id " + dir
	}

	return col + " " + dir + ", k.id DESC"
}

func scanKitchen(row pgx.Row) (*Kitchen, error) {
	var k Kitchen
	err := row.Scan(
		&k.ID, &k.UserID, &k.Name, &k.Slug, &k.Description, &k.Address, &k.City, &k.State,
		&k.Latitude, &k.Longitude, &k.CoverPhoto, &k.ProfilePhoto, &k.IsActive,
		&k.ProfileCompletedAt, &k.BankName, &k.BankAccountName, &k.BankAccountNumber,
		&k.PayoutCompletedAt, &k.IsBusinessRegistered, &k.BusinessVerificationStatus,
		&k.BusinessVerificationCompletedAt, &k.BusinessVerifiedAt, &k.CreatedAt, &k.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &k, nil
}

func scanKitchenWithUser(row pgx.Row) (*Kitchen, error) {
	var (
		k Kitchen
		u user.User
	)
	err := row.Scan(
		&k.ID, &k.UserID, &k.Name, &k.Slug, &k.Description, &k.Address, &k.City, &k.State,
		&k.Latitude, &k.Longitude, &k.CoverPhoto, &k.ProfilePhoto, &k.IsActive,
		&k.ProfileCompletedAt, &k.BankName, &k.BankAccountName, &k.BankAccountNumber,
		&k.PayoutCompletedAt, &k.IsBusinessRegistered, &k.BusinessVerificationStatus,
		&k.BusinessVerificationCompletedAt, &k.BusinessVerifiedAt, &k.CreatedAt, &k.UpdatedAt,
		&u.ID, &u.Name, &u.Email, &u.Phone, &u.EmailVerifiedAt, &u.Role, &u.Status,
		&u.DeliveryStatus, &u.OnboardingComplete, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	k.User = &u
	return &k, nil
}

func scanAudit(row pgx.Row) (Audit, error) {
	var (
		a         Audit
		oldRaw    *string
		newRaw    *string
		uID       *int64
		uName     *string
		uEmail    *string
		uPhone    *string
		uVerified *time.Time
		uRole     *user.Role
		uStatus   *user.Status
		uDelivery *string
		uOnboard  *bool
		uCreated  *time.Time
		uUpdated  *time.Time
	)

	err := row.Scan(
		&a.ID, &a.UserType, &a.UserID, &a.Event, &a.AuditableType, &a.AuditableID,
		&oldRaw, &newRaw, &a.URL, &a.IPAddress, &a.UserAgent, &a.Tags,
		&a.CreatedAt, &a.UpdatedAt,
		&uID, &uName, &uEmail, &uPhone, &uVerified, &uRole, &uStatus,
		&uDelivery, &uOnboard, &uCreated, &uUpdated,
	)
	if err != nil {
		return Audit{}, err
	}

	a.OldValues = parseAuditJSON(oldRaw)
	a.NewValues = parseAuditJSON(newRaw)

	if uID != nil && uName != nil && uEmail != nil && uRole != nil && uStatus != nil && uOnboard != nil && uCreated != nil && uUpdated != nil {
		a.User = &user.User{
			ID:                 *uID,
			Name:               *uName,
			Email:              *uEmail,
			Phone:              uPhone,
			EmailVerifiedAt:    uVerified,
			Role:               *uRole,
			Status:             *uStatus,
			DeliveryStatus:     uDelivery,
			OnboardingComplete: *uOnboard,
			CreatedAt:          *uCreated,
			UpdatedAt:          *uUpdated,
		}
	}

	return a, nil
}

func parseAuditJSON(raw *string) map[string]any {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(*raw), &out); err != nil || out == nil {
		return map[string]any{}
	}
	return out
}
