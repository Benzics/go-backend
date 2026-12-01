package user

import "testing"

func TestOrderByClause(t *testing.T) {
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
		if got := orderByClause(tt.field, tt.dir); got != tt.want {
			t.Errorf("orderByClause(%q, %q) = %q, want %q", tt.field, tt.dir, got, tt.want)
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
