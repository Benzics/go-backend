package customer

import (
	"errors"
	"time"
)

var (
	ErrNotFound        = errors.New("customer not found")
	ErrNotCustomer     = errors.New("user is not a customer")
	ErrAddressNotFound = errors.New("address not found")
)

type Address struct {
	ID           int64     `json:"id"`
	UserID       int64     `json:"user_id"`
	Label        *string   `json:"label"`
	ContactName  *string   `json:"contact_name"`
	ContactPhone *string   `json:"contact_phone"`
	Address      string    `json:"address"`
	City         string    `json:"city"`
	State        string    `json:"state"`
	PostalCode   *string   `json:"postal_code"`
	Latitude     *string   `json:"latitude"`
	Longitude    *string   `json:"longitude"`
	IsDefault    bool      `json:"is_default"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Order struct {
	ID                  int64              `json:"id"`
	OrderNumber         string             `json:"order_number"`
	Status              string             `json:"status"`
	CustomerID          int64              `json:"customer_id"`
	KitchenID           int64              `json:"kitchen_id"`
	RiderID             *int64             `json:"rider_id"`
	Subtotal            string             `json:"subtotal"`
	TotalAmount         string             `json:"total_amount"`
	OrderPlacedAt       time.Time          `json:"order_placed_at"`
	DeliveredAt         *time.Time         `json:"delivered_at"`
	IsScheduled         bool               `json:"is_scheduled"`
	IsUrgent            bool               `json:"is_urgent"`
	TrackingCode        *string            `json:"tracking_code"`
	SpecialInstructions *string            `json:"special_instructions"`
	AdminNotes          *string            `json:"admin_notes"`
	CreatedAt           time.Time          `json:"created_at"`
	UpdatedAt           time.Time          `json:"updated_at"`
	Kitchen             *OrderKitchen      `json:"kitchen"`
	Rider               *OrderRider        `json:"rider"`
	OrderItems          []OrderItem        `json:"order_items"`
	DeliveryInfo        *OrderDeliveryInfo `json:"delivery_info"`
	PaymentInfo         *OrderPaymentInfo  `json:"payment_info"`
}

type OrderKitchen struct {
	ID     int64   `json:"id"`
	UserID int64   `json:"user_id"`
	Name   string  `json:"name"`
	Slug   *string `json:"slug"`
}

type OrderRider struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

type OrderProduct struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Price string `json:"price"`
}

type OrderItem struct {
	ID                  int64         `json:"id"`
	OrderID             int64         `json:"order_id"`
	ProductID           int64         `json:"product_id"`
	ProductName         string        `json:"product_name"`
	ProductDescription  *string       `json:"product_description"`
	UnitPrice           string        `json:"unit_price"`
	Quantity            int           `json:"quantity"`
	TotalPrice          string        `json:"total_price"`
	SpecialInstructions *string       `json:"special_instructions"`
	CreatedAt           time.Time     `json:"created_at"`
	UpdatedAt           time.Time     `json:"updated_at"`
	Product             *OrderProduct `json:"product"`
}

type OrderDeliveryInfo struct {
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

type OrderPaymentInfo struct {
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
