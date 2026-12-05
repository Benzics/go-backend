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
	ErrNotFound        = errors.New("kitchen not found")
	ErrOwnerNotFound   = errors.New("kitchen owner not found")
	ErrMenuNotFound    = errors.New("menu not found")
	ErrProductNotFound = errors.New("product not found")
	ErrInvalidMenus    = errors.New("one or more menus are invalid for this kitchen")
)

// NullableField distinguishes an omitted field from one explicitly set to NULL or a value.
type NullableField[T any] struct {
	Set   bool
	Value *T
}

type Kitchen struct {
	ID                 int64      `json:"id"`
	UserID             int64      `json:"user_id"`
	Name               string     `json:"name"`
	Slug               *string    `json:"slug"`
	Description        *string    `json:"description"`
	Address            string     `json:"address"`
	City               *string    `json:"city"`
	State              *string    `json:"state"`
	Latitude           *string    `json:"latitude"`
	Longitude          *string    `json:"longitude"`
	CoverPhoto         *string    `json:"cover_photo"`
	ProfilePhoto       *string    `json:"profile_photo"`
	IsActive           bool       `json:"is_active"`
	ProfileCompletedAt *time.Time `json:"profile_completed_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	User               *user.User `json:"user,omitempty"`
	Audits             *[]Audit   `json:"audits,omitempty"`
}

// IsProfileComplete reports whether the kitchen has completed its onboarding profile.
func (k *Kitchen) IsProfileComplete() bool {
	return k != nil && k.ProfileCompletedAt != nil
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
