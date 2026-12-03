package admin

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/transaction"
)

const (
	defaultTransactionsPerPage = 15

	msgTransactionNotFound  = "Transaction not found"
	msgTransactionRetrieved = "Transaction retrieved successfully"
)

type TransactionStore interface {
	List(ctx context.Context, params transaction.ListParams) ([]*transaction.Transaction, int64, error)
	FindByUUID(ctx context.Context, uuid string) (*transaction.Transaction, error)
}

type TransactionHandlerOptions struct {
	Transactions TransactionStore
}

type TransactionHandler struct {
	transactions TransactionStore
}

func NewTransactionHandler(opts TransactionHandlerOptions) (*TransactionHandler, error) {
	if opts.Transactions == nil {
		return nil, errors.New("admin transaction handler: Transactions store is required")
	}

	return &TransactionHandler{transactions: opts.Transactions}, nil
}

// List handles GET /api/admin/transactions.
func (h *TransactionHandler) List(w http.ResponseWriter, r *http.Request) {
	page, perPage := api.ParsePagination(r, defaultTransactionsPerPage, maxPerPage)
	q := r.URL.Query()
	sortField, sortDir := parseTransactionSort(q.Get("sort"))

	errs := api.ValidationErrors{}
	customerID := parseQueryPositiveInt64(errs, "customer_id", q.Get("customer_id"))
	kitchenID := parseQueryPositiveInt64(errs, "kitchen_id", q.Get("kitchen_id"))
	riderID := parseQueryPositiveInt64(errs, "rider_id", q.Get("rider_id"))
	referenceID := parseQueryPositiveInt64(errs, "reference_id", q.Get("reference_id"))
	dateFrom := parseQueryDate(errs, "date_from", q.Get("date_from"))
	dateTo := parseQueryDate(errs, "date_to", q.Get("date_to"))
	processedFrom := parseQueryDate(errs, "processed_from", q.Get("processed_from"))
	processedTo := parseQueryDate(errs, "processed_to", q.Get("processed_to"))
	minAmount := parseQueryDecimal(errs, "min_amount", q.Get("min_amount"))
	maxAmount := parseQueryDecimal(errs, "max_amount", q.Get("max_amount"))
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	transactions, total, err := h.transactions.List(r.Context(), transaction.ListParams{
		Search:          strings.TrimSpace(q.Get("search")),
		Status:          strings.TrimSpace(q.Get("status")),
		Type:            strings.TrimSpace(q.Get("type")),
		Direction:       strings.TrimSpace(q.Get("direction")),
		PaymentProvider: strings.TrimSpace(q.Get("payment_provider")),
		PaymentMethod:   strings.TrimSpace(q.Get("payment_method")),
		Currency:        strings.TrimSpace(q.Get("currency")),
		CustomerID:      customerID,
		KitchenID:       kitchenID,
		RiderID:         riderID,
		ReferenceType:   strings.TrimSpace(q.Get("reference_type")),
		ReferenceID:     referenceID,
		DateFrom:        dateFrom,
		DateTo:          dateTo,
		ProcessedFrom:   processedFrom,
		ProcessedTo:     processedTo,
		MinAmount:       minAmount,
		MaxAmount:       maxAmount,
		SortField:       sortField,
		SortDirection:   sortDir,
		Page:            page,
		PerPage:         perPage,
	})
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, api.NewPage(r, transactions, total, page, perPage))
}

// Show handles GET /api/admin/transactions/{uuid}.
func (h *TransactionHandler) Show(w http.ResponseWriter, r *http.Request) {
	uuid := strings.TrimSpace(chi.URLParam(r, "uuid"))
	if !transaction.IsValidUUID(uuid) {
		writeFailure(w, http.StatusNotFound, msgTransactionNotFound)
		return
	}

	tx, err := h.transactions.FindByUUID(r.Context(), uuid)
	if err != nil {
		writeTransactionDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, tx, msgTransactionRetrieved)
}

func writeTransactionDomainError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, transaction.ErrNotFound):
		writeFailure(w, http.StatusNotFound, msgTransactionNotFound)
	default:
		api.Error(w, r, err)
	}
}

func parseTransactionSort(raw string) (field, direction string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "initiated_at", "desc"
	}

	field, direction, hasDir := strings.Cut(raw, ":")
	field = strings.TrimSpace(field)
	if !hasDir {
		return field, "desc"
	}

	return field, strings.TrimSpace(direction)
}

func parseQueryDecimal(errs api.ValidationErrors, field, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}

	if !isValidDecimal(raw) {
		errs.Add(field, fmt.Sprintf("The %s field must be a number.", strings.ReplaceAll(field, "_", " ")))
		return ""
	}

	return raw
}

func isValidDecimal(s string) bool {
	if s == "" {
		return false
	}

	i := 0
	if s[0] == '-' || s[0] == '+' {
		i = 1
	}
	if i == len(s) {
		return false
	}

	seenDigit := false
	seenDot := false
	for ; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			seenDigit = true
			continue
		}
		if c == '.' && !seenDot {
			seenDot = true
			continue
		}
		return false
	}

	return seenDigit
}
