package customer

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

const addressColumns = `id, user_id, label, contact_name, contact_phone, address, city, state,
	postal_code, latitude::text, longitude::text, is_default, created_at, updated_at`

type CreateAddressParams struct {
	Label        *string
	ContactName  *string
	ContactPhone *string
	Address      string
	City         string
	State        string
	PostalCode   *string
	Latitude     *string
	Longitude    *string
	IsDefault    bool
}

// NullableField distinguishes an omitted field from one explicitly set to NULL or a value.
type NullableField[T any] struct {
	Set   bool
	Value *T
}

type UpdateAddressParams struct {
	Label        NullableField[string]
	ContactName  NullableField[string]
	ContactPhone NullableField[string]
	Address      *string
	City         *string
	State        *string
	PostalCode   NullableField[string]
	Latitude     NullableField[string]
	Longitude    NullableField[string]
	IsDefault    *bool
}

func (r *Repository) ListAddresses(ctx context.Context, customerID int64) ([]*Address, error) {
	if _, err := r.FindByID(ctx, customerID); err != nil {
		return nil, err
	}

	rows, err := r.db.Query(ctx, `
		SELECT `+addressColumns+`
		FROM user_addresses
		WHERE user_id = $1
		ORDER BY is_default DESC, created_at DESC, id DESC`,
		customerID,
	)
	if err != nil {
		return nil, fmt.Errorf("list customer addresses: %w", err)
	}
	defer rows.Close()

	addresses := []*Address{}
	for rows.Next() {
		a, err := scanAddress(rows)
		if err != nil {
			return nil, fmt.Errorf("scan customer address: %w", err)
		}
		addresses = append(addresses, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list customer addresses rows: %w", err)
	}

	return addresses, nil
}

func (r *Repository) CreateAddress(ctx context.Context, customerID int64, params CreateAddressParams) (*Address, error) {
	if _, err := r.FindByID(ctx, customerID); err != nil {
		return nil, err
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin create address tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if params.IsDefault {
		if _, err := tx.Exec(ctx,
			`UPDATE user_addresses SET is_default = FALSE, updated_at = NOW() WHERE user_id = $1 AND is_default = TRUE`,
			customerID,
		); err != nil {
			return nil, fmt.Errorf("clear previous default address: %w", err)
		}
	}

	a, err := scanAddress(tx.QueryRow(ctx, `
		INSERT INTO user_addresses (
			user_id, label, contact_name, contact_phone, address, city, state,
			postal_code, latitude, longitude, is_default
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::numeric, $10::numeric, $11)
		RETURNING `+addressColumns,
		customerID, params.Label, params.ContactName, params.ContactPhone,
		params.Address, params.City, params.State, params.PostalCode,
		params.Latitude, params.Longitude, params.IsDefault,
	))
	if err != nil {
		return nil, fmt.Errorf("create customer address: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit create address tx: %w", err)
	}

	return a, nil
}

func (r *Repository) UpdateAddress(ctx context.Context, customerID, addressID int64, params UpdateAddressParams) (*Address, error) {
	if _, err := r.FindByID(ctx, customerID); err != nil {
		return nil, err
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin update address tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	existing, err := scanAddress(tx.QueryRow(ctx,
		`SELECT `+addressColumns+` FROM user_addresses WHERE id = $1 AND user_id = $2`,
		addressID, customerID,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrAddressNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find customer address: %w", err)
	}

	setClauses, args := buildAddressUpdateClauses(params)
	if len(setClauses) == 0 {
		return existing, nil
	}

	// Mirrors UserAddress::booted() saving hook: when saving a default address, unset all others for the user.
	effectiveDefault := existing.IsDefault
	if params.IsDefault != nil {
		effectiveDefault = *params.IsDefault
	}
	if effectiveDefault {
		if _, err := tx.Exec(ctx,
			`UPDATE user_addresses SET is_default = FALSE, updated_at = NOW() WHERE user_id = $1 AND id <> $2 AND is_default = TRUE`,
			customerID, addressID,
		); err != nil {
			return nil, fmt.Errorf("clear previous default address: %w", err)
		}
	}

	setClauses = append(setClauses, "updated_at = NOW()")
	args = append(args, addressID, customerID)
	idPlaceholder := len(args) - 1
	userPlaceholder := len(args)

	query := fmt.Sprintf(
		`UPDATE user_addresses SET %s WHERE id = $%d AND user_id = $%d RETURNING %s`,
		strings.Join(setClauses, ", "),
		idPlaceholder,
		userPlaceholder,
		addressColumns,
	)

	updated, err := scanAddress(tx.QueryRow(ctx, query, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrAddressNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("update customer address: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit update address tx: %w", err)
	}

	return updated, nil
}

func (r *Repository) DeleteAddress(ctx context.Context, customerID, addressID int64) error {
	if _, err := r.FindByID(ctx, customerID); err != nil {
		return err
	}

	tag, err := r.db.Exec(ctx, `DELETE FROM user_addresses WHERE id = $1 AND user_id = $2`, addressID, customerID)
	if err != nil {
		return fmt.Errorf("delete customer address: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrAddressNotFound
	}

	return nil
}

func buildAddressUpdateClauses(params UpdateAddressParams) ([]string, []any) {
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

	if params.Label.Set {
		add("label", params.Label.Value)
	}
	if params.ContactName.Set {
		add("contact_name", params.ContactName.Value)
	}
	if params.ContactPhone.Set {
		add("contact_phone", params.ContactPhone.Value)
	}
	if params.Address != nil {
		add("address", *params.Address)
	}
	if params.City != nil {
		add("city", *params.City)
	}
	if params.State != nil {
		add("state", *params.State)
	}
	if params.PostalCode.Set {
		add("postal_code", params.PostalCode.Value)
	}
	if params.Latitude.Set {
		addNumeric("latitude", params.Latitude.Value)
	}
	if params.Longitude.Set {
		addNumeric("longitude", params.Longitude.Value)
	}
	if params.IsDefault != nil {
		add("is_default", *params.IsDefault)
	}

	return setClauses, args
}

func scanAddress(row pgx.Row) (*Address, error) {
	var a Address
	err := row.Scan(
		&a.ID, &a.UserID, &a.Label, &a.ContactName, &a.ContactPhone,
		&a.Address, &a.City, &a.State, &a.PostalCode, &a.Latitude, &a.Longitude,
		&a.IsDefault, &a.CreatedAt, &a.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}

	return &a, nil
}
