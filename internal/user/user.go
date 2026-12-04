package user

import "time"

type Role string

const (
	RoleCustomer    Role = "customer"
	RoleAdmin       Role = "admin"
	RoleKitchen     Role = "kitchen"
	RoleRider       Role = "rider"
	RoleShareholder Role = "shareholder"
)

type Status string

const (
	StatusActive   Status = "active"
	StatusInactive Status = "inactive"
)

// ModelType is the tokenable_type stored on access tokens, kept identical to the Laravel model name.
const ModelType = `App\Models\User`

type User struct {
	ID                 int64      `json:"id"`
	Name               string     `json:"name"`
	Email              string     `json:"email"`
	Phone              *string    `json:"phone"`
	EmailVerifiedAt    *time.Time `json:"email_verified_at"`
	Password           string     `json:"-"`
	Role               Role       `json:"role"`
	Status             Status     `json:"status"`
	DeliveryStatus     *string    `json:"delivery_status"`
	OnboardingComplete bool       `json:"onboarding_complete"`
	RememberToken      *string    `json:"-"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

func (u *User) IsAdmin() bool {
	return u.Role == RoleAdmin
}

func (u *User) IsKitchen() bool {
	return u.Role == RoleKitchen
}

func (u *User) IsActive() bool {
	return u.Status == StatusActive
}

func (u *User) IsEmailVerified() bool {
	return u.EmailVerifiedAt != nil
}

func (u *User) CanAccessSystem() bool {
	return u.IsActive()
}

// CanUseVendorPasswordReset matches the Laravel vendor OTP reset role allowlist.
func (u *User) CanUseVendorPasswordReset() bool {
	return u.Role == RoleKitchen || u.Role == RoleRider || u.Role == RoleCustomer
}

// SearchResult contains only the fields needed by the admin combobox search.
type SearchResult struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}
