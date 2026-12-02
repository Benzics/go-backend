package rider

import "testing"

func TestRiderOrderByClause(t *testing.T) {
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
		{"delivery_status", "asc", "delivery_status ASC, id DESC"},
		{"created_at", "asc", "created_at ASC, id DESC"},
		{"password", "asc", "id DESC"},
		{"name; DROP TABLE users;--", "asc", "id DESC"},
		{"name", "asc; DROP TABLE users;--", "id DESC"},
	}

	for _, tt := range tests {
		if got := riderOrderByClause(tt.field, tt.dir); got != tt.want {
			t.Errorf("riderOrderByClause(%q, %q) = %q, want %q", tt.field, tt.dir, got, tt.want)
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
		{"delivered_at", "desc", "o.delivered_at DESC, o.id DESC"},
		{"delivered_at", "asc", "o.delivered_at ASC, o.id DESC"},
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
