package admin_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/admin"
	"github.com/munchdash/go-backend/internal/kitchen"
	"github.com/munchdash/go-backend/internal/mail"
	"github.com/munchdash/go-backend/internal/user"
)

type fakeKYBMailer struct {
	sent   []mail.Message
	sendFn func(ctx context.Context, msg mail.Message) error
}

func (f *fakeKYBMailer) Send(ctx context.Context, msg mail.Message) error {
	f.sent = append(f.sent, msg)
	if f.sendFn != nil {
		return f.sendFn(ctx, msg)
	}
	return nil
}

type fakeKYBStore struct {
	listFn   func(ctx context.Context, params kitchen.KYBListParams) ([]*kitchen.KYBSubmission, int64, error)
	findFn   func(ctx context.Context, id int64) (*kitchen.KYBSubmission, error)
	reviewFn func(ctx context.Context, id int64, params kitchen.ReviewKYBParams, audit kitchen.AuditMetadata) (*kitchen.KYBSubmission, error)
}

func (f *fakeKYBStore) ListKYBSubmissions(ctx context.Context, params kitchen.KYBListParams) ([]*kitchen.KYBSubmission, int64, error) {
	return f.listFn(ctx, params)
}

func (f *fakeKYBStore) FindKYBByID(ctx context.Context, id int64) (*kitchen.KYBSubmission, error) {
	return f.findFn(ctx, id)
}

func (f *fakeKYBStore) ReviewKYB(ctx context.Context, id int64, params kitchen.ReviewKYBParams, audit kitchen.AuditMetadata) (*kitchen.KYBSubmission, error) {
	return f.reviewFn(ctx, id, params, audit)
}

func newKYBTestRouter(t *testing.T, store *fakeKYBStore, mailer admin.MailSender, actor *user.User) http.Handler {
	t.Helper()

	if mailer == nil {
		mailer = &fakeKYBMailer{}
	}

	h, err := admin.NewKYBHandler(admin.KYBHandlerOptions{
		KYB:    store,
		Mailer: mailer,
		CurrentUser: func(context.Context) (*user.User, bool) {
			if actor == nil {
				return nil, false
			}
			return actor, true
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	r := chi.NewRouter()
	r.Route("/api/admin/kyb", func(r chi.Router) {
		r.Get("/", h.List)
		r.Get("/{id}", h.Show)
		r.Post("/{id}/approve", h.Approve)
		r.Post("/{id}/disapprove", h.Disapprove)
	})
	return r
}

func TestAdminKYBHandler(t *testing.T) {
	adminUser := &user.User{
		ID:    1,
		Name:  "Admin User",
		Email: "admin@munchdash.com",
		Role:  user.RoleAdmin,
	}

	t.Run("lists KYB submissions with status filter and search", func(t *testing.T) {
		var captured kitchen.KYBListParams
		now := time.Now().UTC()

		store := &fakeKYBStore{
			listFn: func(_ context.Context, params kitchen.KYBListParams) ([]*kitchen.KYBSubmission, int64, error) {
				captured = params
				return []*kitchen.KYBSubmission{
					{
						ID:               12,
						KitchenID:        7,
						RegistrationType: kitchen.RegistrationLimitedLiabilityCompany,
						BNNumber:         "RC123456",
						TIN:              "12345678-0001",
						CACDocument:      "storage/kitchens/kyb/doc.pdf",
						Status:           kitchen.KYBStatusPending,
						CreatedAt:        now,
						UpdatedAt:        now,
					},
				}, 1, nil
			},
		}

		rec := doRequest(t, newKYBTestRouter(t, store, nil, adminUser), http.MethodGet, "/api/admin/kyb?status=pending&search=RC123&page=1&per_page=10", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if captured.Status != "pending" || captured.Search != "RC123" || captured.PerPage != 10 {
			t.Fatalf("unexpected params: %+v", captured)
		}

		var page struct {
			Data  []kitchen.KYBSubmission `json:"data"`
			Total int64                   `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if page.Total != 1 || len(page.Data) != 1 || page.Data[0].BNNumber != "RC123456" {
			t.Fatalf("unexpected page payload: %+v", page)
		}
	})

	t.Run("rejects invalid status query filter", func(t *testing.T) {
		store := &fakeKYBStore{}
		rec := doRequest(t, newKYBTestRouter(t, store, nil, adminUser), http.MethodGet, "/api/admin/kyb?status=invalid", nil)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("approves KYB submission, records reviewer ID, and emails kitchen owner", func(t *testing.T) {
		var captured kitchen.ReviewKYBParams
		now := time.Now().UTC()
		mailer := &fakeKYBMailer{}

		store := &fakeKYBStore{
			reviewFn: func(_ context.Context, id int64, params kitchen.ReviewKYBParams, audit kitchen.AuditMetadata) (*kitchen.KYBSubmission, error) {
				if id != 12 {
					t.Fatalf("id = %d, want 12", id)
				}
				captured = params
				if audit.UserID == nil || *audit.UserID != 1 {
					t.Fatalf("unexpected audit user: %v", audit.UserID)
				}
				return &kitchen.KYBSubmission{
					ID:         12,
					KitchenID:  7,
					Status:     kitchen.KYBStatusApproved,
					ReviewedBy: &adminUser.ID,
					ReviewedAt: &now,
					Kitchen: &kitchen.Kitchen{
						ID:   7,
						Name: "Mama Put Bistro",
						User: &user.User{
							ID:    22,
							Name:  "Ada Okafor",
							Email: "ada@mamaput.com",
						},
					},
				}, nil
			},
		}

		rec := doRequest(t, newKYBTestRouter(t, store, mailer, adminUser), http.MethodPost, "/api/admin/kyb/12/approve", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if captured.Status != kitchen.KYBStatusApproved || captured.ReviewedBy != 1 {
			t.Fatalf("unexpected review params: %+v", captured)
		}
		if len(mailer.sent) != 1 {
			t.Fatalf("sent %d emails, want 1", len(mailer.sent))
		}
		msg := mailer.sent[0]
		if len(msg.To) != 1 || msg.To[0] != "ada@mamaput.com" {
			t.Fatalf("To = %v, want [ada@mamaput.com]", msg.To)
		}
		if !strings.Contains(msg.Subject, "Approved") {
			t.Fatalf("unexpected subject: %q", msg.Subject)
		}
		if !strings.Contains(msg.Text, "Mama Put Bistro") || !strings.Contains(msg.Text, "Ada Okafor") {
			t.Fatalf("unexpected email text: %q", msg.Text)
		}
	})

	t.Run("disapproves KYB submission with optional rejection reason and emails kitchen owner", func(t *testing.T) {
		var captured kitchen.ReviewKYBParams
		mailer := &fakeKYBMailer{}
		store := &fakeKYBStore{
			reviewFn: func(_ context.Context, id int64, params kitchen.ReviewKYBParams, _ kitchen.AuditMetadata) (*kitchen.KYBSubmission, error) {
				captured = params
				return &kitchen.KYBSubmission{
					ID:              id,
					KitchenID:       7,
					Status:          kitchen.KYBStatusRejected,
					RejectionReason: params.RejectionReason,
					Kitchen: &kitchen.Kitchen{
						ID:   7,
						Name: "Mama Put Bistro",
						User: &user.User{
							ID:    22,
							Name:  "Ada Okafor",
							Email: "ada@mamaput.com",
						},
					},
				}, nil
			},
		}

		rec := doRequest(t, newKYBTestRouter(t, store, mailer, adminUser), http.MethodPost, "/api/admin/kyb/12/disapprove", map[string]any{
			"rejection_reason": "CAC document is blurry",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if captured.Status != kitchen.KYBStatusRejected || captured.RejectionReason == nil || *captured.RejectionReason != "CAC document is blurry" {
			t.Fatalf("unexpected review params: %+v", captured)
		}
		if len(mailer.sent) != 1 {
			t.Fatalf("sent %d emails, want 1", len(mailer.sent))
		}
		msg := mailer.sent[0]
		if len(msg.To) != 1 || msg.To[0] != "ada@mamaput.com" {
			t.Fatalf("To = %v, want [ada@mamaput.com]", msg.To)
		}
		if !strings.Contains(msg.Subject, "Disapproved") {
			t.Fatalf("unexpected subject: %q", msg.Subject)
		}
		if !strings.Contains(msg.Text, "CAC document is blurry") {
			t.Fatalf("email text missing rejection reason: %q", msg.Text)
		}
	})

	t.Run("disapproves KYB submission with empty body and sends email without reason section", func(t *testing.T) {
		mailer := &fakeKYBMailer{}
		store := &fakeKYBStore{
			reviewFn: func(_ context.Context, id int64, params kitchen.ReviewKYBParams, _ kitchen.AuditMetadata) (*kitchen.KYBSubmission, error) {
				if params.RejectionReason != nil {
					t.Fatalf("expected nil rejection_reason, got %v", *params.RejectionReason)
				}
				return &kitchen.KYBSubmission{
					ID:        id,
					KitchenID: 7,
					Status:    kitchen.KYBStatusRejected,
					Kitchen: &kitchen.Kitchen{
						ID:   7,
						Name: "Mama Put Bistro",
						User: &user.User{
							ID:    22,
							Name:  "Ada Okafor",
							Email: "ada@mamaput.com",
						},
					},
				}, nil
			},
		}

		req := httptest.NewRequest(http.MethodPost, "/api/admin/kyb/12/disapprove", strings.NewReader(""))
		rec := httptest.NewRecorder()
		newKYBTestRouter(t, store, mailer, adminUser).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if len(mailer.sent) != 1 {
			t.Fatalf("sent %d emails, want 1", len(mailer.sent))
		}
		if strings.Contains(mailer.sent[0].Text, "Reason for Disapproval") {
			t.Fatalf("unexpected reason section in text: %q", mailer.sent[0].Text)
		}
	})

	t.Run("returns 200 even if notification email delivery fails", func(t *testing.T) {
		mailer := &fakeKYBMailer{
			sendFn: func(context.Context, mail.Message) error {
				return errors.New("resend unavailable")
			},
		}
		store := &fakeKYBStore{
			reviewFn: func(_ context.Context, id int64, _ kitchen.ReviewKYBParams, _ kitchen.AuditMetadata) (*kitchen.KYBSubmission, error) {
				return &kitchen.KYBSubmission{
					ID:        id,
					KitchenID: 7,
					Status:    kitchen.KYBStatusApproved,
					Kitchen: &kitchen.Kitchen{
						ID:   7,
						Name: "Mama Put Bistro",
						User: &user.User{
							ID:    22,
							Name:  "Ada Okafor",
							Email: "ada@mamaput.com",
						},
					},
				}, nil
			},
		}

		rec := doRequest(t, newKYBTestRouter(t, store, mailer, adminUser), http.MethodPost, "/api/admin/kyb/12/approve", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if len(mailer.sent) != 1 {
			t.Fatalf("expected mailer.Send to be attempted once, got %d", len(mailer.sent))
		}
	})

	t.Run("returns 404 when KYB submission is not found and does not send email", func(t *testing.T) {
		mailer := &fakeKYBMailer{}
		store := &fakeKYBStore{
			reviewFn: func(_ context.Context, _ int64, _ kitchen.ReviewKYBParams, _ kitchen.AuditMetadata) (*kitchen.KYBSubmission, error) {
				return nil, kitchen.ErrKYBNotFound
			},
		}

		rec := doRequest(t, newKYBTestRouter(t, store, mailer, adminUser), http.MethodPost, "/api/admin/kyb/999/approve", nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404; body=%s", rec.Code, rec.Body.String())
		}
		if len(mailer.sent) != 0 {
			t.Fatalf("sent %d emails, want 0", len(mailer.sent))
		}
	})

	t.Run("requires mailer in NewKYBHandler", func(t *testing.T) {
		_, err := admin.NewKYBHandler(admin.KYBHandlerOptions{
			KYB: &fakeKYBStore{},
		})
		if err == nil {
			t.Fatal("expected error when Mailer is nil")
		}
	})
}
