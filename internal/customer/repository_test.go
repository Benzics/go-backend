package customer

import (
	"reflect"
	"testing"
)

func TestCustomerOrderByClause(t *testing.T) {
	tests := []struct {
		field string
		dir   string
		want  string
	}{
		{"", "", "id DESC"},
		{"id", "asc", "id ASC"},
		{"id", "desc", "id DESC"},
		{"name", "asc", "name ASC, id DESC"},
		{"EMAIL", "DESC", "email DESC, id DESC"},
		{"created_at", "asc", "created_at ASC, id DESC"},
		{"password", "asc", "id DESC"},
		{"name; DROP TABLE users;--", "asc", "id DESC"},
		{"name", "asc; DROP TABLE users;--", "id DESC"},
	}

	for _, tt := range tests {
		if got := customerOrderByClause(tt.field, tt.dir); got != tt.want {
			t.Errorf("customerOrderByClause(%q, %q) = %q, want %q", tt.field, tt.dir, got, tt.want)
		}
	}
}

func TestOrderOrderByClause(t *testing.T) {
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
		{"status", "desc", "o.status DESC, o.id DESC"},
		{"order_number", "asc", "o.order_number ASC, o.id DESC"},
		{"customer_id", "asc", "o.order_placed_at DESC, o.id DESC"},
		{"total_amount; DROP TABLE orders;--", "asc", "o.order_placed_at DESC, o.id DESC"},
		{"total_amount", "asc; DROP TABLE orders;--", "o.order_placed_at DESC, o.id DESC"},
	}

	for _, tt := range tests {
		if got := orderOrderByClause(tt.field, tt.dir); got != tt.want {
			t.Errorf("orderOrderByClause(%q, %q) = %q, want %q", tt.field, tt.dir, got, tt.want)
		}
	}
}

func TestLikePatternEscapesWildcards(t *testing.T) {
	got := likePattern(`100%_test\name`)
	want := `%100\%\_test\\name%`
	if got != want {
		t.Fatalf("likePattern = %q, want %q", got, want)
	}
}

func TestBuildAddressUpdateClauses(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	boolPtr := func(b bool) *bool { return &b }

	t.Run("empty params produces no clauses", func(t *testing.T) {
		clauses, args := buildAddressUpdateClauses(UpdateAddressParams{})
		if len(clauses) != 0 || len(args) != 0 {
			t.Fatalf("got clauses=%v args=%v, want empty", clauses, args)
		}
	})

	t.Run("partial update with nullable nil, string value, numeric cast, and bool", func(t *testing.T) {
		lat := "6.60180000"
		clauses, args := buildAddressUpdateClauses(UpdateAddressParams{
			Label:     NullableField[string]{Set: true, Value: nil},
			City:      strPtr("Ikeja"),
			Latitude:  NullableField[string]{Set: true, Value: &lat},
			IsDefault: boolPtr(true),
		})

		wantClauses := []string{
			"label = $1",
			"city = $2",
			"latitude = $3::numeric",
			"is_default = $4",
		}
		if !reflect.DeepEqual(clauses, wantClauses) {
			t.Fatalf("clauses = %v, want %v", clauses, wantClauses)
		}
		if len(args) != 4 {
			t.Fatalf("len(args) = %d, want 4", len(args))
		}
		if args[0] != (*string)(nil) || args[1] != "Ikeja" || args[2] != &lat || args[3] != true {
			t.Fatalf("unexpected args: %#v", args)
		}
	})
}
