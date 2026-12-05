package kitchen

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/munchdash/go-backend/internal/user"
)

const kybSelectColumns = `
	s.id, s.kitchen_id, s.registration_type, s.bn_number, s.tin, s.cac_document,
	s.status, s.rejection_reason, s.reviewed_by, s.reviewed_at, s.created_at, s.updated_at`

const kybReturningColumns = `
	id, kitchen_id, registration_type, bn_number, tin, cac_document,
	status, rejection_reason, reviewed_by, reviewed_at, created_at, updated_at`

const reviewerSelectColumns = `
	r.id, r.name, r.email, r.phone, r.email_verified_at, r.role, r.status,
	r.delivery_status, r.onboarding_complete, r.created_at, r.updated_at`

var kybSortColumns = map[string]string{
	"id":                "s.id",
	"status":            "s.status",
	"registration_type": "s.registration_type",
	"bn_number":         "s.bn_number",
	"created_at":        "s.created_at",
	"reviewed_at":       "s.reviewed_at",
}

type SubmitKYBParams struct {
	RegistrationType RegistrationType
	BNNumber         string
	TIN              string
	CACDocument      string
}

type KYBListParams struct {
	Search        string
	Status        string
	SortField     string
	SortDirection string
	Page          int
	PerPage       int
}

type ReviewKYBParams struct {
	Status          KYBStatus
	RejectionReason *string
	ReviewedBy      int64
}

// MarkBusinessUnregisteredByUserID marks the vendor's Verify Business onboarding step complete
// as an unregistered business. Vendors can later return and submit CAC registration details.
func (r *Repository) MarkBusinessUnregisteredByUserID(ctx context.Context, userID int64, audit AuditMetadata) (*Kitchen, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin mark business unregistered tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	existing, err := scanKitchen(tx.QueryRow(ctx,
		`SELECT `+kitchenReturningColumns+`
		 FROM kitchens
		 WHERE user_id = $1
		 ORDER BY id ASC
		 LIMIT 1
		 FOR UPDATE`,
		userID,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find vendor kitchen for business verification: %w", err)
	}

	if existing.IsBusinessVerified() {
		return nil, ErrBusinessAlreadyVerified
	}

	updated, err := scanKitchen(tx.QueryRow(ctx, `
		UPDATE kitchens
		SET is_business_registered = FALSE,
		    business_verification_status = $1,
		    business_verification_completed_at = COALESCE(business_verification_completed_at, NOW()),
		    business_verified_at = NULL,
		    updated_at = NOW()
		WHERE id = $2
		RETURNING `+kitchenReturningColumns,
		BusinessVerificationUnregistered, existing.ID,
	))
	if err != nil {
		return nil, fmt.Errorf("mark kitchen unregistered: %w", err)
	}

	if audit.UserID == nil {
		uid := userID
		audit.UserID = &uid
	}
	oldValues, newValues := diffKitchenAudit(existing, updated)
	if len(newValues) > 0 {
		if err := insertAudit(ctx, tx, "updated", updated.ID, oldValues, newValues, audit); err != nil {
			return nil, err
		}
	}

	latestKYB, err := r.findLatestKYBByKitchenID(ctx, tx, updated.ID)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit mark business unregistered tx: %w", err)
	}

	updated.LatestKYB = latestKYB
	return updated, nil
}

// SubmitKYBByUserID records a kitchen's CAC business registration submission for admin review
// and marks the onboarding step as complete. If a pending submission already exists for the kitchen,
// it is updated in place and its previous document path is returned for post-commit cleanup.
func (r *Repository) SubmitKYBByUserID(ctx context.Context, userID int64, params SubmitKYBParams, audit AuditMetadata) (*Kitchen, *KYBSubmission, []string, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("begin submit kyb tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	existing, err := scanKitchen(tx.QueryRow(ctx,
		`SELECT `+kitchenReturningColumns+`
		 FROM kitchens
		 WHERE user_id = $1
		 ORDER BY id ASC
		 LIMIT 1
		 FOR UPDATE`,
		userID,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, nil, fmt.Errorf("find vendor kitchen for kyb submit: %w", err)
	}

	if existing.IsBusinessVerified() {
		return nil, nil, nil, ErrBusinessAlreadyVerified
	}

	var replacedPaths []string

	var (
		existingPendingID  int64
		existingPendingDoc string
	)
	err = tx.QueryRow(ctx, `
		SELECT id, cac_document
		FROM kitchen_kyb_submissions
		WHERE kitchen_id = $1 AND status = $2
		ORDER BY id DESC
		LIMIT 1
		FOR UPDATE`,
		existing.ID, KYBStatusPending,
	).Scan(&existingPendingID, &existingPendingDoc)

	var submission *KYBSubmission
	switch {
	case err == nil:
		submission, err = scanKYBSubmission(tx.QueryRow(ctx, `
			UPDATE kitchen_kyb_submissions
			SET registration_type = $1,
			    bn_number = $2,
			    tin = $3,
			    cac_document = $4,
			    rejection_reason = NULL,
			    reviewed_by = NULL,
			    reviewed_at = NULL,
			    updated_at = NOW()
			WHERE id = $5
			RETURNING `+kybReturningColumns,
			params.RegistrationType, params.BNNumber, params.TIN, params.CACDocument, existingPendingID,
		))
		if err != nil {
			return nil, nil, nil, fmt.Errorf("update pending kyb submission: %w", err)
		}
		if existingPendingDoc != "" && existingPendingDoc != params.CACDocument {
			replacedPaths = append(replacedPaths, existingPendingDoc)
		}
	case errors.Is(err, pgx.ErrNoRows):
		submission, err = scanKYBSubmission(tx.QueryRow(ctx, `
			INSERT INTO kitchen_kyb_submissions (
				kitchen_id, registration_type, bn_number, tin, cac_document, status
			)
			VALUES ($1, $2, $3, $4, $5, $6)
			RETURNING `+kybReturningColumns,
			existing.ID, params.RegistrationType, params.BNNumber, params.TIN, params.CACDocument, KYBStatusPending,
		))
		if err != nil {
			return nil, nil, nil, fmt.Errorf("insert kyb submission: %w", err)
		}
	default:
		return nil, nil, nil, fmt.Errorf("check pending kyb submission: %w", err)
	}

	updated, err := scanKitchen(tx.QueryRow(ctx, `
		UPDATE kitchens
		SET is_business_registered = TRUE,
		    business_verification_status = $1,
		    business_verification_completed_at = COALESCE(business_verification_completed_at, NOW()),
		    business_verified_at = NULL,
		    updated_at = NOW()
		WHERE id = $2
		RETURNING `+kitchenReturningColumns,
		BusinessVerificationPending, existing.ID,
	))
	if err != nil {
		return nil, nil, nil, fmt.Errorf("update kitchen kyb status: %w", err)
	}

	if audit.UserID == nil {
		uid := userID
		audit.UserID = &uid
	}
	oldValues, newValues := diffKitchenAudit(existing, updated)
	if len(newValues) > 0 {
		if err := insertAudit(ctx, tx, "updated", updated.ID, oldValues, newValues, audit); err != nil {
			return nil, nil, nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, nil, nil, fmt.Errorf("commit submit kyb tx: %w", err)
	}

	updated.LatestKYB = submission
	return updated, submission, replacedPaths, nil
}

// ListKYBSubmissions returns paginated KYB submissions with kitchen, owner, and reviewer eager-loaded.
func (r *Repository) ListKYBSubmissions(ctx context.Context, params KYBListParams) ([]*KYBSubmission, int64, error) {
	page := max(params.Page, 1)
	perPage := max(params.PerPage, 1)
	search := strings.TrimSpace(params.Search)
	status := strings.TrimSpace(params.Status)

	var (
		conditions []string
		args       []any
	)

	if status != "" {
		args = append(args, status)
		conditions = append(conditions, fmt.Sprintf("s.status = $%d", len(args)))
	}

	if search != "" {
		args = append(args, likePattern(search))
		p := len(args)
		conditions = append(conditions, fmt.Sprintf(`(
			k.name ILIKE $%d ESCAPE '\'
			OR u.name ILIKE $%d ESCAPE '\'
			OR u.email ILIKE $%d ESCAPE '\'
			OR s.bn_number ILIKE $%d ESCAPE '\'
			OR s.tin ILIKE $%d ESCAPE '\'
		)`, p, p, p, p, p))
	}

	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}

	const fromClause = `
		FROM kitchen_kyb_submissions s
		JOIN kitchens k ON k.id = s.kitchen_id
		JOIN users u ON u.id = k.user_id
		LEFT JOIN users r ON r.id = s.reviewed_by`

	var total int64
	if err := r.db.QueryRow(ctx, `SELECT COUNT(*) `+fromClause+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count kyb submissions: %w", err)
	}

	offset := int64(page-1) * int64(perPage)
	if total == 0 || offset >= total {
		return []*KYBSubmission{}, total, nil
	}

	limitPlaceholder := len(args) + 1
	offsetPlaceholder := len(args) + 2
	query := fmt.Sprintf(
		`SELECT %s, %s, %s, %s %s%s ORDER BY %s LIMIT $%d OFFSET $%d`,
		kybSelectColumns,
		kitchenSelectColumns,
		ownerSelectColumns,
		reviewerSelectColumns,
		fromClause,
		where,
		kybOrderByClause(params.SortField, params.SortDirection),
		limitPlaceholder,
		offsetPlaceholder,
	)
	args = append(args, perPage, offset)

	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list kyb submissions: %w", err)
	}
	defer rows.Close()

	items := make([]*KYBSubmission, 0, perPage)
	for rows.Next() {
		item, err := scanKYBSubmissionWithRelations(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan kyb submission: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list kyb submissions rows: %w", err)
	}

	return items, total, nil
}

// FindKYBByID returns a single KYB submission with kitchen, owner, and reviewer eager-loaded.
func (r *Repository) FindKYBByID(ctx context.Context, id int64) (*KYBSubmission, error) {
	item, err := scanKYBSubmissionWithRelations(r.db.QueryRow(ctx,
		`SELECT `+kybSelectColumns+`, `+kitchenSelectColumns+`, `+ownerSelectColumns+`, `+reviewerSelectColumns+`
		 FROM kitchen_kyb_submissions s
		 JOIN kitchens k ON k.id = s.kitchen_id
		 JOIN users u ON u.id = k.user_id
		 LEFT JOIN users r ON r.id = s.reviewed_by
		 WHERE s.id = $1`,
		id,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrKYBNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find kyb submission by id: %w", err)
	}
	return item, nil
}

// ReviewKYB approves or disapproves (rejects) a KYB submission and synchronizes the kitchen's verification state.
func (r *Repository) ReviewKYB(ctx context.Context, id int64, params ReviewKYBParams, audit AuditMetadata) (*KYBSubmission, error) {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin review kyb tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	existingSub, err := scanKYBSubmission(tx.QueryRow(ctx,
		`SELECT `+kybReturningColumns+`
		 FROM kitchen_kyb_submissions
		 WHERE id = $1
		 FOR UPDATE`,
		id,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrKYBNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find kyb submission for review: %w", err)
	}

	existingKitchen, err := scanKitchenWithUser(tx.QueryRow(ctx,
		`SELECT `+kitchenSelectColumns+`, `+ownerSelectColumns+`
		 FROM kitchens k
		 JOIN users u ON u.id = k.user_id
		 WHERE k.id = $1
		 FOR UPDATE OF k`,
		existingSub.KitchenID,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find kitchen for kyb review: %w", err)
	}

	var reason *string
	if params.Status == KYBStatusRejected && params.RejectionReason != nil {
		trimmed := strings.TrimSpace(*params.RejectionReason)
		if trimmed != "" {
			reason = &trimmed
		}
	}

	updatedSub, err := scanKYBSubmission(tx.QueryRow(ctx, `
		UPDATE kitchen_kyb_submissions
		SET status = $1,
		    rejection_reason = $2,
		    reviewed_by = $3,
		    reviewed_at = NOW(),
		    updated_at = NOW()
		WHERE id = $4
		RETURNING `+kybReturningColumns,
		params.Status, reason, params.ReviewedBy, existingSub.ID,
	))
	if err != nil {
		return nil, fmt.Errorf("update kyb submission review: %w", err)
	}

	var updatedKitchen *Kitchen
	if params.Status == KYBStatusApproved {
		updatedKitchen, err = scanKitchen(tx.QueryRow(ctx, `
			UPDATE kitchens
			SET is_business_registered = TRUE,
			    business_verification_status = $1,
			    business_verification_completed_at = COALESCE(business_verification_completed_at, NOW()),
			    business_verified_at = NOW(),
			    updated_at = NOW()
			WHERE id = $2
			RETURNING `+kitchenReturningColumns,
			BusinessVerificationApproved, existingKitchen.ID,
		))
	} else {
		updatedKitchen, err = scanKitchen(tx.QueryRow(ctx, `
			UPDATE kitchens
			SET business_verification_status = $1,
			    business_verified_at = NULL,
			    updated_at = NOW()
			WHERE id = $2
			RETURNING `+kitchenReturningColumns,
			BusinessVerificationRejected, existingKitchen.ID,
		))
	}
	if err != nil {
		return nil, fmt.Errorf("update kitchen after kyb review: %w", err)
	}

	oldValues, newValues := diffKitchenAudit(existingKitchen, updatedKitchen)
	if len(newValues) > 0 {
		if err := insertAudit(ctx, tx, "updated", updatedKitchen.ID, oldValues, newValues, audit); err != nil {
			return nil, err
		}
	}

	var reviewer *user.User
	if params.ReviewedBy > 0 {
		rev, err := findOwner(ctx, tx, params.ReviewedBy)
		if err == nil {
			reviewer = rev
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit review kyb tx: %w", err)
	}

	updatedKitchen.User = existingKitchen.User
	updatedSub.Kitchen = updatedKitchen
	updatedSub.Reviewer = reviewer
	return updatedSub, nil
}

func (r *Repository) findLatestKYBByKitchenID(ctx context.Context, q queryRower, kitchenID int64) (*KYBSubmission, error) {
	sub, err := scanKYBSubmission(q.QueryRow(ctx,
		`SELECT `+kybReturningColumns+`
		 FROM kitchen_kyb_submissions
		 WHERE kitchen_id = $1
		 ORDER BY id DESC
		 LIMIT 1`,
		kitchenID,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find latest kyb by kitchen id: %w", err)
	}
	return sub, nil
}

func kybOrderByClause(field, direction string) string {
	col, ok := kybSortColumns[strings.ToLower(strings.TrimSpace(field))]
	if !ok {
		return "s.created_at DESC, s.id DESC"
	}

	var dir string
	switch strings.ToLower(strings.TrimSpace(direction)) {
	case "asc":
		dir = "ASC"
	case "desc":
		dir = "DESC"
	default:
		return "s.created_at DESC, s.id DESC"
	}

	if col == "s.id" {
		return "s.id " + dir
	}

	return col + " " + dir + ", s.id DESC"
}

func scanKYBSubmission(row pgx.Row) (*KYBSubmission, error) {
	var s KYBSubmission
	err := row.Scan(
		&s.ID, &s.KitchenID, &s.RegistrationType, &s.BNNumber, &s.TIN, &s.CACDocument,
		&s.Status, &s.RejectionReason, &s.ReviewedBy, &s.ReviewedAt, &s.CreatedAt, &s.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

func scanKYBSubmissionWithRelations(row pgx.Row) (*KYBSubmission, error) {
	var (
		s         KYBSubmission
		k         Kitchen
		u         user.User
		rID       *int64
		rName     *string
		rEmail    *string
		rPhone    *string
		rVerified *time.Time
		rRole     *user.Role
		rStatus   *user.Status
		rDelivery *string
		rOnboard  *bool
		rCreated  *time.Time
		rUpdated  *time.Time
	)

	err := row.Scan(
		&s.ID, &s.KitchenID, &s.RegistrationType, &s.BNNumber, &s.TIN, &s.CACDocument,
		&s.Status, &s.RejectionReason, &s.ReviewedBy, &s.ReviewedAt, &s.CreatedAt, &s.UpdatedAt,
		&k.ID, &k.UserID, &k.Name, &k.Slug, &k.Description, &k.Address, &k.City, &k.State,
		&k.Latitude, &k.Longitude, &k.CoverPhoto, &k.ProfilePhoto, &k.IsActive,
		&k.ProfileCompletedAt, &k.BankName, &k.BankAccountName, &k.BankAccountNumber,
		&k.PayoutCompletedAt, &k.IsBusinessRegistered, &k.BusinessVerificationStatus,
		&k.BusinessVerificationCompletedAt, &k.BusinessVerifiedAt, &k.CreatedAt, &k.UpdatedAt,
		&u.ID, &u.Name, &u.Email, &u.Phone, &u.EmailVerifiedAt, &u.Role, &u.Status,
		&u.DeliveryStatus, &u.OnboardingComplete, &u.CreatedAt, &u.UpdatedAt,
		&rID, &rName, &rEmail, &rPhone, &rVerified, &rRole, &rStatus,
		&rDelivery, &rOnboard, &rCreated, &rUpdated,
	)
	if err != nil {
		return nil, err
	}

	k.User = &u
	s.Kitchen = &k

	if rID != nil && rName != nil && rEmail != nil && rRole != nil && rStatus != nil && rOnboard != nil && rCreated != nil && rUpdated != nil {
		s.Reviewer = &user.User{
			ID:                 *rID,
			Name:               *rName,
			Email:              *rEmail,
			Phone:              rPhone,
			EmailVerifiedAt:    rVerified,
			Role:               *rRole,
			Status:             *rStatus,
			DeliveryStatus:     rDelivery,
			OnboardingComplete: *rOnboard,
			CreatedAt:          *rCreated,
			UpdatedAt:          *rUpdated,
		}
	}

	return &s, nil
}
