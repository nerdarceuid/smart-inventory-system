package handler

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/nerdarceuid/smart-inventory-system/internal/view/pages"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/partials"
)

// HomeHandler serves the Phase 1 shell page and live status partial.
type HomeHandler struct {
	appEnv string
	health *HealthHandler
	logger *slog.Logger
}

// NewHomeHandler constructs a HomeHandler.
func NewHomeHandler(appEnv string, health *HealthHandler, logger *slog.Logger) *HomeHandler {
	return &HomeHandler{
		appEnv: appEnv,
		health: health,
		logger: logger,
	}
}

// Index renders the main shell view (or partial on HX-Request).
func (h *HomeHandler) Index(w http.ResponseWriter, r *http.Request) {
	status := h.currentStatus(r)
	RenderPage(w, r, h.logger, "Overview", pages.Home(status))
}

// Status renders only the SystemStatus card partial for HTMX updates.
func (h *HomeHandler) Status(w http.ResponseWriter, r *http.Request) {
	status := h.currentStatus(r)
	RenderPartial(w, r, h.logger, http.StatusOK, partials.StatusCard(status))
}

func (h *HomeHandler) currentStatus(r *http.Request) partials.SystemStatus {
	mysqlUp, valkeyUp := h.health.probe(r.Context())
	return partials.SystemStatus{
		AppEnv:    h.appEnv,
		MySQLUp:   mysqlUp,
		ValkeyUp:  valkeyUp,
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}
}
