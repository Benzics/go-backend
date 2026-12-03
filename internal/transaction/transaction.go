package transaction

import (
	"encoding/json"
	"errors"
	"time"
)

// ModelType matches Laravel's auditable_type stored in the audits table.
const ModelType = `App\Models\Transaction`

type Status string

const (
	StatusPending    Status = "pending"
	StatusAuthorized Status = "authorized"
	StatusCaptured   Status = "captured"
	StatusSettled    Status = "settled"
	StatusFailed     Status = "failed"
	StatusReversed   Status = "reversed"
	StatusCancelled  Status = "cancelled"
	StatusRefunded   Status = "refunded"
)

type Direction string

const (
	DirectionCredit Direction = "credit"
	DirectionDebit  Direction = "debit"
)

type Type string

const (
	TypeCharge       Type = "charge"
	TypeRefund       Type = "refund"
	TypePayout       Type = "payout"
	TypeAdjustment   Type = "adjustment"
	TypeFee          Type = "fee"
	TypeWalletTopUp  Type = "wallet_top_up"
	TypeWalletDebit  Type = "wallet_debit"
	TypeWalletRefund Type = "wallet_refund"
)

var ErrNotFound = errors.New("transaction not found")

type Transaction struct {
	ID                int64            `json:"id"`
	UUID              string           `json:"uuid"`
	ReferenceType     *string          `json:"reference_type"`
	ReferenceID       *int64           `json:"reference_id"`
	CustomerID        *int64           `json:"customer_id"`
	KitchenID         *int64           `json:"kitchen_id"`
	RiderID           *int64           `json:"rider_id"`
	Type              Type             `json:"type"`
	Direction         Direction        `json:"direction"`
	Status            Status           `json:"status"`
	PaymentProvider   *string          `json:"payment_provider"`
	PaymentMethod     *string          `json:"payment_method"`
	ProviderReference *string          `json:"provider_reference"`
	ProviderPayload   json.RawMessage  `json:"provider_payload"`
	Amount            string           `json:"amount"`
	FeeAmount         string           `json:"fee_amount"`
	TaxAmount         string           `json:"tax_amount"`
	TipAmount         string           `json:"tip_amount"`
	DiscountAmount    string           `json:"discount_amount"`
	NetAmount         string           `json:"net_amount"`
	Currency          string           `json:"currency"`
	InitiatedAt       *time.Time       `json:"initiated_at"`
	ProcessedAt       *time.Time       `json:"processed_at"`
	FailedAt          *time.Time       `json:"failed_at"`
	FailureCode       *string          `json:"failure_code"`
	FailureReason     *string          `json:"failure_reason"`
	Metadata          json.RawMessage  `json:"metadata"`
	CreatedAt         *time.Time       `json:"created_at"`
	UpdatedAt         *time.Time       `json:"updated_at"`
	DeletedAt         *time.Time       `json:"deleted_at"`
	Customer          *CustomerSummary `json:"customer"`
	Kitchen           *KitchenSummary  `json:"kitchen"`
	Rider             *RiderSummary    `json:"rider"`
}

type CustomerSummary struct {
	ID    int64   `json:"id"`
	Name  string  `json:"name"`
	Email string  `json:"email"`
	Phone *string `json:"phone"`
}

type KitchenSummary struct {
	ID   int64   `json:"id"`
	Name string  `json:"name"`
	Slug *string `json:"slug"`
}

type RiderSummary struct {
	ID    int64   `json:"id"`
	Name  string  `json:"name"`
	Email string  `json:"email"`
	Phone *string `json:"phone"`
}

// IsValidUUID reports whether s is a canonical 36-character hyphenated UUID (8-4-4-4-12 hex).
func IsValidUUID(s string) bool {
	if len(s) != 36 {
		return false
	}

	for i := range len(s) {
		switch i {
		case 8, 13, 18, 23:
			if s[i] != '-' {
				return false
			}
		default:
			c := s[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
				return false
			}
		}
	}

	return true
}
