package handler

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/pages"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/partials"
)

var alertErrMessages = serviceErrorMessages{
	Forbidden:  "Staff or Admin permission is required to acknowledge or resolve alerts.",
	NotFound:   "Alert was not found.",
	Conflict:   "Alert has already transitioned to that status.",
	Validation: "Invalid alert filter or identifier.",
}

// AlertHandler serves the stock/forecast alerts workspace and acknowledge/resolve actions.
type AlertHandler struct {
	alertSvc *service.AlertService
	logger   *slog.Logger
}

// NewAlertHandler constructs an AlertHandler.
func NewAlertHandler(alertSvc *service.AlertService, logger *slog.Logger) *AlertHandler {
	return &AlertHandler{
		alertSvc: alertSvc,
		logger:   logger,
	}
}

// Index renders the Alerts page or, for table-targeted HTMX requests, only the AlertsTable partial.
func (h *AlertHandler) Index(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	rawStatus := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))
	filter := service.AlertFilter{
		Status:   store.AlertsStatus(rawStatus),
		Page:     parseInt32Query(r, "page", 1),
		PageSize: 25,
	}

	result, err := h.alertSvc.ListAlerts(r.Context(), actor, filter)
	if err != nil {
		respondServiceError(w, r, h.logger, err, alertErrMessages)
		return
	}

	canManage := canEditMasterData(actor.Role)
	if IsHTMX(r) && r.Header.Get("HX-Target") == "alerts-table-wrapper" {
		RenderPartial(w, r, h.logger, http.StatusOK, partials.AlertsTable(result, filter.Status, canManage))
		return
	}

	RenderPage(w, r, h.logger, "Alerts", pages.Alerts(result, filter.Status, canManage))
}

// Acknowledge transitions an OPEN alert to ACKNOWLEDGED (Admin or Staff only).
func (h *AlertHandler) Acknowledge(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	alertID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || alertID <= 0 {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Invalid alert ID.")
		return
	}

	updated, err := h.alertSvc.AcknowledgeAlert(r.Context(), actor, alertID)
	if err != nil {
		respondServiceError(w, r, h.logger, err, alertErrMessages)
		return
	}

	if !IsHTMX(r) {
		http.Redirect(w, r, "/alerts", http.StatusSeeOther)
		return
	}
	w.Header().Set("HX-Trigger", "alertsChanged")
	RenderOOBToast(w, r, h.logger, http.StatusOK, "success", "Acknowledged alert for "+updated.ProductSku+".")
}

// Resolve transitions an OPEN or ACKNOWLEDGED alert to RESOLVED (Admin or Staff only).
func (h *AlertHandler) Resolve(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	alertID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || alertID <= 0 {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Invalid alert ID.")
		return
	}

	updated, err := h.alertSvc.ResolveAlert(r.Context(), actor, alertID)
	if err != nil {
		respondServiceError(w, r, h.logger, err, alertErrMessages)
		return
	}

	if !IsHTMX(r) {
		http.Redirect(w, r, "/alerts", http.StatusSeeOther)
		return
	}
	w.Header().Set("HX-Trigger", "alertsChanged")
	RenderOOBToast(w, r, h.logger, http.StatusOK, "success", "Resolved alert for "+updated.ProductSku+".")
}
