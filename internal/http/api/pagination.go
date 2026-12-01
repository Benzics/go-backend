package api

import (
	"math"
	"net/http"
	"strconv"
	"strings"
)

// PageLink matches a single entry in Laravel's LengthAwarePaginator links array.
type PageLink struct {
	URL    *string `json:"url"`
	Label  string  `json:"label"`
	Active bool    `json:"active"`
}

// Page matches Laravel's LengthAwarePaginator JSON envelope.
type Page[T any] struct {
	CurrentPage  int        `json:"current_page"`
	Data         []T        `json:"data"`
	FirstPageURL string     `json:"first_page_url"`
	From         *int       `json:"from"`
	LastPage     int        `json:"last_page"`
	LastPageURL  string     `json:"last_page_url"`
	Links        []PageLink `json:"links"`
	NextPageURL  *string    `json:"next_page_url"`
	Path         string     `json:"path"`
	PerPage      int        `json:"per_page"`
	PrevPageURL  *string    `json:"prev_page_url"`
	To           *int       `json:"to"`
	Total        int64      `json:"total"`
}

// ParsePagination extracts page and per_page query parameters with safe defaults and bounds.
func ParsePagination(r *http.Request, defaultPerPage, maxPerPage int) (page, perPage int) {
	q := r.URL.Query()

	page = 1
	if raw := strings.TrimSpace(q.Get("page")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			page = parsed
		}
	}

	perPage = defaultPerPage
	if raw := strings.TrimSpace(q.Get("per_page")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			perPage = min(parsed, maxPerPage)
		}
	}

	return page, perPage
}

// NewPage builds a Laravel-compatible paginated response preserving the request's query string.
func NewPage[T any](r *http.Request, data []T, total int64, page, perPage int) Page[T] {
	if data == nil {
		data = []T{}
	}
	if page < 1 {
		page = 1
	}
	if perPage < 1 {
		perPage = 1
	}

	lastPage := 1
	if total > 0 {
		lastPage = max(int(math.Ceil(float64(total)/float64(perPage))), 1)
	}

	basePath := requestBaseURL(r)
	pageURL := func(p int) string {
		q := r.URL.Query()
		q.Set("page", strconv.Itoa(p))
		return basePath + "?" + q.Encode()
	}

	var from, to *int
	if len(data) > 0 {
		f := (page-1)*perPage + 1
		t := f + len(data) - 1
		from = &f
		to = &t
	}

	var prevURL, nextURL *string
	if page > 1 {
		u := pageURL(page - 1)
		prevURL = &u
	}
	if page < lastPage {
		u := pageURL(page + 1)
		nextURL = &u
	}

	return Page[T]{
		CurrentPage:  page,
		Data:         data,
		FirstPageURL: pageURL(1),
		From:         from,
		LastPage:     lastPage,
		LastPageURL:  pageURL(lastPage),
		Links:        buildPageLinks(page, lastPage, prevURL, nextURL, pageURL),
		NextPageURL:  nextURL,
		Path:         basePath,
		PerPage:      perPage,
		PrevPageURL:  prevURL,
		To:           to,
		Total:        total,
	}
}

func requestBaseURL(r *http.Request) string {
	if r == nil {
		return ""
	}
	if r.Host == "" {
		return r.URL.Path
	}

	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}

	return scheme + "://" + r.Host + r.URL.Path
}

func buildPageLinks(current, last int, prevURL, nextURL *string, pageURL func(int) string) []PageLink {
	links := make([]PageLink, 0, last+2)
	links = append(links, PageLink{
		URL:    prevURL,
		Label:  "&laquo; Previous",
		Active: false,
	})

	appendRange := func(start, end int) {
		for p := start; p <= end; p++ {
			u := pageURL(p)
			links = append(links, PageLink{
				URL:    &u,
				Label:  strconv.Itoa(p),
				Active: p == current,
			})
		}
	}

	ellipsis := PageLink{URL: nil, Label: "...", Active: false}

	// Mirrors Laravel's UrlWindow with onEachSide = 3.
	const onEachSide = 3
	if last <= (onEachSide*2)+6 {
		appendRange(1, last)
	} else if current <= onEachSide*2 {
		appendRange(1, (onEachSide*2)+2)
		links = append(links, ellipsis)
		appendRange(last-1, last)
	} else if current > last-(onEachSide*2) {
		appendRange(1, 2)
		links = append(links, ellipsis)
		appendRange(last-((onEachSide*2)+1), last)
	} else {
		appendRange(1, 2)
		links = append(links, ellipsis)
		appendRange(current-onEachSide, current+onEachSide)
		links = append(links, ellipsis)
		appendRange(last-1, last)
	}

	links = append(links, PageLink{
		URL:    nextURL,
		Label:  "Next &raquo;",
		Active: false,
	})

	return links
}
