package kitchen

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/munchdash/go-backend/internal/user"
)

// ModelType matches Laravel's auditable_type stored in the audits table.
const ModelType = `App\Models\Kitchen`

var (
	ErrNotFound                = errors.New("kitchen not found")
	ErrOwnerNotFound           = errors.New("kitchen owner not found")
	ErrMenuNotFound            = errors.New("menu not found")
	ErrProductNotFound         = errors.New("product not found")
	ErrInvalidMenus            = errors.New("one or more menus are invalid for this kitchen")
	ErrKYBNotFound             = errors.New("KYB submission not found")
	ErrBusinessAlreadyVerified = errors.New("kitchen business is already verified")
)

type BusinessVerificationStatus string

const (
	BusinessVerificationNotStarted   BusinessVerificationStatus = "not_started"
	BusinessVerificationUnregistered BusinessVerificationStatus = "unregistered"
	BusinessVerificationPending      BusinessVerificationStatus = "pending"
	BusinessVerificationApproved     BusinessVerificationStatus = "approved"
	BusinessVerificationRejected     BusinessVerificationStatus = "rejected"
)

type RegistrationType string

const (
	RegistrationSoleProprietorship      RegistrationType = "sole_proprietorship"
	RegistrationLimitedLiabilityCompany RegistrationType = "limited_liability_company"
)

func IsValidRegistrationType(v string) bool {
	switch RegistrationType(v) {
	case RegistrationSoleProprietorship, RegistrationLimitedLiabilityCompany:
		return true
	default:
		return false
	}
}

type KYBStatus string

const (
	KYBStatusPending  KYBStatus = "pending"
	KYBStatusApproved KYBStatus = "approved"
	KYBStatusRejected KYBStatus = "rejected"
)

func IsValidKYBStatus(v string) bool {
	switch KYBStatus(v) {
	case KYBStatusPending, KYBStatusApproved, KYBStatusRejected:
		return true
	default:
		return false
	}
}

// NullableField distinguishes an omitted field from one explicitly set to NULL or a value.
type NullableField[T any] struct {
	Set   bool
	Value *T
}

type Kitchen struct {
	ID                              int64                      `json:"id"`
	UserID                          int64                      `json:"user_id"`
	Name                            string                     `json:"name"`
	Slug                            *string                    `json:"slug"`
	Description                     *string                    `json:"description"`
	Address                         string                     `json:"address"`
	City                            *string                    `json:"city"`
	State                           *string                    `json:"state"`
	Latitude                        *string                    `json:"latitude"`
	Longitude                       *string                    `json:"longitude"`
	CoverPhoto                      *string                    `json:"cover_photo"`
	ProfilePhoto                    *string                    `json:"profile_photo"`
	IsActive                        bool                       `json:"is_active"`
	ProfileCompletedAt              *time.Time                 `json:"profile_completed_at"`
	BankName                        *string                    `json:"bank_name"`
	BankAccountName                 *string                    `json:"bank_account_name"`
	BankAccountNumber               *string                    `json:"bank_account_number"`
	PayoutCompletedAt               *time.Time                 `json:"payout_completed_at"`
	IsBusinessRegistered            bool                       `json:"is_business_registered"`
	BusinessVerificationStatus      BusinessVerificationStatus `json:"business_verification_status"`
	BusinessVerificationCompletedAt *time.Time                 `json:"business_verification_completed_at"`
	BusinessVerifiedAt              *time.Time                 `json:"business_verified_at"`
	CreatedAt                       time.Time                  `json:"created_at"`
	UpdatedAt                       time.Time                  `json:"updated_at"`
	User                            *user.User                 `json:"user,omitempty"`
	Audits                          *[]Audit                   `json:"audits,omitempty"`
	LatestKYB                       *KYBSubmission             `json:"latest_kyb,omitempty"`
}

// IsProfileComplete reports whether the kitchen has completed its onboarding profile.
func (k *Kitchen) IsProfileComplete() bool {
	return k != nil && k.ProfileCompletedAt != nil
}

// IsPayoutComplete reports whether the kitchen has completed its onboarding payout setup.
func (k *Kitchen) IsPayoutComplete() bool {
	return k != nil && k.PayoutCompletedAt != nil
}

// IsBusinessVerificationComplete reports whether the kitchen has completed the Verify Business onboarding step.
func (k *Kitchen) IsBusinessVerificationComplete() bool {
	return k != nil && k.BusinessVerificationCompletedAt != nil
}

// IsBusinessVerified reports whether an admin has approved the kitchen's CAC business registration
// so it can sell past the unregistered sales limit threshold.
func (k *Kitchen) IsBusinessVerified() bool {
	return k != nil && k.BusinessVerifiedAt != nil && k.BusinessVerificationStatus == BusinessVerificationApproved
}

type KYBSubmission struct {
	ID               int64            `json:"id"`
	KitchenID        int64            `json:"kitchen_id"`
	RegistrationType RegistrationType `json:"registration_type"`
	BNNumber         string           `json:"bn_number"`
	TIN              string           `json:"tin"`
	CACDocument      string           `json:"cac_document"`
	Status           KYBStatus        `json:"status"`
	RejectionReason  *string          `json:"rejection_reason"`
	ReviewedBy       *int64           `json:"reviewed_by"`
	ReviewedAt       *time.Time       `json:"reviewed_at"`
	CreatedAt        time.Time        `json:"created_at"`
	UpdatedAt        time.Time        `json:"updated_at"`
	Kitchen          *Kitchen         `json:"kitchen,omitempty"`
	Reviewer         *user.User       `json:"reviewer,omitempty"`
}

type Audit struct {
	ID            int64          `json:"id"`
	UserType      *string        `json:"user_type"`
	UserID        *int64         `json:"user_id"`
	Event         string         `json:"event"`
	AuditableType string         `json:"auditable_type"`
	AuditableID   int64          `json:"auditable_id"`
	OldValues     map[string]any `json:"old_values"`
	NewValues     map[string]any `json:"new_values"`
	URL           *string        `json:"url"`
	IPAddress     *string        `json:"ip_address"`
	UserAgent     *string        `json:"user_agent"`
	Tags          *string        `json:"tags"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
	User          *user.User     `json:"user"`
}

type AuditMetadata struct {
	UserID    *int64
	URL       string
	IPAddress string
	UserAgent string
}

type Menu struct {
	ID          int64      `json:"id"`
	KitchenID   int64      `json:"kitchen_id"`
	Name        string     `json:"name"`
	Slug        string     `json:"slug"`
	Description *string    `json:"description"`
	IsActive    bool       `json:"is_active"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	Kitchen     *Kitchen   `json:"kitchen,omitempty"`
	Products    *[]Product `json:"products,omitempty"`
}

type Product struct {
	ID                  int64     `json:"id"`
	KitchenID           int64     `json:"kitchen_id"`
	Name                string    `json:"name"`
	Slug                string    `json:"slug"`
	Description         *string   `json:"description"`
	Price               string    `json:"price"`
	Image1URL           *string   `json:"image_1_url"`
	Image2URL           *string   `json:"image_2_url"`
	Image3URL           *string   `json:"image_3_url"`
	IsAvailable         bool      `json:"is_available"`
	IsPickupAvailable   bool      `json:"is_pickup_available"`
	IsDeliveryAvailable bool      `json:"is_delivery_available"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
	Menus               *[]Menu   `json:"menus,omitempty"`
}

const maxSlugBaseLen = 240

// Slugify converts a display name into a URL-safe lowercase hyphenated slug.
func Slugify(input string) string {
	var b strings.Builder
	b.Grow(len(input))

	prevDash := true
	for _, r := range strings.ToLower(strings.TrimSpace(input)) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevDash = false
			continue
		}
		if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}

	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "item"
	}

	runes := []rune(slug)
	if len(runes) > maxSlugBaseLen {
		slug = strings.TrimRight(string(runes[:maxSlugBaseLen]), "-")
		if slug == "" {
			return "item"
		}
	}

	return slug
}

func candidateSlug(base string, attempt int) string {
	if attempt <= 1 {
		return base
	}
	return fmt.Sprintf("%s-%d", base, attempt)
}
