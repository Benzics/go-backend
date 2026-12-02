package customer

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

const addressColumns = `id, user_id, label, contact_name, contact_phone, address, city, state,
	postal_code, latitude::text, longitude::text, is_default, created_at, updated_at`

const searchCondition = `(name ILIKE $2 ESCAPE '\' OR email ILIKE $2 ESCAPE '\' OR phone ILIKE $2 ESCAPE '\')`

var customerSortColumns = map[string]string{
	"id":         "id",
	"name":       "name",
	"email":      "email",
	"phone":      "phone",
	"role":       "role",
	"status":     "status",
	"created_at": "created_at",
	"updated_at": "updated_at",
}

var orderSortColumns = map[string]string{
	"order_placed_at": "o.order_placed_at",
	"total_amount":    "o.total_amount",
	"status":          "o.status",
	"order_number":    "o.order_number",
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
	args := []any{user.RoleCustomer}
	if search != "" {
		where += ` AND ` + searchCondition
		args = append(args, likePattern(search))
	}

	var total int64
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM users`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count customers: %w", err)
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
		customerOrderByClause(params.SortField, params.SortDirection),
		limitPlaceholder,
		offsetPlaceholder,
	)
	args = append(args, perPage, offset)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list customers: %w", err)
	}
	defer rows.Close()

	customers := make([]*user.User, 0, perPage)
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan customer: %w", err)
		}
		customers = append(customers, u)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list customers rows: %w", err)
	}

	return customers, total, nil
}

func (r *Repository) FindByID(ctx context.Context, id int64) (*user.User, error) {
	u, err := scanUser(r.db.QueryRow(ctx, `SELECT `+userColumns+` FROM users WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find customer: %w", err)
	}
	if u.Role != user.RoleCustomer {
		return nil, ErrNotCustomer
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
		user.StatusActive, id, user.RoleCustomer,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("activate customer: %w", err)
	}

	return u, nil
}

func (r *Repository) Deactivate(ctx context.Context, id int64) (*user.User, error) {
	if _, err := r.FindByID(ctx, id); err != nil {
		return nil, err
	}

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin deactivate customer tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	u, err := scanUser(tx.QueryRow(ctx, `
		UPDATE users
		SET status = $1, updated_at = NOW()
		WHERE id = $2 AND role = $3
		RETURNING `+userColumns,
		user.StatusInactive, id, user.RoleCustomer,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("deactivate customer: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`DELETE FROM personal_access_tokens WHERE tokenable_type = $1 AND tokenable_id = $2`,
		user.ModelType, id,
	); err != nil {
		return nil, fmt.Errorf("revoke customer tokens: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit deactivate customer tx: %w", err)
	}

	return u, nil
}

type OrderListParams struct {
	SortField     string
	SortDirection string
	Page          int
	PerPage       int
}

func (r *Repository) ListOrders(ctx context.Context, customerID int64, params OrderListParams) ([]*Order, int64, error) {
	if _, err := r.FindByID(ctx, customerID); err != nil {
		return nil, 0, err
	}

	page := max(params.Page, 1)
	perPage := max(params.PerPage, 1)

	var total int64
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM orders WHERE customer_id = $1`, customerID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count customer orders: %w", err)
	}

	offset := int64(page-1) * int64(perPage)
	if total == 0 || offset >= total {
		return []*Order{}, total, nil
	}

	query := fmt.Sprintf(`
		SELECT
			o.id, o.order_number, o.status, o.customer_id, o.kitchen_id, o.rider_id,
			o.subtotal::text, o.total_amount::text, o.order_placed_at, o.delivered_at,
			o.is_scheduled, o.is_urgent, o.tracking_code, o.special_instructions, o.admin_notes,
			o.created_at, o.updated_at,
			k.id, k.user_id, k.name, k.slug,
			u.id, u.name, u.email
		FROM orders o
		LEFT JOIN kitchens k ON k.id = o.kitchen_id
		LEFT JOIN users u ON u.id = o.rider_id
		WHERE o.customer_id = $1
		ORDER BY %s
		LIMIT $2 OFFSET $3`,
		orderOrderByClause(params.SortField, params.SortDirection),
	)

	rows, err := r.db.Query(ctx, query, customerID, perPage, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list customer orders: %w", err)
	}
	defer rows.Close()

	orders := make([]*Order, 0, perPage)
	orderIDs := make([]int64, 0, perPage)
	orderByID := make(map[int64]*Order, perPage)

	for rows.Next() {
		var (
			o Order

			kID     *int64
			kUserID *int64
			kName   *string
			kSlug   *string

			rID    *int64
			rName  *string
			rEmail *string
		)
		if err := rows.Scan(
			&o.ID, &o.OrderNumber, &o.Status, &o.CustomerID, &o.KitchenID, &o.RiderID,
			&o.Subtotal, &o.TotalAmount, &o.OrderPlacedAt, &o.DeliveredAt,
			&o.IsScheduled, &o.IsUrgent, &o.TrackingCode, &o.SpecialInstructions, &o.AdminNotes,
			&o.CreatedAt, &o.UpdatedAt,
			&kID, &kUserID, &kName, &kSlug,
			&rID, &rName, &rEmail,
		); err != nil {
			return nil, 0, fmt.Errorf("scan customer order: %w", err)
		}

		if kID != nil && kUserID != nil && kName != nil {
			o.Kitchen = &OrderKitchen{
				ID:     *kID,
				UserID: *kUserID,
				Name:   *kName,
				Slug:   kSlug,
			}
		}
		if rID != nil && rName != nil && rEmail != nil {
			o.Rider = &OrderRider{
				ID:    *rID,
				Name:  *rName,
				Email: *rEmail,
			}
		}
		o.OrderItems = []OrderItem{}

		orderPtr := &o
		orders = append(orders, orderPtr)
		orderIDs = append(orderIDs, orderPtr.ID)
		orderByID[orderPtr.ID] = orderPtr
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list customer orders rows: %w", err)
	}

	if err := r.loadOrderItems(ctx, orderIDs, orderByID); err != nil {
		return nil, 0, err
	}
	if err := r.loadOrderDeliveryInfos(ctx, orderIDs, orderByID); err != nil {
		return nil, 0, err
	}
	if err := r.loadOrderPaymentInfos(ctx, orderIDs, orderByID); err != nil {
		return nil, 0, err
	}

	return orders, total, nil
}

func (r *Repository) loadOrderItems(ctx context.Context, orderIDs []int64, orderByID map[int64]*Order) error {
	rows, err := r.db.Query(ctx, `
		SELECT
			oi.id, oi.order_id, oi.product_id, oi.product_name, oi.product_description,
			oi.unit_price::text, oi.quantity, oi.total_price::text, oi.special_instructions,
			oi.created_at, oi.updated_at,
			p.id, p.name, p.price::text
		FROM order_items oi
		LEFT JOIN products p ON p.id = oi.product_id
		WHERE oi.order_id = ANY($1)
		ORDER BY oi.id ASC`,
		orderIDs,
	)
	if err != nil {
		return fmt.Errorf("load order items: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			item   OrderItem
			pID    *int64
			pName  *string
			pPrice *string
		)
		if err := rows.Scan(
			&item.ID, &item.OrderID, &item.ProductID, &item.ProductName, &item.ProductDescription,
			&item.UnitPrice, &item.Quantity, &item.TotalPrice, &item.SpecialInstructions,
			&item.CreatedAt, &item.UpdatedAt,
			&pID, &pName, &pPrice,
		); err != nil {
			return fmt.Errorf("scan order item: %w", err)
		}
		if pID != nil && pName != nil && pPrice != nil {
			item.Product = &OrderProduct{
				ID:    *pID,
				Name:  *pName,
				Price: *pPrice,
			}
		}
		if o, ok := orderByID[item.OrderID]; ok {
			o.OrderItems = append(o.OrderItems, item)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("load order items rows: %w", err)
	}

	return nil
}

func (r *Repository) loadOrderDeliveryInfos(ctx context.Context, orderIDs []int64, orderByID map[int64]*Order) error {
	rows, err := r.db.Query(ctx, `
		SELECT
			id, order_id, user_address_id, customer_name, customer_email, customer_phone,
			delivery_address, delivery_city, delivery_state, delivery_postal_code,
			delivery_latitude::text, delivery_longitude::text, delivery_instructions,
			scheduled_for, is_urgent, rider_name, rider_phone, created_at, updated_at
		FROM order_delivery_infos
		WHERE order_id = ANY($1)
		ORDER BY id ASC`,
		orderIDs,
	)
	if err != nil {
		return fmt.Errorf("load order delivery infos: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var info OrderDeliveryInfo
		if err := rows.Scan(
			&info.ID, &info.OrderID, &info.UserAddressID, &info.CustomerName, &info.CustomerEmail, &info.CustomerPhone,
			&info.DeliveryAddress, &info.DeliveryCity, &info.DeliveryState, &info.DeliveryPostalCode,
			&info.DeliveryLatitude, &info.DeliveryLongitude, &info.DeliveryInstructions,
			&info.ScheduledFor, &info.IsUrgent, &info.RiderName, &info.RiderPhone, &info.CreatedAt, &info.UpdatedAt,
		); err != nil {
			return fmt.Errorf("scan order delivery info: %w", err)
		}
		if o, ok := orderByID[info.OrderID]; ok && o.DeliveryInfo == nil {
			infoCopy := info
			o.DeliveryInfo = &infoCopy
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("load order delivery infos rows: %w", err)
	}

	return nil
}

func (r *Repository) loadOrderPaymentInfos(ctx context.Context, orderIDs []int64, orderByID map[int64]*Order) error {
	rows, err := r.db.Query(ctx, `
		SELECT
			id, order_id, payment_method, payment_status, payment_reference, paid_at,
			delivery_fee::text, service_fee::text, tax_amount::text, discount_amount::text,
			discount_code, refund_amount::text, refunded_at, refund_reason, created_at, updated_at
		FROM order_payment_infos
		WHERE order_id = ANY($1)
		ORDER BY id ASC`,
		orderIDs,
	)
	if err != nil {
		return fmt.Errorf("load order payment infos: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var info OrderPaymentInfo
		if err := rows.Scan(
			&info.ID, &info.OrderID, &info.PaymentMethod, &info.PaymentStatus, &info.PaymentReference, &info.PaidAt,
			&info.DeliveryFee, &info.ServiceFee, &info.TaxAmount, &info.DiscountAmount,
			&info.DiscountCode, &info.RefundAmount, &info.RefundedAt, &info.RefundReason, &info.CreatedAt, &info.UpdatedAt,
		); err != nil {
			return fmt.Errorf("scan order payment info: %w", err)
		}
		if o, ok := orderByID[info.OrderID]; ok && o.PaymentInfo == nil {
			infoCopy := info
			o.PaymentInfo = &infoCopy
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("load order payment infos rows: %w", err)
	}

	return nil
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

func likePattern(search string) string {
	return "%" + likeEscaper.Replace(search) + "%"
}

func customerOrderByClause(field, direction string) string {
	col, ok := customerSortColumns[strings.ToLower(strings.TrimSpace(field))]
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

func orderOrderByClause(field, direction string) string {
	col, ok := orderSortColumns[strings.ToLower(strings.TrimSpace(field))]
	if !ok {
		return "o.order_placed_at DESC, o.id DESC"
	}

	var dir string
	switch strings.ToLower(strings.TrimSpace(direction)) {
	case "asc":
		dir = "ASC"
	case "desc", "":
		dir = "DESC"
	default:
		return "o.order_placed_at DESC, o.id DESC"
	}

	return col + " " + dir + ", o.id DESC"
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
