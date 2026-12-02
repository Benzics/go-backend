package admin

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/user"
)

const (
	searchLimit = 10

	msgUserNotFound     = "User not found."
	msgCannotDeleteSelf = "You cannot delete your own account."
)

type UserStore interface {
	List(ctx context.Context, params user.ListParams) ([]*user.User, int64, error)
	Create(ctx context.Context, params user.CreateParams) (*user.User, error)
	Update(ctx context.Context, id int64, params user.UpdateParams) (*user.User, error)
	Delete(ctx context.Context, id int64) error
	Search(ctx context.Context, query string, limit int) ([]user.SearchResult, error)
}

type UserHandlerOptions struct {
	Users       UserStore
	CurrentUser func(context.Context) (*user.User, bool)
	BcryptCost  int
}

type UserHandler struct {
	users       UserStore
	currentUser func(context.Context) (*user.User, bool)
	bcryptCost  int
}

func NewUserHandler(opts UserHandlerOptions) (*UserHandler, error) {
	if opts.Users == nil {
		return nil, errors.New("admin user handler: Users store is required")
	}
	if opts.CurrentUser == nil {
		return nil, errors.New("admin user handler: CurrentUser resolver is required")
	}

	cost := opts.BcryptCost
	if cost <= 0 {
		cost = bcrypt.DefaultCost
	}

	return &UserHandler{
		users:       opts.Users,
		currentUser: opts.CurrentUser,
		bcryptCost:  cost,
	}, nil
}

// List handles GET /api/admin/users.
func (h *UserHandler) List(w http.ResponseWriter, r *http.Request) {
	page, perPage := api.ParsePagination(r, defaultPerPage, maxPerPage)
	search := strings.TrimSpace(r.URL.Query().Get("search"))
	sortField, sortDir := parseSort(r.URL.Query().Get("sort"))

	users, total, err := h.users.List(r.Context(), user.ListParams{
		Search:        search,
		SortField:     sortField,
		SortDirection: sortDir,
		Page:          page,
		PerPage:       perPage,
	})
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, api.NewPage(r, users, total, page, perPage))
}

type storeUserRequest struct {
	Name     string      `json:"name" validate:"required,max=255"`
	Email    string      `json:"email" validate:"required,email,max=255"`
	Phone    *string     `json:"phone" validate:"omitempty,max=20"`
	Password string      `json:"password" validate:"required,min=6,max=72"`
	Role     user.Role   `json:"role" validate:"required,oneof=customer admin kitchen rider shareholder"`
	Status   user.Status `json:"status" validate:"omitempty,oneof=active inactive"`
}

// Store handles POST /api/admin/users/add.
func (h *UserHandler) Store(w http.ResponseWriter, r *http.Request) {
	var in storeUserRequest
	errs, err := decodeAndCollectValidation(w, r, &in)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	name := strings.TrimSpace(in.Name)
	if name == "" && len(errs["name"]) == 0 {
		errs.Add("name", "The name field is required.")
	}
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	var phone *string
	if in.Phone != nil {
		trimmed := strings.TrimSpace(*in.Phone)
		if trimmed != "" {
			phone = &trimmed
		}
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), h.bcryptCost)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	u, err := h.users.Create(r.Context(), user.CreateParams{
		Name:         name,
		Email:        normalizeEmail(in.Email),
		Phone:        phone,
		PasswordHash: string(hash),
		Role:         in.Role,
		Status:       in.Status,
	})
	if errors.Is(err, user.ErrEmailTaken) {
		api.Error(w, r, api.ValidationErrors{"email": {msgEmailTaken}})
		return
	}
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusCreated, u)
}

type updateUserRequest struct {
	Name     *string      `json:"name" validate:"omitnil,max=255"`
	Email    *string      `json:"email" validate:"omitnil,email,max=255"`
	Phone    *string      `json:"phone" validate:"omitempty,max=20"`
	Password string       `json:"password" validate:"omitempty,min=6,max=72"`
	Role     *user.Role   `json:"role" validate:"omitnil,oneof=customer admin kitchen rider shareholder"`
	Status   *user.Status `json:"status" validate:"omitnil,oneof=active inactive"`
}

// Update handles PUT /api/admin/users/{id}.
func (h *UserHandler) Update(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		api.Message(w, http.StatusNotFound, msgUserNotFound)
		return
	}

	var in updateUserRequest
	errs, err := decodeAndCollectValidation(w, r, &in)
	if err != nil {
		api.Error(w, r, err)
		return
	}

	params := user.UpdateParams{
		Role:   in.Role,
		Status: in.Status,
	}

	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if name == "" {
			errs.Add("name", "The name field is required.")
		} else {
			params.Name = &name
		}
	}

	if in.Email != nil {
		email := normalizeEmail(*in.Email)
		if email == "" {
			errs["email"] = []string{"The email field is required."}
		} else {
			params.Email = &email
		}
	}

	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	if in.Phone != nil {
		phone := strings.TrimSpace(*in.Phone)
		params.Phone = &phone
	}

	if in.Password != "" {
		hash, err := bcrypt.GenerateFromPassword([]byte(in.Password), h.bcryptCost)
		if err != nil {
			api.Error(w, r, err)
			return
		}
		hashed := string(hash)
		params.PasswordHash = &hashed
	}

	u, err := h.users.Update(r.Context(), id, params)
	if errors.Is(err, user.ErrNotFound) {
		api.Message(w, http.StatusNotFound, msgUserNotFound)
		return
	}
	if errors.Is(err, user.ErrEmailTaken) {
		api.Error(w, r, api.ValidationErrors{"email": {msgEmailTaken}})
		return
	}
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, u)
}

// Destroy handles DELETE /api/admin/users/{id}.
func (h *UserHandler) Destroy(w http.ResponseWriter, r *http.Request) {
	id, ok := parseURLID(r, "id")
	if !ok {
		api.Message(w, http.StatusNotFound, msgUserNotFound)
		return
	}

	currentUser, ok := h.currentUser(r.Context())
	if !ok {
		api.Unauthenticated(w)
		return
	}
	if currentUser.ID == id {
		api.Message(w, http.StatusForbidden, msgCannotDeleteSelf)
		return
	}

	err := h.users.Delete(r.Context(), id)
	if errors.Is(err, user.ErrNotFound) {
		api.Message(w, http.StatusNotFound, msgUserNotFound)
		return
	}
	if err != nil {
		api.Error(w, r, err)
		return
	}

	api.NoContent(w)
}

// Search handles GET /api/admin/users/search?q=...
func (h *UserHandler) Search(w http.ResponseWriter, r *http.Request) {
	query := strings.TrimSpace(r.URL.Query().Get("q"))
	if query == "" {
		api.JSON(w, http.StatusOK, []user.SearchResult{})
		return
	}

	results, err := h.users.Search(r.Context(), query, searchLimit)
	if err != nil {
		api.Error(w, r, err)
		return
	}
	if results == nil {
		results = []user.SearchResult{}
	}

	api.JSON(w, http.StatusOK, results)
}

func decodeAndCollectValidation(w http.ResponseWriter, r *http.Request, dst any) (api.ValidationErrors, error) {
	err := api.DecodeAndValidate(w, r, dst)
	if err == nil {
		return api.ValidationErrors{}, nil
	}

	var errs api.ValidationErrors
	if errors.As(err, &errs) {
		return errs, nil
	}

	return nil, err
}
