package transaction

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var sortColumns = map[string]string{
	"amount":       "t.amount",
	"net_amount":   "t.net_amount",
	"status":       "t.status",
	"type":         "t.type",
	"direction":    "t.direction",
	"initiated_at": "t.initiated_at",
	"processed_at": "t.processed_at",
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	return &Repository{db: db}
}

type ListParams struct {
	Search          string
	Status          string
	Type            string
	Direction       string
	PaymentProvider string
	PaymentMethod   string
	Currency        string
	CustomerID      *int64
	KitchenID       *int64
	RiderID         *int64
	ReferenceType   string
	ReferenceID     *int64
	DateFrom        string
	DateTo          string
	ProcessedFrom   string
	ProcessedTo     string
	MinAmount       string
	MaxAmount       string
	SortField       string
	SortDirection   string
	Page            int
	PerPage         int
}

const selectColumns = `
	t.id, t.uuid::text, t.reference_type, t.reference_id,
	t.customer_id, t.kitchen_id, t.rider_id,
	t.type, t.direction, t.status,
	t.payment_provider, t.payment_method, t.provider_reference, t.provider_payload,
	t.amount::text, t.fee_amount::text, t.tax_amount::text, t.tip_amount::text,
	t.discount_amount::text, t.net_amount::text, t.currency,
	t.initiated_at, t.processed_at, t.failed_at, t.failure_code, t.failure_reason,
	t.metadata, t.created_at, t.updated_at, t.deleted_at,
	c.id, c.name, c.email, c.phone,
	k.id, k.name, k.slug,
	r.id, r.name, r.email, r.phone`

const fromJoins = `
	FROM transactions t
	LEFT JOIN users c ON c.id = t.customer_id
	LEFT JOIN kitchens k ON k.id = t.kitchen_id
	LEFT JOIN users r ON r.id = t.rider_id`

// List returns paginated non-deleted transactions matching params along with the total count.
func (r *Repository) List(ctx context.Context, params ListParams) ([]*Transaction, int64, error) {
	page := max(params.Page, 1)
	perPage := max(params.PerPage, 1)

	where, args := buildFilterClause(params)

	countQuery := `SELECT COUNT(*)` + fromJoins + where

	var total int64
	if err := r.db.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count transactions: %w", err)
	}

	offset := int64(page-1) * int64(perPage)
	if total == 0 || offset >= total {
		return []*Transaction{}, total, nil
	}

	limitPlaceholder := len(args) + 1
	offsetPlaceholder := len(args) + 2

	query := fmt.Sprintf(`
		SELECT%s%s%s
		ORDER BY %s
		LIMIT $%d OFFSET $%d`,
		selectColumns,
		fromJoins,
		where,
		orderByClause(params.SortField, params.SortDirection),
		limitPlaceholder,
		offsetPlaceholder,
	)
	args = append(args, perPage, offset)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list transactions: %w", err)
	}
	defer rows.Close()

	transactions := make([]*Transaction, 0, perPage)
	for rows.Next() {
		tx, err := scanTransaction(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan transaction: %w", err)
		}
		transactions = append(transactions, tx)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list transactions rows: %w", err)
	}

	return transactions, total, nil
}

// FindByUUID returns a single non-deleted transaction by its UUID with related summaries.
func (r *Repository) FindByUUID(ctx context.Context, uuid string) (*Transaction, error) {
	uuid = strings.TrimSpace(uuid)
	if !IsValidUUID(uuid) {
		return nil, ErrNotFound
	}

	query := `SELECT` + selectColumns + fromJoins + `
		WHERE t.deleted_at IS NULL AND t.uuid = $1::uuid`

	tx, err := scanTransaction(r.db.QueryRow(ctx, query, uuid))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find transaction by uuid: %w", err)
	}

	return tx, nil
}

func buildFilterClause(params ListParams) (string, []any) {
	clauses := []string{"t.deleted_at IS NULL"}
	var args []any

	add := func(cond func(placeholder int) string, val any) {
		args = append(args, val)
		clauses = append(clauses, cond(len(args)))
	}

	if search := strings.TrimSpace(params.Search); search != "" {
		add(func(p int) string {
			return fmt.Sprintf(`(
				t.id::text ILIKE $%d ESCAPE '\'
				OR t.uuid::text ILIKE $%d ESCAPE '\'
				OR COALESCE(t.reference_type, '') ILIKE $%d ESCAPE '\'
				OR COALESCE(t.reference_id::text, '') ILIKE $%d ESCAPE '\'
				OR t.type ILIKE $%d ESCAPE '\'
				OR t.direction ILIKE $%d ESCAPE '\'
				OR t.status ILIKE $%d ESCAPE '\'
				OR COALESCE(t.payment_provider, '') ILIKE $%d ESCAPE '\'
				OR COALESCE(t.payment_method, '') ILIKE $%d ESCAPE '\'
				OR COALESCE(t.provider_reference, '') ILIKE $%d ESCAPE '\'
				OR t.currency ILIKE $%d ESCAPE '\'
				OR COALESCE(c.name, '') ILIKE $%d ESCAPE '\'
				OR COALESCE(c.email, '') ILIKE $%d ESCAPE '\'
				OR COALESCE(k.name, '') ILIKE $%d ESCAPE '\'
				OR COALESCE(r.name, '') ILIKE $%d ESCAPE '\'
			)`, p, p, p, p, p, p, p, p, p, p, p, p, p, p, p)
		}, likePattern(search))
	}

	if status := strings.TrimSpace(params.Status); status != "" {
		add(func(p int) string { return fmt.Sprintf("t.status = $%d", p) }, status)
	}
	if txType := strings.TrimSpace(params.Type); txType != "" {
		add(func(p int) string { return fmt.Sprintf("t.type = $%d", p) }, txType)
	}
	if direction := strings.TrimSpace(params.Direction); direction != "" {
		add(func(p int) string { return fmt.Sprintf("t.direction = $%d", p) }, direction)
	}
	if provider := strings.TrimSpace(params.PaymentProvider); provider != "" {
		add(func(p int) string { return fmt.Sprintf("t.payment_provider = $%d", p) }, provider)
	}
	if method := strings.TrimSpace(params.PaymentMethod); method != "" {
		add(func(p int) string { return fmt.Sprintf("t.payment_method = $%d", p) }, method)
	}
	if currency := strings.TrimSpace(params.Currency); currency != "" {
		add(func(p int) string { return fmt.Sprintf("t.currency = $%d", p) }, currency)
	}
	if params.CustomerID != nil {
		add(func(p int) string { return fmt.Sprintf("t.customer_id = $%d", p) }, *params.CustomerID)
	}
	if params.KitchenID != nil {
		add(func(p int) string { return fmt.Sprintf("t.kitchen_id = $%d", p) }, *params.KitchenID)
	}
	if params.RiderID != nil {
		add(func(p int) string { return fmt.Sprintf("t.rider_id = $%d", p) }, *params.RiderID)
	}
	if refType := strings.TrimSpace(params.ReferenceType); refType != "" {
		add(func(p int) string { return fmt.Sprintf("t.reference_type = $%d", p) }, refType)
	}
	if params.ReferenceID != nil {
		add(func(p int) string { return fmt.Sprintf("t.reference_id = $%d", p) }, *params.ReferenceID)
	}
	if dateFrom := strings.TrimSpace(params.DateFrom); dateFrom != "" {
		add(func(p int) string { return fmt.Sprintf("(t.initiated_at AT TIME ZONE 'UTC')::date >= $%d::date", p) }, dateFrom)
	}
	if dateTo := strings.TrimSpace(params.DateTo); dateTo != "" {
		add(func(p int) string { return fmt.Sprintf("(t.initiated_at AT TIME ZONE 'UTC')::date <= $%d::date", p) }, dateTo)
	}
	if processedFrom := strings.TrimSpace(params.ProcessedFrom); processedFrom != "" {
		add(func(p int) string { return fmt.Sprintf("(t.processed_at AT TIME ZONE 'UTC')::date >= $%d::date", p) }, processedFrom)
	}
	if processedTo := strings.TrimSpace(params.ProcessedTo); processedTo != "" {
		add(func(p int) string { return fmt.Sprintf("(t.processed_at AT TIME ZONE 'UTC')::date <= $%d::date", p) }, processedTo)
	}
	if minAmount := strings.TrimSpace(params.MinAmount); minAmount != "" {
		add(func(p int) string { return fmt.Sprintf("t.amount >= $%d::numeric", p) }, minAmount)
	}
	if maxAmount := strings.TrimSpace(params.MaxAmount); maxAmount != "" {
		add(func(p int) string { return fmt.Sprintf("t.amount <= $%d::numeric", p) }, maxAmount)
	}

	return " WHERE " + strings.Join(clauses, " AND "), args
}

func orderByClause(field, direction string) string {
	col, ok := sortColumns[strings.ToLower(strings.TrimSpace(field))]
	if !ok {
		col = "t.initiated_at"
	}

	dir := "DESC"
	if strings.EqualFold(strings.TrimSpace(direction), "asc") {
		dir = "ASC"
	}

	return col + " " + dir + ", t.id DESC"
}

func likePattern(search string) string {
	return "%" + likeEscaper.Replace(search) + "%"
}

func scanTransaction(row pgx.Row) (*Transaction, error) {
	var (
		tx              Transaction
		providerPayload []byte
		metadata        []byte

		cID    *int64
		cName  *string
		cEmail *string
		cPhone *string

		kID   *int64
		kName *string
		kSlug *string

		rID    *int64
		rName  *string
		rEmail *string
		rPhone *string
	)

	if err := row.Scan(
		&tx.ID, &tx.UUID, &tx.ReferenceType, &tx.ReferenceID,
		&tx.CustomerID, &tx.KitchenID, &tx.RiderID,
		&tx.Type, &tx.Direction, &tx.Status,
		&tx.PaymentProvider, &tx.PaymentMethod, &tx.ProviderReference, &providerPayload,
		&tx.Amount, &tx.FeeAmount, &tx.TaxAmount, &tx.TipAmount,
		&tx.DiscountAmount, &tx.NetAmount, &tx.Currency,
		&tx.InitiatedAt, &tx.ProcessedAt, &tx.FailedAt, &tx.FailureCode, &tx.FailureReason,
		&metadata, &tx.CreatedAt, &tx.UpdatedAt, &tx.DeletedAt,
		&cID, &cName, &cEmail, &cPhone,
		&kID, &kName, &kSlug,
		&rID, &rName, &rEmail, &rPhone,
	); err != nil {
		return nil, err
	}

	if len(providerPayload) > 0 {
		tx.ProviderPayload = json.RawMessage(providerPayload)
	}
	if len(metadata) > 0 {
		tx.Metadata = json.RawMessage(metadata)
	}

	if cID != nil && cName != nil && cEmail != nil {
		tx.Customer = &CustomerSummary{
			ID:    *cID,
			Name:  *cName,
			Email: *cEmail,
			Phone: cPhone,
		}
	}
	if kID != nil && kName != nil {
		tx.Kitchen = &KitchenSummary{
			ID:   *kID,
			Name: *kName,
			Slug: kSlug,
		}
	}
	if rID != nil && rName != nil && rEmail != nil {
		tx.Rider = &RiderSummary{
			ID:    *rID,
			Name:  *rName,
			Email: *rEmail,
			Phone: rPhone,
		}
	}

	return &tx, nil
}
