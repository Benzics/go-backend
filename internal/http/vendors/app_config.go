package vendors

import (
	"context"
	"errors"
	"net/http"

	"github.com/munchdash/go-backend/internal/http/api"
)

// AppConfigProvider retrieves application configuration settings as a key-value map.
type AppConfigProvider interface {
	AppConfig(ctx context.Context) (map[string]string, error)
}

type AppConfigHandlerOptions struct {
	Config AppConfigProvider
}

type AppConfigHandler struct {
	config AppConfigProvider
}

func NewAppConfigHandler(opts AppConfigHandlerOptions) (*AppConfigHandler, error) {
	if opts.Config == nil {
		return nil, errors.New("vendor app config handler: Config provider is required")
	}

	return &AppConfigHandler{config: opts.Config}, nil
}

// Show handles GET /api/vendor/app-config, returning settings as a flat key-value JSON object.
func (h *AppConfigHandler) Show(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.config.AppConfig(r.Context())
	if err != nil {
		api.Error(w, r, err)
		return
	}
	if cfg == nil {
		cfg = map[string]string{}
	}

	api.JSON(w, http.StatusOK, cfg)
}
