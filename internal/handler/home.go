package handler

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/pages"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/partials"
)

// HomeHandler serves the warehouse KPI overview dashboard and live infrastructure status partial.
type HomeHandler struct {
	appEnv       string
	health       *HealthHandler
	dashboardSvc *service.DashboardService
	logger       *slog.Logger
}

// NewHomeHandler constructs a HomeHandler.
func NewHomeHandler(appEnv string, health *HealthHandler, dashboardSvc *service.DashboardService, logger *slog.Logger) *HomeHandler {
	return &HomeHandler{
		appEnv:       appEnv,
		health:       health,
		dashboardSvc: dashboardSvc,
		logger:       logger,
	}
}

// Index renders the main Warehouse Overview KPI dashboard (or partial on HX-Request).
func (h *HomeHandler) Index(w http.ResponseWriter, r *http.Request) {
	status := h.currentStatus(r)
	var overview service.DashboardOverview
	var canManageAlerts bool

	if actor, ok := service.ActorFromContext(r.Context()); ok {
		canManageAlerts = canEditMasterData(actor.Role)
		if h.dashboardSvc != nil {
			loaded, err := h.dashboardSvc.GetOverview(r.Context(), actor)
			if err != nil {
				h.logger.Error("load dashboard overview", slog.Any("error", err))
			} else {
				overview = loaded
			}
		}
	}

	RenderPage(w, r, h.logger, "Overview", pages.Home(overview, status, canManageAlerts))
}

// Status renders only the SystemStatus card partial for HTMX updates.
func (h *HomeHandler) Status(w http.ResponseWriter, r *http.Request) {
	status := h.currentStatus(r)
	RenderPartial(w, r, h.logger, http.StatusOK, partials.StatusCard(status))
}

func (h *HomeHandler) currentStatus(r *http.Request) partials.SystemStatus {
	var mysqlUp, valkeyUp bool
	if h.health != nil {
		mysqlUp, valkeyUp = h.health.probe(r.Context())
	}
	return partials.SystemStatus{
		AppEnv:    h.appEnv,
		MySQLUp:   mysqlUp,
		ValkeyUp:  valkeyUp,
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
	}
}
