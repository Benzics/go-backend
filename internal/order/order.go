package order

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// ModelType matches Laravel's auditable_type stored in the audits table.
const ModelType = `App\Models\Order`

type Status string

const (
	StatusPending        Status = "pending"
	StatusConfirmed      Status = "confirmed"
	StatusPreparing      Status = "preparing"
	StatusReady          Status = "ready"
	StatusOutForDelivery Status = "out_for_delivery"
	StatusDelivered      Status = "delivered"
	StatusCancelled      Status = "cancelled"
)

var validStatuses = map[Status]struct{}{
	StatusPending:        {},
	StatusConfirmed:      {},
	StatusPreparing:      {},
	StatusReady:          {},
	StatusOutForDelivery: {},
	StatusDelivered:      {},
	StatusCancelled:      {},
}

var validTransitions = map[Status][]Status{
	StatusPending:        {StatusConfirmed, StatusCancelled},
	StatusConfirmed:      {StatusPreparing, StatusCancelled},
	StatusPreparing:      {StatusReady, StatusCancelled},
	StatusReady:          {StatusOutForDelivery, StatusCancelled},
	StatusOutForDelivery: {StatusDelivered, StatusCancelled},
	StatusDelivered:      {},
	StatusCancelled:      {},
}

var (
	ErrNotFound          = errors.New("order not found")
	ErrInvalidStatus     = errors.New("invalid status")
	ErrInvalidTransition = errors.New("invalid status transition")
	ErrRiderNotFound     = errors.New("rider not found")
	ErrUserNotRider      = errors.New("user is not a rider")
)

// TransitionError describes a disallowed order status change.
type TransitionError struct {
	From Status
	To   Status
}

func (e *TransitionError) Error() string {
	return fmt.Sprintf("Cannot transition from %s to %s", e.From, e.To)
}

func (e *TransitionError) Is(target error) bool {
	return target == ErrInvalidTransition
}

// IsValidStatus reports whether s is a recognized order lifecycle status.
func IsValidStatus(s Status) bool {
	_, ok := validStatuses[s]
	return ok
}

// CanTransition reports whether an order in status from may move directly to status to.
func CanTransition(from, to Status) bool {
	for _, allowed := range validTransitions[from] {
		if allowed == to {
			return true
		}
	}
	return false
}

type AuditMetadata struct {
	UserID    *int64
	URL       string
	IPAddress string
	UserAgent string
}

type Order struct {
	ID                  int64            `json:"id"`
	OrderNumber         string           `json:"order_number"`
	Status              Status           `json:"status"`
	CustomerID          int64            `json:"customer_id"`
	KitchenID           int64            `json:"kitchen_id"`
	RiderID             *int64           `json:"rider_id"`
	Subtotal            string           `json:"subtotal"`
	TotalAmount         string           `json:"total_amount"`
	OrderPlacedAt       time.Time        `json:"order_placed_at"`
	DeliveredAt         *time.Time       `json:"delivered_at"`
	IsScheduled         bool             `json:"is_scheduled"`
	IsUrgent            bool             `json:"is_urgent"`
	TrackingCode        *string          `json:"tracking_code"`
	SpecialInstructions *string          `json:"special_instructions"`
	AdminNotes          *string          `json:"admin_notes"`
	CreatedAt           time.Time        `json:"created_at"`
	UpdatedAt           time.Time        `json:"updated_at"`
	Customer            *CustomerSummary `json:"customer"`
	Kitchen             *KitchenSummary  `json:"kitchen"`
	Rider               *RiderSummary    `json:"rider"`
	OrderItems          []Item           `json:"order_items"`
	DeliveryInfo        *DeliveryInfo    `json:"delivery_info"`
	PaymentInfo         *PaymentInfo     `json:"payment_info"`
	Ratings             *[]Rating        `json:"ratings,omitempty"`
}

type CustomerSummary struct {
	ID    int64   `json:"id"`
	Name  string  `json:"name"`
	Email string  `json:"email"`
	Phone *string `json:"phone,omitempty"`
}

type KitchenSummary struct {
	ID      int64   `json:"id"`
	UserID  int64   `json:"user_id"`
	Name    string  `json:"name"`
	Slug    *string `json:"slug"`
	Address *string `json:"address,omitempty"`
	City    *string `json:"city,omitempty"`
	State   *string `json:"state,omitempty"`
}

type RiderSummary struct {
	ID    int64   `json:"id"`
	Name  string  `json:"name"`
	Email string  `json:"email"`
	Phone *string `json:"phone,omitempty"`
}

type ProductSummary struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Price     string  `json:"price"`
	Image1URL *string `json:"image_1_url,omitempty"`
	Image2URL *string `json:"image_2_url,omitempty"`
	Image3URL *string `json:"image_3_url,omitempty"`
}

type Item struct {
	ID                  int64           `json:"id"`
	OrderID             int64           `json:"order_id"`
	ProductID           int64           `json:"product_id"`
	ProductName         string          `json:"product_name"`
	ProductDescription  *string         `json:"product_description"`
	UnitPrice           string          `json:"unit_price"`
	Quantity            int             `json:"quantity"`
	TotalPrice          string          `json:"total_price"`
	SpecialInstructions *string         `json:"special_instructions"`
	CreatedAt           time.Time       `json:"created_at"`
	UpdatedAt           time.Time       `json:"updated_at"`
	Product             *ProductSummary `json:"product"`
}

type DeliveryInfo struct {
	ID                   int64      `json:"id"`
	OrderID              int64      `json:"order_id"`
	UserAddressID        *int64     `json:"user_address_id"`
	CustomerName         string     `json:"customer_name"`
	CustomerEmail        string     `json:"customer_email"`
	CustomerPhone        *string    `json:"customer_phone"`
	DeliveryAddress      string     `json:"delivery_address"`
	DeliveryCity         string     `json:"delivery_city"`
	DeliveryState        string     `json:"delivery_state"`
	DeliveryPostalCode   *string    `json:"delivery_postal_code"`
	DeliveryLatitude     *string    `json:"delivery_latitude"`
	DeliveryLongitude    *string    `json:"delivery_longitude"`
	DeliveryInstructions *string    `json:"delivery_instructions"`
	ScheduledFor         *time.Time `json:"scheduled_for"`
	IsUrgent             bool       `json:"is_urgent"`
	RiderName            *string    `json:"rider_name"`
	RiderPhone           *string    `json:"rider_phone"`
	CreatedAt            time.Time  `json:"created_at"`
	UpdatedAt            time.Time  `json:"updated_at"`
}

type PaymentInfo struct {
	ID               int64      `json:"id"`
	OrderID          int64      `json:"order_id"`
	PaymentMethod    *string    `json:"payment_method"`
	PaymentStatus    string     `json:"payment_status"`
	PaymentReference *string    `json:"payment_reference"`
	PaidAt           *time.Time `json:"paid_at"`
	DeliveryFee      string     `json:"delivery_fee"`
	ServiceFee       string     `json:"service_fee"`
	TaxAmount        string     `json:"tax_amount"`
	DiscountAmount   string     `json:"discount_amount"`
	DiscountCode     *string    `json:"discount_code"`
	RefundAmount     *string    `json:"refund_amount"`
	RefundedAt       *time.Time `json:"refunded_at"`
	RefundReason     *string    `json:"refund_reason"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

type RatedByUser struct {
	ID    int64   `json:"id"`
	Name  string  `json:"name"`
	Phone *string `json:"phone"`
}

type Rating struct {
	ID          int64
	OrderID     int64
	RatingType  string
	Rating      int
	Feedback    *string
	RatedByID   int64
	RatedByUser *RatedByUser
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// MarshalJSON mirrors Laravel Eloquent's serialization of OrderRating where the
// `rated_by` key holds the user ID unless the `ratedBy` relation is eager-loaded,
// in which case it serializes as the `{id, name, phone}` user object.
func (r Rating) MarshalJSON() ([]byte, error) {
	var ratedBy any = r.RatedByID
	if r.RatedByUser != nil {
		ratedBy = r.RatedByUser
	}

	return json.Marshal(struct {
		ID         int64     `json:"id"`
		OrderID    int64     `json:"order_id"`
		RatingType string    `json:"rating_type"`
		Rating     int       `json:"rating"`
		Feedback   *string   `json:"feedback"`
		RatedBy    any       `json:"rated_by"`
		CreatedAt  time.Time `json:"created_at"`
		UpdatedAt  time.Time `json:"updated_at"`
	}{
		ID:         r.ID,
		OrderID:    r.OrderID,
		RatingType: r.RatingType,
		Rating:     r.Rating,
		Feedback:   r.Feedback,
		RatedBy:    ratedBy,
		CreatedAt:  r.CreatedAt,
		UpdatedAt:  r.UpdatedAt,
	})
}

type Statistics struct {
	TotalOrders          int64  `json:"total_orders"`
	PendingOrders        int64  `json:"pending_orders"`
	ConfirmedOrders      int64  `json:"confirmed_orders"`
	PreparingOrders      int64  `json:"preparing_orders"`
	ReadyOrders          int64  `json:"ready_orders"`
	OutForDeliveryOrders int64  `json:"out_for_delivery_orders"`
	DeliveredOrders      int64  `json:"delivered_orders"`
	CancelledOrders      int64  `json:"cancelled_orders"`
	UrgentOrders         int64  `json:"urgent_orders"`
	ScheduledOrders      int64  `json:"scheduled_orders"`
	TotalRevenue         string `json:"total_revenue"`
	AverageOrderValue    string `json:"average_order_value"`
}
