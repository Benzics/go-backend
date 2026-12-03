package order

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/munchdash/go-backend/internal/user"
)

var sortColumns = map[string]string{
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
	Search         string
	Status         string
	KitchenID      *int64
	CustomerID     *int64
	RiderID        *int64
	DateFrom       string
	DateTo         string
	IsUrgent       *bool
	IsScheduled    *bool
	SortField      string
	SortDirection  string
	Page           int
	PerPage        int
	IncludeRatings bool
}

func (r *Repository) List(ctx context.Context, params ListParams) ([]*Order, int64, error) {
	page := max(params.Page, 1)
	perPage := max(params.PerPage, 1)

	where, args := buildFilterClause(params)

	countQuery := `
		SELECT COUNT(*)
		FROM orders o
		LEFT JOIN users c ON c.id = o.customer_id
		LEFT JOIN kitchens k ON k.id = o.kitchen_id
		LEFT JOIN users r ON r.id = o.rider_id` + where

	var total int64
	if err := r.db.QueryRow(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count orders: %w", err)
	}

	offset := int64(page-1) * int64(perPage)
	if total == 0 || offset >= total {
		return []*Order{}, total, nil
	}

	limitPlaceholder := len(args) + 1
	offsetPlaceholder := len(args) + 2

	query := fmt.Sprintf(`
		SELECT
			o.id, o.order_number, o.status, o.customer_id, o.kitchen_id, o.rider_id,
			o.subtotal::text, o.total_amount::text, o.order_placed_at, o.delivered_at,
			o.is_scheduled, o.is_urgent, o.tracking_code, o.special_instructions, o.admin_notes,
			o.created_at, o.updated_at,
			c.id, c.name, c.email,
			k.id, k.user_id, k.name, k.slug,
			r.id, r.name, r.email
		FROM orders o
		LEFT JOIN users c ON c.id = o.customer_id
		LEFT JOIN kitchens k ON k.id = o.kitchen_id
		LEFT JOIN users r ON r.id = o.rider_id%s
		ORDER BY %s
		LIMIT $%d OFFSET $%d`,
		where,
		orderByClause(params.SortField, params.SortDirection),
		limitPlaceholder,
		offsetPlaceholder,
	)
	args = append(args, perPage, offset)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list orders: %w", err)
	}
	defer rows.Close()

	orders := make([]*Order, 0, perPage)
	orderIDs := make([]int64, 0, perPage)
	orderByID := make(map[int64]*Order, perPage)

	for rows.Next() {
		o, err := scanOrderSummary(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan order: %w", err)
		}
		if params.IncludeRatings {
			empty := []Rating{}
			o.Ratings = &empty
		}

		orders = append(orders, o)
		orderIDs = append(orderIDs, o.ID)
		orderByID[o.ID] = o
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list orders rows: %w", err)
	}

	if err := r.loadRelations(ctx, orderIDs, orderByID, false, params.IncludeRatings, false); err != nil {
		return nil, 0, err
	}

	return orders, total, nil
}

// FindByID loads a single order with full detail relations for GET /api/admin/orders/{id}.
func (r *Repository) FindByID(ctx context.Context, id int64) (*Order, error) {
	row := r.db.QueryRow(ctx, `
		SELECT
			o.id, o.order_number, o.status, o.customer_id, o.kitchen_id, o.rider_id,
			o.subtotal::text, o.total_amount::text, o.order_placed_at, o.delivered_at,
			o.is_scheduled, o.is_urgent, o.tracking_code, o.special_instructions, o.admin_notes,
			o.created_at, o.updated_at,
			c.id, c.name, c.email, c.phone,
			k.id, k.user_id, k.name, k.slug, k.address, k.city, k.state,
			r.id, r.name, r.email, r.phone
		FROM orders o
		LEFT JOIN users c ON c.id = o.customer_id
		LEFT JOIN kitchens k ON k.id = o.kitchen_id
		LEFT JOIN users r ON r.id = o.rider_id
		WHERE o.id = $1`,
		id,
	)

	o, err := scanOrderDetail(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find order by id: %w", err)
	}

	empty := []Rating{}
	o.Ratings = &empty

	orderByID := map[int64]*Order{o.ID: o}
	if err := r.loadRelations(ctx, []int64{o.ID}, orderByID, true, true, true); err != nil {
		return nil, err
	}

	return o, nil
}

// UpdateStatus validates the state transition, updates the order status, records an audit entry,
// and returns the refreshed order with list-level relations alongside the previous status.
func (r *Repository) UpdateStatus(ctx context.Context, id int64, newStatus Status, notes *string, audit AuditMetadata) (*Order, Status, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("begin update order status tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var oldStatus Status
	err = tx.QueryRow(ctx, `SELECT status FROM orders WHERE id = $1 FOR UPDATE`, id).Scan(&oldStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNotFound
	}
	if err != nil {
		return nil, "", fmt.Errorf("lock order for status update: %w", err)
	}

	if !CanTransition(oldStatus, newStatus) {
		return nil, "", &TransitionError{From: oldStatus, To: newStatus}
	}

	if _, err := tx.Exec(ctx, `UPDATE orders SET status = $1, updated_at = NOW() WHERE id = $2`, newStatus, id); err != nil {
		return nil, "", fmt.Errorf("update order status: %w", err)
	}

	newAuditValues := map[string]any{"status": string(newStatus)}
	if notes != nil && strings.TrimSpace(*notes) != "" {
		newAuditValues["notes"] = strings.TrimSpace(*notes)
	}

	if err := insertAudit(ctx, tx, "updated", id, map[string]any{"status": string(oldStatus)}, newAuditValues, audit); err != nil {
		return nil, "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, "", fmt.Errorf("commit update order status tx: %w", err)
	}

	updated, err := r.findByIDSummary(ctx, id)
	if err != nil {
		return nil, "", err
	}

	return updated, oldStatus, nil
}

// AssignRider assigns a rider (or the kitchen owner for self-delivery) to the order, or
// unassigns the current rider when riderID is nil. Delivery info rider fields are synced.
func (r *Repository) AssignRider(ctx context.Context, id int64, riderID *int64, audit AuditMetadata) (*Order, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin assign rider tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		oldRiderID    *int64
		kitchenUserID *int64
		kitchenName   *string
	)
	err = tx.QueryRow(ctx, `
		SELECT o.rider_id, k.user_id, k.name
		FROM orders o
		LEFT JOIN kitchens k ON k.id = o.kitchen_id
		WHERE o.id = $1
		FOR UPDATE OF o`,
		id,
	).Scan(&oldRiderID, &kitchenUserID, &kitchenName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock order for rider assignment: %w", err)
	}

	if riderID == nil {
		if _, err := tx.Exec(ctx, `UPDATE orders SET rider_id = NULL, updated_at = NOW() WHERE id = $1`, id); err != nil {
			return nil, fmt.Errorf("unassign order rider: %w", err)
		}
		if _, err := tx.Exec(ctx, `
			UPDATE order_delivery_infos
			SET rider_name = NULL, rider_phone = NULL, updated_at = NOW()
			WHERE order_id = $1`,
			id,
		); err != nil {
			return nil, fmt.Errorf("clear delivery info rider: %w", err)
		}
	} else {
		var (
			uID    int64
			uName  string
			uPhone *string
			uRole  user.Role
		)
		err = tx.QueryRow(ctx, `SELECT id, name, phone, role FROM users WHERE id = $1`, *riderID).Scan(&uID, &uName, &uPhone, &uRole)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrRiderNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("find rider user: %w", err)
		}

		isKitchenOwner := kitchenUserID != nil && *kitchenUserID == uID
		if uRole != user.RoleRider && !isKitchenOwner {
			return nil, ErrUserNotRider
		}

		if _, err := tx.Exec(ctx, `UPDATE orders SET rider_id = $1, updated_at = NOW() WHERE id = $2`, uID, id); err != nil {
			return nil, fmt.Errorf("assign order rider: %w", err)
		}

		riderName := uName
		if isKitchenOwner && kitchenName != nil {
			riderName = *kitchenName
		}

		if _, err := tx.Exec(ctx, `
			UPDATE order_delivery_infos
			SET rider_name = $1, rider_phone = $2, updated_at = NOW()
			WHERE order_id = $3`,
			riderName, uPhone, id,
		); err != nil {
			return nil, fmt.Errorf("update delivery info rider: %w", err)
		}
	}

	if !int64PtrEqual(oldRiderID, riderID) {
		if err := insertAudit(
			ctx,
			tx,
			"updated",
			id,
			map[string]any{"rider_id": derefInt64OrNil(oldRiderID)},
			map[string]any{"rider_id": derefInt64OrNil(riderID)},
			audit,
		); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit assign rider tx: %w", err)
	}

	return r.findByIDSummary(ctx, id)
}

func (r *Repository) Statistics(ctx context.Context) (*Statistics, error) {
	var stats Statistics
	err := r.db.QueryRow(ctx, `
		SELECT
			COUNT(*) AS total_orders,
			COUNT(*) FILTER (WHERE status = 'pending') AS pending_orders,
			COUNT(*) FILTER (WHERE status = 'confirmed') AS confirmed_orders,
			COUNT(*) FILTER (WHERE status = 'preparing') AS preparing_orders,
			COUNT(*) FILTER (WHERE status = 'ready') AS ready_orders,
			COUNT(*) FILTER (WHERE status = 'out_for_delivery') AS out_for_delivery_orders,
			COUNT(*) FILTER (WHERE status = 'delivered') AS delivered_orders,
			COUNT(*) FILTER (WHERE status = 'cancelled') AS cancelled_orders,
			COUNT(*) FILTER (WHERE is_urgent = TRUE) AS urgent_orders,
			COUNT(*) FILTER (WHERE is_scheduled = TRUE) AS scheduled_orders,
			COALESCE(SUM(total_amount) FILTER (WHERE status = 'delivered'), 0)::numeric(14,2)::text AS total_revenue,
			COALESCE(ROUND(AVG(total_amount) FILTER (WHERE status = 'delivered'), 2), 0)::numeric(14,2)::text AS average_order_value
		FROM orders`,
	).Scan(
		&stats.TotalOrders,
		&stats.PendingOrders,
		&stats.ConfirmedOrders,
		&stats.PreparingOrders,
		&stats.ReadyOrders,
		&stats.OutForDeliveryOrders,
		&stats.DeliveredOrders,
		&stats.CancelledOrders,
		&stats.UrgentOrders,
		&stats.ScheduledOrders,
		&stats.TotalRevenue,
		&stats.AverageOrderValue,
	)
	if err != nil {
		return nil, fmt.Errorf("query order statistics: %w", err)
	}

	return &stats, nil
}

func (r *Repository) findByIDSummary(ctx context.Context, id int64) (*Order, error) {
	row := r.db.QueryRow(ctx, `
		SELECT
			o.id, o.order_number, o.status, o.customer_id, o.kitchen_id, o.rider_id,
			o.subtotal::text, o.total_amount::text, o.order_placed_at, o.delivered_at,
			o.is_scheduled, o.is_urgent, o.tracking_code, o.special_instructions, o.admin_notes,
			o.created_at, o.updated_at,
			c.id, c.name, c.email,
			k.id, k.user_id, k.name, k.slug,
			r.id, r.name, r.email
		FROM orders o
		LEFT JOIN users c ON c.id = o.customer_id
		LEFT JOIN kitchens k ON k.id = o.kitchen_id
		LEFT JOIN users r ON r.id = o.rider_id
		WHERE o.id = $1`,
		id,
	)

	o, err := scanOrderSummary(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find order summary by id: %w", err)
	}

	empty := []Rating{}
	o.Ratings = &empty

	orderByID := map[int64]*Order{o.ID: o}
	if err := r.loadRelations(ctx, []int64{o.ID}, orderByID, false, true, false); err != nil {
		return nil, err
	}

	return o, nil
}

func (r *Repository) loadRelations(
	ctx context.Context,
	orderIDs []int64,
	orderByID map[int64]*Order,
	includeProductImages bool,
	includeRatings bool,
	includeRatedBy bool,
) error {
	if err := r.loadOrderItems(ctx, orderIDs, orderByID, includeProductImages); err != nil {
		return err
	}
	if err := r.loadOrderDeliveryInfos(ctx, orderIDs, orderByID); err != nil {
		return err
	}
	if err := r.loadOrderPaymentInfos(ctx, orderIDs, orderByID); err != nil {
		return err
	}
	if includeRatings {
		if err := r.loadOrderRatings(ctx, orderIDs, orderByID, includeRatedBy); err != nil {
			return err
		}
	}
	return nil
}

func (r *Repository) loadOrderItems(ctx context.Context, orderIDs []int64, orderByID map[int64]*Order, includeImages bool) error {
	query := `
		SELECT
			oi.id, oi.order_id, oi.product_id, oi.product_name, oi.product_description,
			oi.unit_price::text, oi.quantity, oi.total_price::text, oi.special_instructions,
			oi.created_at, oi.updated_at,
			p.id, p.name, p.price::text
		FROM order_items oi
		LEFT JOIN products p ON p.id = oi.product_id
		WHERE oi.order_id = ANY($1)
		ORDER BY oi.id ASC`

	if includeImages {
		query = `
			SELECT
				oi.id, oi.order_id, oi.product_id, oi.product_name, oi.product_description,
				oi.unit_price::text, oi.quantity, oi.total_price::text, oi.special_instructions,
				oi.created_at, oi.updated_at,
				p.id, p.name, p.price::text, p.image_1_url, p.image_2_url, p.image_3_url
			FROM order_items oi
			LEFT JOIN products p ON p.id = oi.product_id
			WHERE oi.order_id = ANY($1)
			ORDER BY oi.id ASC`
	}

	rows, err := r.db.Query(ctx, query, orderIDs)
	if err != nil {
		return fmt.Errorf("load order items: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		item, err := scanOrderItem(rows, includeImages)
		if err != nil {
			return fmt.Errorf("scan order item: %w", err)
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
		var info DeliveryInfo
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
		var info PaymentInfo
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

func (r *Repository) loadOrderRatings(ctx context.Context, orderIDs []int64, orderByID map[int64]*Order, includeRatedBy bool) error {
	query := `
		SELECT
			rt.id, rt.order_id, rt.rating_type, rt.rating, rt.feedback, rt.rated_by,
			rt.created_at, rt.updated_at
		FROM order_ratings rt
		WHERE rt.order_id = ANY($1)
		ORDER BY rt.id ASC`

	if includeRatedBy {
		query = `
			SELECT
				rt.id, rt.order_id, rt.rating_type, rt.rating, rt.feedback, rt.rated_by,
				rt.created_at, rt.updated_at,
				u.id, u.name, u.phone
			FROM order_ratings rt
			LEFT JOIN users u ON u.id = rt.rated_by
			WHERE rt.order_id = ANY($1)
			ORDER BY rt.id ASC`
	}

	rows, err := r.db.Query(ctx, query, orderIDs)
	if err != nil {
		return fmt.Errorf("load order ratings: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		rating, err := scanOrderRating(rows, includeRatedBy)
		if err != nil {
			return fmt.Errorf("scan order rating: %w", err)
		}
		if o, ok := orderByID[rating.OrderID]; ok && o.Ratings != nil {
			*o.Ratings = append(*o.Ratings, rating)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("load order ratings rows: %w", err)
	}

	return nil
}

func buildFilterClause(params ListParams) (string, []any) {
	var (
		clauses []string
		args    []any
	)

	add := func(cond func(placeholder int) string, val any) {
		args = append(args, val)
		clauses = append(clauses, cond(len(args)))
	}

	if search := strings.TrimSpace(params.Search); search != "" {
		add(func(p int) string {
			return fmt.Sprintf(`(
				o.order_number ILIKE $%d ESCAPE '\'
				OR COALESCE(o.tracking_code, '') ILIKE $%d ESCAPE '\'
				OR o.status ILIKE $%d ESCAPE '\'
				OR COALESCE(c.name, '') ILIKE $%d ESCAPE '\'
				OR COALESCE(c.email, '') ILIKE $%d ESCAPE '\'
				OR COALESCE(k.name, '') ILIKE $%d ESCAPE '\'
				OR COALESCE(r.name, '') ILIKE $%d ESCAPE '\'
			)`, p, p, p, p, p, p, p)
		}, likePattern(search))
	}

	if status := strings.TrimSpace(params.Status); status != "" {
		add(func(p int) string { return fmt.Sprintf("o.status = $%d", p) }, status)
	}
	if params.KitchenID != nil {
		add(func(p int) string { return fmt.Sprintf("o.kitchen_id = $%d", p) }, *params.KitchenID)
	}
	if params.CustomerID != nil {
		add(func(p int) string { return fmt.Sprintf("o.customer_id = $%d", p) }, *params.CustomerID)
	}
	if params.RiderID != nil {
		add(func(p int) string { return fmt.Sprintf("o.rider_id = $%d", p) }, *params.RiderID)
	}
	if dateFrom := strings.TrimSpace(params.DateFrom); dateFrom != "" {
		add(func(p int) string { return fmt.Sprintf("(o.order_placed_at AT TIME ZONE 'UTC')::date >= $%d::date", p) }, dateFrom)
	}
	if dateTo := strings.TrimSpace(params.DateTo); dateTo != "" {
		add(func(p int) string { return fmt.Sprintf("(o.order_placed_at AT TIME ZONE 'UTC')::date <= $%d::date", p) }, dateTo)
	}
	if params.IsUrgent != nil {
		add(func(p int) string { return fmt.Sprintf("o.is_urgent = $%d", p) }, *params.IsUrgent)
	}
	if params.IsScheduled != nil {
		add(func(p int) string { return fmt.Sprintf("o.is_scheduled = $%d", p) }, *params.IsScheduled)
	}

	if len(clauses) == 0 {
		return "", nil
	}

	return " WHERE " + strings.Join(clauses, " AND "), args
}

func orderByClause(field, direction string) string {
	col, ok := sortColumns[strings.ToLower(strings.TrimSpace(field))]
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

func likePattern(search string) string {
	return "%" + likeEscaper.Replace(search) + "%"
}

func scanOrderSummary(row pgx.Row) (*Order, error) {
	var (
		o Order

		cID    *int64
		cName  *string
		cEmail *string

		kID     *int64
		kUserID *int64
		kName   *string
		kSlug   *string

		rID    *int64
		rName  *string
		rEmail *string
	)

	if err := row.Scan(
		&o.ID, &o.OrderNumber, &o.Status, &o.CustomerID, &o.KitchenID, &o.RiderID,
		&o.Subtotal, &o.TotalAmount, &o.OrderPlacedAt, &o.DeliveredAt,
		&o.IsScheduled, &o.IsUrgent, &o.TrackingCode, &o.SpecialInstructions, &o.AdminNotes,
		&o.CreatedAt, &o.UpdatedAt,
		&cID, &cName, &cEmail,
		&kID, &kUserID, &kName, &kSlug,
		&rID, &rName, &rEmail,
	); err != nil {
		return nil, err
	}

	if cID != nil && cName != nil && cEmail != nil {
		o.Customer = &CustomerSummary{
			ID:    *cID,
			Name:  *cName,
			Email: *cEmail,
		}
	}
	if kID != nil && kUserID != nil && kName != nil {
		o.Kitchen = &KitchenSummary{
			ID:     *kID,
			UserID: *kUserID,
			Name:   *kName,
			Slug:   kSlug,
		}
	}
	if rID != nil && rName != nil && rEmail != nil {
		o.Rider = &RiderSummary{
			ID:    *rID,
			Name:  *rName,
			Email: *rEmail,
		}
	}
	o.OrderItems = []Item{}

	return &o, nil
}

func scanOrderDetail(row pgx.Row) (*Order, error) {
	var (
		o Order

		cID    *int64
		cName  *string
		cEmail *string
		cPhone *string

		kID      *int64
		kUserID  *int64
		kName    *string
		kSlug    *string
		kAddress *string
		kCity    *string
		kState   *string

		rID    *int64
		rName  *string
		rEmail *string
		rPhone *string
	)

	if err := row.Scan(
		&o.ID, &o.OrderNumber, &o.Status, &o.CustomerID, &o.KitchenID, &o.RiderID,
		&o.Subtotal, &o.TotalAmount, &o.OrderPlacedAt, &o.DeliveredAt,
		&o.IsScheduled, &o.IsUrgent, &o.TrackingCode, &o.SpecialInstructions, &o.AdminNotes,
		&o.CreatedAt, &o.UpdatedAt,
		&cID, &cName, &cEmail, &cPhone,
		&kID, &kUserID, &kName, &kSlug, &kAddress, &kCity, &kState,
		&rID, &rName, &rEmail, &rPhone,
	); err != nil {
		return nil, err
	}

	if cID != nil && cName != nil && cEmail != nil {
		o.Customer = &CustomerSummary{
			ID:    *cID,
			Name:  *cName,
			Email: *cEmail,
			Phone: cPhone,
		}
	}
	if kID != nil && kUserID != nil && kName != nil {
		o.Kitchen = &KitchenSummary{
			ID:      *kID,
			UserID:  *kUserID,
			Name:    *kName,
			Slug:    kSlug,
			Address: kAddress,
			City:    kCity,
			State:   kState,
		}
	}
	if rID != nil && rName != nil && rEmail != nil {
		o.Rider = &RiderSummary{
			ID:    *rID,
			Name:  *rName,
			Email: *rEmail,
			Phone: rPhone,
		}
	}
	o.OrderItems = []Item{}

	return &o, nil
}

func scanOrderItem(row pgx.Row, includeImages bool) (Item, error) {
	var (
		item   Item
		pID    *int64
		pName  *string
		pPrice *string
		img1   *string
		img2   *string
		img3   *string
	)

	var err error
	if includeImages {
		err = row.Scan(
			&item.ID, &item.OrderID, &item.ProductID, &item.ProductName, &item.ProductDescription,
			&item.UnitPrice, &item.Quantity, &item.TotalPrice, &item.SpecialInstructions,
			&item.CreatedAt, &item.UpdatedAt,
			&pID, &pName, &pPrice, &img1, &img2, &img3,
		)
	} else {
		err = row.Scan(
			&item.ID, &item.OrderID, &item.ProductID, &item.ProductName, &item.ProductDescription,
			&item.UnitPrice, &item.Quantity, &item.TotalPrice, &item.SpecialInstructions,
			&item.CreatedAt, &item.UpdatedAt,
			&pID, &pName, &pPrice,
		)
	}
	if err != nil {
		return Item{}, err
	}

	if pID != nil && pName != nil && pPrice != nil {
		item.Product = &ProductSummary{
			ID:        *pID,
			Name:      *pName,
			Price:     *pPrice,
			Image1URL: img1,
			Image2URL: img2,
			Image3URL: img3,
		}
	}

	return item, nil
}

func scanOrderRating(row pgx.Row, includeRatedBy bool) (Rating, error) {
	var (
		rt     Rating
		uID    *int64
		uName  *string
		uPhone *string
	)

	var err error
	if includeRatedBy {
		err = row.Scan(
			&rt.ID, &rt.OrderID, &rt.RatingType, &rt.Rating, &rt.Feedback, &rt.RatedByID,
			&rt.CreatedAt, &rt.UpdatedAt,
			&uID, &uName, &uPhone,
		)
	} else {
		err = row.Scan(
			&rt.ID, &rt.OrderID, &rt.RatingType, &rt.Rating, &rt.Feedback, &rt.RatedByID,
			&rt.CreatedAt, &rt.UpdatedAt,
		)
	}
	if err != nil {
		return Rating{}, err
	}

	if includeRatedBy && uID != nil && uName != nil {
		rt.RatedByUser = &RatedByUser{
			ID:    *uID,
			Name:  *uName,
			Phone: uPhone,
		}
	}

	return rt, nil
}

func insertAudit(ctx context.Context, tx pgx.Tx, event string, orderID int64, oldValues, newValues map[string]any, meta AuditMetadata) error {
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
		userType, meta.UserID, event, ModelType, orderID,
		string(oldJSON), string(newJSON),
		nullableText(meta.URL, 0),
		nullableText(meta.IPAddress, 45),
		nullableText(meta.UserAgent, 1023),
	)
	if err != nil {
		return fmt.Errorf("insert order audit: %w", err)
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

func int64PtrEqual(a, b *int64) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func derefInt64OrNil(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}
