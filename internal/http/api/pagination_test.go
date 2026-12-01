package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParsePagination(t *testing.T) {
	tests := []struct {
		name        string
		query       string
		wantPage    int
		wantPerPage int
	}{
		{"defaults", "", 1, 20},
		{"explicit values", "?page=3&per_page=10", 3, 10},
		{"clamps per_page to max", "?page=2&per_page=500", 2, 100},
		{"invalid values fall back to defaults", "?page=-1&per_page=abc", 1, 20},
		{"zero values fall back to defaults", "?page=0&per_page=0", 1, 20},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://api.example.com/api/admin/users"+tt.query, nil)
			page, perPage := ParsePagination(req, 20, 100)
			if page != tt.wantPage || perPage != tt.wantPerPage {
				t.Fatalf("got (%d, %d), want (%d, %d)", page, perPage, tt.wantPage, tt.wantPerPage)
			}
		})
	}
}

func TestNewPageEmpty(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://localhost:8080/api/admin/users?search=ghost", nil)
	page := NewPage[string](req, nil, 0, 1, 20)

	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}

	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}

	data, ok := decoded["data"].([]any)
	if !ok || len(data) != 0 {
		t.Fatalf("expected empty JSON array for data, got %#v", decoded["data"])
	}
	if decoded["from"] != nil || decoded["to"] != nil {
		t.Fatalf("expected nil from/to, got from=%v to=%v", decoded["from"], decoded["to"])
	}
	if decoded["last_page"] != float64(1) {
		t.Fatalf("last_page = %v, want 1", decoded["last_page"])
	}
	if decoded["prev_page_url"] != nil || decoded["next_page_url"] != nil {
		t.Fatalf("expected nil prev/next URLs, got prev=%v next=%v", decoded["prev_page_url"], decoded["next_page_url"])
	}
	if !strings.Contains(page.FirstPageURL, "search=ghost") || !strings.Contains(page.FirstPageURL, "page=1") {
		t.Fatalf("FirstPageURL did not preserve query string: %q", page.FirstPageURL)
	}
}

func TestNewPageMiddlePagePreservesQueryString(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://localhost:8080/api/admin/users?page=2&per_page=10&sort=name:asc&search=ada", nil)
	page := NewPage(req, []string{"u1", "u2", "u3", "u4", "u5", "u6", "u7", "u8", "u9", "u10"}, 35, 2, 10)

	if page.CurrentPage != 2 || page.LastPage != 4 || page.PerPage != 10 || page.Total != 35 {
		t.Fatalf("unexpected page metadata: %+v", page)
	}
	if page.From == nil || *page.From != 11 || page.To == nil || *page.To != 20 {
		t.Fatalf("unexpected from/to: from=%v to=%v", page.From, page.To)
	}
	if page.Path != "http://localhost:8080/api/admin/users" {
		t.Fatalf("path = %q", page.Path)
	}
	if page.PrevPageURL == nil || !strings.Contains(*page.PrevPageURL, "page=1") || !strings.Contains(*page.PrevPageURL, "search=ada") {
		t.Fatalf("unexpected PrevPageURL: %v", page.PrevPageURL)
	}
	if page.NextPageURL == nil || !strings.Contains(*page.NextPageURL, "page=3") || !strings.Contains(*page.NextPageURL, "per_page=10") {
		t.Fatalf("unexpected NextPageURL: %v", page.NextPageURL)
	}
	if len(page.Links) != 6 {
		t.Fatalf("expected 6 links (prev + 4 pages + next), got %d", len(page.Links))
	}
	if !page.Links[2].Active || page.Links[2].Label != "2" {
		t.Fatalf("expected link 2 to be active, got %+v", page.Links[2])
	}
}

func TestNewPageLargePageWindowUsesEllipsis(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://localhost:8080/api/admin/users?page=10", nil)
	page := NewPage(req, []string{"u1"}, 400, 10, 20)

	ellipses := 0
	for _, link := range page.Links {
		if link.Label == "..." && link.URL == nil {
			ellipses++
		}
	}
	if ellipses != 2 {
		t.Fatalf("expected 2 ellipsis links for middle of 20 pages, got %d (%+v)", ellipses, page.Links)
	}
}
