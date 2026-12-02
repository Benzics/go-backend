package admin

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/munchdash/go-backend/internal/http/api"
	"github.com/munchdash/go-backend/internal/kitchen"
)

// ListMenus handles GET /api/admin/kitchens/{slug}/menus.
func (h *KitchenHandler) ListMenus(w http.ResponseWriter, r *http.Request) {
	kitchenSlug := strings.TrimSpace(chi.URLParam(r, "slug"))
	if kitchenSlug == "" {
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
		return
	}

	menus, err := h.kitchens.ListMenus(r.Context(), kitchenSlug)
	if err != nil {
		writeKitchenDomainError(w, r, err)
		return
	}
	if menus == nil {
		menus = []*kitchen.Menu{}
	}

	api.JSON(w, http.StatusOK, menus)
}

// StoreMenu handles POST /api/admin/kitchens/{slug}/menus.
func (h *KitchenHandler) StoreMenu(w http.ResponseWriter, r *http.Request) {
	kitchenSlug := strings.TrimSpace(chi.URLParam(r, "slug"))
	if kitchenSlug == "" {
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
		return
	}

	var in menuRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	params, errs := in.toCreateParams()
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	menu, err := h.kitchens.CreateMenu(r.Context(), kitchenSlug, params)
	if err != nil {
		writeKitchenDomainError(w, r, err)
		return
	}

	api.JSON(w, http.StatusCreated, menu)
}

// ShowMenu handles GET /api/admin/kitchens/{slug}/menus/{menuSlug}.
func (h *KitchenHandler) ShowMenu(w http.ResponseWriter, r *http.Request) {
	kitchenSlug := strings.TrimSpace(chi.URLParam(r, "slug"))
	menuSlug := strings.TrimSpace(chi.URLParam(r, "menuSlug"))
	if kitchenSlug == "" {
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
		return
	}
	if menuSlug == "" {
		api.Message(w, http.StatusNotFound, msgMenuNotFound)
		return
	}

	menu, err := h.kitchens.FindMenuBySlug(r.Context(), kitchenSlug, menuSlug)
	if err != nil {
		writeKitchenDomainError(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, menu)
}

// UpdateMenu handles PUT /api/admin/kitchens/{slug}/menus/{menuSlug}.
func (h *KitchenHandler) UpdateMenu(w http.ResponseWriter, r *http.Request) {
	kitchenSlug := strings.TrimSpace(chi.URLParam(r, "slug"))
	menuSlug := strings.TrimSpace(chi.URLParam(r, "menuSlug"))
	if kitchenSlug == "" {
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
		return
	}
	if menuSlug == "" {
		api.Message(w, http.StatusNotFound, msgMenuNotFound)
		return
	}

	var in menuRequest
	if err := api.DecodeAndValidate(w, r, &in); err != nil {
		api.Error(w, r, err)
		return
	}

	params, errs := in.toUpdateParams()
	if len(errs) > 0 {
		api.Error(w, r, errs)
		return
	}

	menu, err := h.kitchens.UpdateMenu(r.Context(), kitchenSlug, menuSlug, params)
	if err != nil {
		writeKitchenDomainError(w, r, err)
		return
	}

	api.JSON(w, http.StatusOK, menu)
}

// DestroyMenu handles DELETE /api/admin/kitchens/{slug}/menus/{menuSlug}.
func (h *KitchenHandler) DestroyMenu(w http.ResponseWriter, r *http.Request) {
	kitchenSlug := strings.TrimSpace(chi.URLParam(r, "slug"))
	menuSlug := strings.TrimSpace(chi.URLParam(r, "menuSlug"))
	if kitchenSlug == "" {
		api.Message(w, http.StatusNotFound, msgKitchenNotFound)
		return
	}
	if menuSlug == "" {
		api.Message(w, http.StatusNotFound, msgMenuNotFound)
		return
	}

	if err := h.kitchens.DeleteMenu(r.Context(), kitchenSlug, menuSlug); err != nil {
		writeKitchenDomainError(w, r, err)
		return
	}

	api.NoContent(w)
}

type menuRequest struct {
	Name        optionalString `json:"name"`
	Description optionalString `json:"description"`
	IsActive    optionalBool   `json:"is_active"`
}

func (req *menuRequest) toCreateParams() (kitchen.CreateMenuParams, api.ValidationErrors) {
	errs := api.ValidationErrors{}

	name := validateRequiredString(errs, "name", req.Name, 255)
	description := toKitchenNullable(validateNullableString(errs, "description", req.Description, 5000))
	isActivePtr := validateOptionalBool(errs, "is_active", req.IsActive)

	return kitchen.CreateMenuParams{
		Name:        name,
		Description: description.Value,
		IsActive:    isActivePtr != nil && *isActivePtr,
	}, errs
}

func (req *menuRequest) toUpdateParams() (kitchen.UpdateMenuParams, api.ValidationErrors) {
	errs := api.ValidationErrors{}

	params := kitchen.UpdateMenuParams{
		Description: toKitchenNullable(validateNullableString(errs, "description", req.Description, 5000)),
		IsActive:    validateOptionalBool(errs, "is_active", req.IsActive),
	}

	if req.Name.set {
		v := validateRequiredString(errs, "name", req.Name, 255)
		params.Name = &v
	}

	return params, errs
}
