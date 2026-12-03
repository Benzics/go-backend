package transaction

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestIsValidUUID(t *testing.T) {
	tests := []struct {
		input string
		want  bool
	}{
		{"550e8400-e29b-41d4-a716-446655440000", true},
		{"550E8400-E29B-41D4-A716-446655440000", true},
		{"00000000-0000-0000-0000-000000000000", true},
		{"", false},
		{"not-a-uuid", false},
		{"550e8400e29b41d4a716446655440000", false},
		{"550e8400-e29b-41d4-a716-44665544000g", false},
		{"550e8400-e29b-41d4-a716-4466554400000", false},
	}

	for _, tt := range tests {
		if got := IsValidUUID(tt.input); got != tt.want {
			t.Errorf("IsValidUUID(%q) = %v, want %v", tt.input, got, tt.want)
		}
	}
}

func TestOrderByClause(t *testing.T) {
	tests := []struct {
		field string
		dir   string
		want  string
	}{
		{"", "", "t.initiated_at DESC, t.id DESC"},
		{"initiated_at", "desc", "t.initiated_at DESC, t.id DESC"},
		{"initiated_at", "asc", "t.initiated_at ASC, t.id DESC"},
		{"processed_at", "asc", "t.processed_at ASC, t.id DESC"},
		{"amount", "asc", "t.amount ASC, t.id DESC"},
		{"amount", "", "t.amount DESC, t.id DESC"},
		{"net_amount", "desc", "t.net_amount DESC, t.id DESC"},
		{"STATUS", "ASC", "t.status ASC, t.id DESC"},
		{"type", "asc", "t.type ASC, t.id DESC"},
		{"direction", "desc", "t.direction DESC, t.id DESC"},
		{"customer_id", "asc", "t.initiated_at ASC, t.id DESC"},
		{"amount; DROP TABLE transactions;--", "desc", "t.initiated_at DESC, t.id DESC"},
		{"amount", "asc; DROP TABLE transactions;--", "t.amount DESC, t.id DESC"},
	}

	for _, tt := range tests {
		if got := orderByClause(tt.field, tt.dir); got != tt.want {
			t.Errorf("orderByClause(%q, %q) = %q, want %q", tt.field, tt.dir, got, tt.want)
		}
	}
}

func TestBuildFilterClause(t *testing.T) {
	t.Run("empty params always filters out soft-deleted rows", func(t *testing.T) {
		where, args := buildFilterClause(ListParams{})
		if where != " WHERE t.deleted_at IS NULL" || len(args) != 0 {
			t.Fatalf("got where=%q args=%v, want soft-delete filter only", where, args)
		}
	})

	t.Run("combines all filters with sequential placeholders", func(t *testing.T) {
		customerID := int64(10)
		kitchenID := int64(20)
		riderID := int64(30)
		referenceID := int64(40)

		where, args := buildFilterClause(ListParams{
			Search:          "PAY_100%",
			Status:          "settled",
			Type:            "charge",
			Direction:       "credit",
			PaymentProvider: "paystack",
			PaymentMethod:   "card",
			Currency:        "NGN",
			CustomerID:      &customerID,
			KitchenID:       &kitchenID,
			RiderID:         &riderID,
			ReferenceType:   `App\Models\Order`,
			ReferenceID:     &referenceID,
			DateFrom:        "2026-11-01",
			DateTo:          "2026-11-30",
			ProcessedFrom:   "2026-11-02",
			ProcessedTo:     "2026-11-29",
			MinAmount:       "1000.00",
			MaxAmount:       "5000.50",
		})

		if len(args) != 18 {
			t.Fatalf("len(args) = %d, want 18: %v", len(args), args)
		}
		if args[0] != `%PAY\_100\%%` {
			t.Fatalf("search arg = %v, want escaped LIKE pattern", args[0])
		}
		if !strings.HasPrefix(where, " WHERE t.deleted_at IS NULL AND ") {
			t.Fatalf("where = %q, want soft-delete prefix", where)
		}

		for _, wantFragment := range []string{
			"t.status = $2",
			"t.type = $3",
			"t.direction = $4",
			"t.payment_provider = $5",
			"t.payment_method = $6",
			"t.currency = $7",
			"t.customer_id = $8",
			"t.kitchen_id = $9",
			"t.rider_id = $10",
			"t.reference_type = $11",
			"t.reference_id = $12",
			"(t.initiated_at AT TIME ZONE 'UTC')::date >= $13::date",
			"(t.initiated_at AT TIME ZONE 'UTC')::date <= $14::date",
			"(t.processed_at AT TIME ZONE 'UTC')::date >= $15::date",
			"(t.processed_at AT TIME ZONE 'UTC')::date <= $16::date",
			"t.amount >= $17::numeric",
			"t.amount <= $18::numeric",
		} {
			if !strings.Contains(where, wantFragment) {
				t.Errorf("where %q missing fragment %q", where, wantFragment)
			}
		}
	})
}

func TestLikePatternEscapesWildcards(t *testing.T) {
	got := likePattern(`100%_test\name`)
	want := `%100\%\_test\\name%`
	if got != want {
		t.Fatalf("likePattern = %q, want %q", got, want)
	}
}

func TestTransactionMarshalJSON(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	phone := "08012345678"
	slug := "jollof-palace"

	tx := Transaction{
		ID:              1,
		UUID:            "550e8400-e29b-41d4-a716-446655440000",
		Type:            TypeCharge,
		Direction:       DirectionCredit,
		Status:          StatusCaptured,
		ProviderPayload: json.RawMessage(`{"gateway":"paystack"}`),
		Amount:          "2500.00",
		FeeAmount:       "50.00",
		TaxAmount:       "0.00",
		TipAmount:       "100.00",
		DiscountAmount:  "0.00",
		NetAmount:       "2550.00",
		Currency:        "NGN",
		InitiatedAt:     &now,
		Metadata:        nil,
		Customer:        &CustomerSummary{ID: 2, Name: "Ada", Email: "ada@example.com", Phone: &phone},
		Kitchen:         &KitchenSummary{ID: 3, Name: "Jollof Palace", Slug: &slug},
		Rider:           nil,
	}

	raw, err := json.Marshal(tx)
	if err != nil {
		t.Fatal(err)
	}

	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}

	if got["uuid"] != tx.UUID || got["amount"] != "2500.00" || got["net_amount"] != "2550.00" {
		t.Fatalf("unexpected core fields: %v", got)
	}
	if payload, ok := got["provider_payload"].(map[string]any); !ok || payload["gateway"] != "paystack" {
		t.Fatalf("unexpected provider_payload: %#v", got["provider_payload"])
	}
	if v, exists := got["metadata"]; !exists || v != nil {
		t.Fatalf("expected metadata to serialize as null, got exists=%v val=%#v", exists, v)
	}
	if v, exists := got["rider"]; !exists || v != nil {
		t.Fatalf("expected rider to serialize as null, got exists=%v val=%#v", exists, v)
	}
	customer := got["customer"].(map[string]any)
	if customer["phone"] != phone {
		t.Fatalf("unexpected customer: %v", customer)
	}
	kitchen := got["kitchen"].(map[string]any)
	if kitchen["slug"] != slug {
		t.Fatalf("unexpected kitchen: %v", kitchen)
	}
}
