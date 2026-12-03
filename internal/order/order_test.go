package order

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestIsValidStatus(t *testing.T) {
	valid := []Status{
		StatusPending,
		StatusConfirmed,
		StatusPreparing,
		StatusReady,
		StatusOutForDelivery,
		StatusDelivered,
		StatusCancelled,
	}
	for _, s := range valid {
		if !IsValidStatus(s) {
			t.Errorf("IsValidStatus(%q) = false, want true", s)
		}
	}

	for _, s := range []Status{"", "PENDING", "shipped", "refunded"} {
		if IsValidStatus(s) {
			t.Errorf("IsValidStatus(%q) = true, want false", s)
		}
	}
}

func TestCanTransition(t *testing.T) {
	tests := []struct {
		from Status
		to   Status
		want bool
	}{
		{StatusPending, StatusConfirmed, true},
		{StatusPending, StatusCancelled, true},
		{StatusPending, StatusPreparing, false},
		{StatusPending, StatusDelivered, false},
		{StatusConfirmed, StatusPreparing, true},
		{StatusConfirmed, StatusCancelled, true},
		{StatusConfirmed, StatusPending, false},
		{StatusPreparing, StatusReady, true},
		{StatusPreparing, StatusCancelled, true},
		{StatusPreparing, StatusDelivered, false},
		{StatusReady, StatusOutForDelivery, true},
		{StatusReady, StatusCancelled, true},
		{StatusReady, StatusDelivered, false},
		{StatusOutForDelivery, StatusDelivered, true},
		{StatusOutForDelivery, StatusCancelled, true},
		{StatusOutForDelivery, StatusReady, false},
		{StatusDelivered, StatusCancelled, false},
		{StatusDelivered, StatusPending, false},
		{StatusCancelled, StatusPending, false},
		{StatusCancelled, StatusConfirmed, false},
		{"unknown", StatusConfirmed, false},
	}

	for _, tt := range tests {
		if got := CanTransition(tt.from, tt.to); got != tt.want {
			t.Errorf("CanTransition(%q, %q) = %v, want %v", tt.from, tt.to, got, tt.want)
		}
	}
}

func TestTransitionError(t *testing.T) {
	err := &TransitionError{From: StatusPending, To: StatusDelivered}
	if !errors.Is(err, ErrInvalidTransition) {
		t.Fatal("expected TransitionError to match ErrInvalidTransition")
	}
	if want := "Cannot transition from pending to delivered"; err.Error() != want {
		t.Fatalf("Error() = %q, want %q", err.Error(), want)
	}
}

func TestRatingMarshalJSON(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	feedback := "Great meal"
	phone := "08012345678"

	t.Run("serializes rated_by as user id when relation is not loaded", func(t *testing.T) {
		raw, err := json.Marshal(Rating{
			ID:         1,
			OrderID:    10,
			RatingType: "kitchen",
			Rating:     5,
			Feedback:   &feedback,
			RatedByID:  42,
			CreatedAt:  now,
			UpdatedAt:  now,
		})
		if err != nil {
			t.Fatal(err)
		}

		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		if got["rated_by"] != float64(42) {
			t.Fatalf("rated_by = %#v, want 42", got["rated_by"])
		}
	})

	t.Run("serializes rated_by as user object when relation is loaded", func(t *testing.T) {
		raw, err := json.Marshal(Rating{
			ID:         1,
			OrderID:    10,
			RatingType: "kitchen",
			Rating:     5,
			Feedback:   &feedback,
			RatedByID:  42,
			RatedByUser: &RatedByUser{
				ID:    42,
				Name:  "Ada Customer",
				Phone: &phone,
			},
			CreatedAt: now,
			UpdatedAt: now,
		})
		if err != nil {
			t.Fatal(err)
		}

		var got map[string]any
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		ratedBy, ok := got["rated_by"].(map[string]any)
		if !ok {
			t.Fatalf("rated_by = %#v, want object", got["rated_by"])
		}
		if ratedBy["id"] != float64(42) || ratedBy["name"] != "Ada Customer" || ratedBy["phone"] != phone {
			t.Fatalf("unexpected rated_by object: %v", ratedBy)
		}
	})
}

func TestOrderByClause(t *testing.T) {
	tests := []struct {
		field string
		dir   string
		want  string
	}{
		{"", "", "o.order_placed_at DESC, o.id DESC"},
		{"order_placed_at", "desc", "o.order_placed_at DESC, o.id DESC"},
		{"order_placed_at", "asc", "o.order_placed_at ASC, o.id DESC"},
		{"total_amount", "asc", "o.total_amount ASC, o.id DESC"},
		{"total_amount", "", "o.total_amount DESC, o.id DESC"},
		{"STATUS", "asc", "o.status ASC, o.id DESC"},
		{"order_number", "desc", "o.order_number DESC, o.id DESC"},
		{"customer_id", "asc", "o.order_placed_at DESC, o.id DESC"},
		{"total_amount; DROP TABLE orders;--", "asc", "o.order_placed_at DESC, o.id DESC"},
		{"total_amount", "asc; DROP TABLE orders;--", "o.order_placed_at DESC, o.id DESC"},
	}

	for _, tt := range tests {
		if got := orderByClause(tt.field, tt.dir); got != tt.want {
			t.Errorf("orderByClause(%q, %q) = %q, want %q", tt.field, tt.dir, got, tt.want)
		}
	}
}

func TestBuildFilterClause(t *testing.T) {
	t.Run("empty params produces empty where clause", func(t *testing.T) {
		where, args := buildFilterClause(ListParams{})
		if where != "" || len(args) != 0 {
			t.Fatalf("got where=%q args=%v, want empty", where, args)
		}
	})

	t.Run("combines all filters with sequential placeholders", func(t *testing.T) {
		kitchenID := int64(3)
		customerID := int64(4)
		riderID := int64(5)
		urgent := true
		scheduled := false

		where, args := buildFilterClause(ListParams{
			Search:      "ORD_100%",
			Status:      "pending",
			KitchenID:   &kitchenID,
			CustomerID:  &customerID,
			RiderID:     &riderID,
			DateFrom:    "2026-11-01",
			DateTo:      "2026-11-30",
			IsUrgent:    &urgent,
			IsScheduled: &scheduled,
		})

		if len(args) != 9 {
			t.Fatalf("len(args) = %d, want 9: %v", len(args), args)
		}
		if args[0] != `%ORD\_100\%%` {
			t.Fatalf("search arg = %v, want escaped LIKE pattern", args[0])
		}
		if !strings.HasPrefix(where, " WHERE ") {
			t.Fatalf("where = %q, want WHERE prefix", where)
		}
		for _, wantFragment := range []string{
			"o.status = $2",
			"o.kitchen_id = $3",
			"o.customer_id = $4",
			"o.rider_id = $5",
			"::date >= $6::date",
			"::date <= $7::date",
			"o.is_urgent = $8",
			"o.is_scheduled = $9",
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
