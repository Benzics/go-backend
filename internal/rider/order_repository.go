package rider

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

var orderSortColumns = map[string]string{
	"order_placed_at": "o.order_placed_at",
	"total_amount":    "o.total_amount",
	"status":          "o.status",
	"order_number":    "o.order_number",
	"delivered_at":    "o.delivered_at",
}

type OrderListParams struct {
	SortField     string
	SortDirection string
	Page          int
	PerPage       int
}

func (r *Repository) ListOrders(ctx context.Context, riderID int64, params OrderListParams) ([]*Order, int64, error) {
	if _, err := r.FindByID(ctx, riderID); err != nil {
		return nil, 0, err
	}

	page := max(params.Page, 1)
	perPage := max(params.PerPage, 1)

	var total int64
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) FROM orders WHERE rider_id = $1`, riderID).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count rider orders: %w", err)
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
		LEFT JOIN users u ON u.id = o.customer_id
		WHERE o.rider_id = $1
		ORDER BY %s
		LIMIT $2 OFFSET $3`,
		orderOrderByClause(params.SortField, params.SortDirection),
	)

	rows, err := r.db.Query(ctx, query, riderID, perPage, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("list rider orders: %w", err)
	}
	defer rows.Close()

	orders := make([]*Order, 0, perPage)
	orderIDs := make([]int64, 0, perPage)
	orderByID := make(map[int64]*Order, perPage)

	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan rider order: %w", err)
		}

		orders = append(orders, o)
		orderIDs = append(orderIDs, o.ID)
		orderByID[o.ID] = o
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list rider orders rows: %w", err)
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
		item, err := scanOrderItem(rows)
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

func scanOrder(row pgx.Row) (*Order, error) {
	var (
		o Order

		kID     *int64
		kUserID *int64
		kName   *string
		kSlug   *string

		cID    *int64
		cName  *string
		cEmail *string
	)
	if err := row.Scan(
		&o.ID, &o.OrderNumber, &o.Status, &o.CustomerID, &o.KitchenID, &o.RiderID,
		&o.Subtotal, &o.TotalAmount, &o.OrderPlacedAt, &o.DeliveredAt,
		&o.IsScheduled, &o.IsUrgent, &o.TrackingCode, &o.SpecialInstructions, &o.AdminNotes,
		&o.CreatedAt, &o.UpdatedAt,
		&kID, &kUserID, &kName, &kSlug,
		&cID, &cName, &cEmail,
	); err != nil {
		return nil, err
	}

	if kID != nil && kUserID != nil && kName != nil {
		o.Kitchen = &OrderKitchen{
			ID:     *kID,
			UserID: *kUserID,
			Name:   *kName,
			Slug:   kSlug,
		}
	}
	if cID != nil && cName != nil && cEmail != nil {
		o.Customer = &OrderCustomer{
			ID:    *cID,
			Name:  *cName,
			Email: *cEmail,
		}
	}
	o.OrderItems = []OrderItem{}

	return &o, nil
}

func scanOrderItem(row pgx.Row) (OrderItem, error) {
	var (
		item   OrderItem
		pID    *int64
		pName  *string
		pPrice *string
	)
	if err := row.Scan(
		&item.ID, &item.OrderID, &item.ProductID, &item.ProductName, &item.ProductDescription,
		&item.UnitPrice, &item.Quantity, &item.TotalPrice, &item.SpecialInstructions,
		&item.CreatedAt, &item.UpdatedAt,
		&pID, &pName, &pPrice,
	); err != nil {
		return OrderItem{}, err
	}
	if pID != nil && pName != nil && pPrice != nil {
		item.Product = &OrderProduct{
			ID:    *pID,
			Name:  *pName,
			Price: *pPrice,
		}
	}

	return item, nil
}
