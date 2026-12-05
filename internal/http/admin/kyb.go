package admin

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/mail"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	msgKYBNotFound        = "KYB submission not found."
	msgKYBRetrieved       = "KYB submission retrieved successfully"
	msgKYBApproved        = "KYB submission approved successfully"
	msgKYBDisapproved     = "KYB submission disapproved successfully"
	msgInvalidKYBStatus   = "The status filter must be pending, approved, or rejected."
	maxKYBRejectionReason = 1000
)

type KYBStore interface {
	ListKYBSubmissions(ctx context.Context, params kitchen.KYBListParams) ([]*kitchen.KYBSubmission, int64, error)
	FindKYBByID(ctx context.Context, id int64) (*kitchen.KYBSubmission, error)
	ReviewKYB(ctx context.Context, id int64, params kitchen.ReviewKYBParams, audit kitchen.AuditMetadata) (*kitchen.KYBSubmission, error)
}

type MailSender interface {
	Send(ctx context.Context, msg mail.Message) error
}

type KYBHandlerOptions struct {
	KYB         KYBStore
	Mailer      MailSender
	CurrentUser func(context.Context) (*user.User, bool)
}

type KYBHandler struct {
	kyb         KYBStore
	mailer      MailSender
	currentUser func(context.Context) (*user.User, bool)
}

func NewKYBHandler(opts KYBHandlerOptions) (*KYBHandler, error) {
	if opts.KYB == nil {
		return nil, errors.New("admin kyb handler: KYB store is required")
	}
	if opts.Mailer == nil {
		return nil, errors.New("admin kyb handler: Mailer is required")
	}

	return &KYBHandler{
		kyb:         opts.KYB,
		mailer:      opts.Mailer,
		currentUser: opts.CurrentUser,
	}, nil
}

// List handles GET /api/admin/kyb.
func (h *KYBHandler) List(w http.ResponseWriter, r *http.Request) {
	page, perPage := api.ParsePagination(r, defaultPerPage, maxPerPage)
	q := r.URL.Query()
	search := strings.TrimSpace(q.Get("search"))
	status := strings.TrimSpace(q.Get("status"))
	sortField, sortDir := parseSort(q.Get("sort"))

	if status != "" && !kitchen.IsValidKYBStatus(status) {
		errs := api.ValidationErrors{}
		errs.Add("status", msgInvalidKYBStatus)
		api.Error(w, r, errs)
		return
	}

	items, total, err := h.kyb.ListKYBSubmissions(r.Context(), kitchen.KYBListParams{
		Search:        search,
		Status:        status,
		SortField:     sortField,
		SortDirection: sortDir,
		Page:          page,
		PerPage:       perPage,
	})
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, api.NewPage(r, items, total, page, perPage))
}

// Show handles GET /api/admin/kyb/{id}.
func (h *KYBHandler) Show(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		api.Message(w, http.StatusNotFound, msgKYBNotFound)
		return
	}

	item, err := h.kyb.FindKYBByID(r.Context(), id)
	if err != nil {
		writeKYBDomainError(w, r, err)
		return
	}

	writeSuccess(w, http.StatusOK, item, msgKYBRetrieved)
}

// Approve handles POST /api/admin/kyb/{id}/approve.
func (h *KYBHandler) Approve(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		api.Message(w, http.StatusNotFound, msgKYBNotFound)
		return
	}

	var reviewerID int64
	if h.currentUser != nil {
		if u, ok := h.currentUser(r.Context()); ok {
			reviewerID = u.ID
		}
	}

	updated, err := h.kyb.ReviewKYB(r.Context(), id, kitchen.ReviewKYBParams{
		Status:     kitchen.KYBStatusApproved,
		ReviewedBy: reviewerID,
	}, kybAuditMetadata(r, h.currentUser))
	if err != nil {
		writeKYBDomainError(w, r, err)
		return
	}

	h.notifyKYBDecision(r.Context(), updated)

	writeSuccess(w, http.StatusOK, updated, msgKYBApproved)
}

type disapproveKYBRequest struct {
	RejectionReason optionalString `json:"rejection_reason"`
}

// Disapprove handles POST /api/admin/kyb/{id}/disapprove.
func (h *KYBHandler) Disapprove(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		api.Message(w, http.StatusNotFound, msgKYBNotFound)
		return
	}

	var in disapproveKYBRequest
	if r.Body != nil {
		if err := api.DecodeAndValidate(w, r, &in); err != nil {
			api.Error(w, r, err)
			return
		}
	}

	var reason *string
	if in.RejectionReason.set && !in.RejectionReason.null {
		errs := api.ValidationErrors{}
		if in.RejectionReason.invalid {
			errs.Add("rejection_reason", "The rejection reason field must be a string.")
			api.Error(w, r, errs)
			return
		}
		trimmed := strings.TrimSpace(in.RejectionReason.value)
		if utf8.RuneCountInString(trimmed) > maxKYBRejectionReason {
			errs.Add("rejection_reason", "The rejection reason field must not be greater than 1000 characters.")
			api.Error(w, r, errs)
			return
		}
		if trimmed != "" {
			reason = &trimmed
		}
	}

	var reviewerID int64
	if h.currentUser != nil {
		if u, ok := h.currentUser(r.Context()); ok {
			reviewerID = u.ID
		}
	}

	updated, err := h.kyb.ReviewKYB(r.Context(), id, kitchen.ReviewKYBParams{
		Status:          kitchen.KYBStatusRejected,
		RejectionReason: reason,
		ReviewedBy:      reviewerID,
	}, kybAuditMetadata(r, h.currentUser))
	if err != nil {
		writeKYBDomainError(w, r, err)
		return
	}

	h.notifyKYBDecision(r.Context(), updated)

	writeSuccess(w, http.StatusOK, updated, msgKYBDisapproved)
}

func (h *KYBHandler) notifyKYBDecision(ctx context.Context, sub *kitchen.KYBSubmission) {
	if h.mailer == nil || sub == nil || sub.Kitchen == nil || sub.Kitchen.User == nil {
		return
	}

	to := strings.TrimSpace(sub.Kitchen.User.Email)
	if to == "" {
		return
	}

	var msg mail.Message
	switch sub.Status {
	case kitchen.KYBStatusApproved:
		msg = mail.KYBApprovedMessage(to, sub.Kitchen.User.Name, sub.Kitchen.Name)
	case kitchen.KYBStatusRejected:
		var reason string
		if sub.RejectionReason != nil {
			reason = *sub.RejectionReason
		}
		msg = mail.KYBDisapprovedMessage(to, sub.Kitchen.User.Name, sub.Kitchen.Name, reason)
	default:
		return
	}

	if err := h.mailer.Send(ctx, msg); err != nil {
		slog.ErrorContext(ctx, "failed to send KYB review notification email",
			"submission_id", sub.ID,
			"kitchen_id", sub.KitchenID,
			"status", sub.Status,
			"error", err,
		)
	}
}

func kybAuditMetadata(r *http.Request, currentUser func(context.Context) (*user.User, bool)) kitchen.AuditMetadata {
	var userID *int64
	if currentUser != nil {
		if u, ok := currentUser(r.Context()); ok && u != nil {
			uid := u.ID
			userID = &uid
		}
	}

	url := r.URL.RequestURI()
	if r.Host != "" {
		scheme := "http"
		if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
			scheme = "https"
		}
		url = scheme + "://" + r.Host + url
	}

	return kitchen.AuditMetadata{
		UserID:    userID,
		URL:       url,
		IPAddress: clientIP(r),
		UserAgent: r.UserAgent(),
	}
}

func writeKYBDomainError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, kitchen.ErrKYBNotFound):
		api.Message(w, http.StatusNotFound, msgKYBNotFound)
	case errors.Is(err, kitchen.ErrNotFound):
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
	default:
		api.Error(w, r, err)
	}
}
