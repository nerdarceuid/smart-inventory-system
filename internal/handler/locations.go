package handler

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/pages"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/partials"
)

var locationErrMessages = serviceErrorMessages{
	Forbidden:  "Staff or Admin permission is required to modify locations.",
	NotFound:   "Location not found.",
	Conflict:   "A location with that code already exists.",
	Validation: "Invalid location details: provide code, name, and zone.",
}

// LocationHandler serves warehouse location master data views and CRUD endpoints.
type LocationHandler struct {
	locationSvc *service.LocationService
	logger      *slog.Logger
}

// NewLocationHandler constructs a LocationHandler.
func NewLocationHandler(locationSvc *service.LocationService, logger *slog.Logger) *LocationHandler {
	return &LocationHandler{
		locationSvc: locationSvc,
		logger:      logger,
	}
}

// Index renders the Locations page or, for table-targeted HTMX requests, the LocationsTable partial.
func (h *LocationHandler) Index(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	page := parseInt32Query(r, "page", 1)
	result, err := h.locationSvc.ListLocations(r.Context(), actor, page, 25)
	if err != nil {
		respondServiceError(w, r, h.logger, err, locationErrMessages)
		return
	}

	canEdit := canEditMasterData(actor.Role)
	if IsHTMX(r) && r.Header.Get("HX-Target") == "locations-table-wrapper" {
		RenderPartial(w, r, h.logger, http.StatusOK, partials.LocationsTable(result, canEdit))
		return
	}

	RenderPage(w, r, h.logger, "Locations", pages.Locations(result, canEdit))
}

// Create validates and creates a warehouse location record.
func (h *LocationHandler) Create(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Malformed form submission.")
		return
	}

	input := service.CreateLocationInput{
		Code: r.FormValue("code"),
		Name: r.FormValue("name"),
		Zone: r.FormValue("zone"),
	}
	if _, err := h.locationSvc.CreateLocation(r.Context(), actor, input); err != nil {
		respondServiceError(w, r, h.logger, err, locationErrMessages)
		return
	}

	h.renderTableWithToast(w, r, actor, "Location created.")
}

// Update validates and updates an existing warehouse location record.
func (h *LocationHandler) Update(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	locationID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || locationID <= 0 {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Invalid location ID.")
		return
	}
	if err := r.ParseForm(); err != nil {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Malformed form submission.")
		return
	}

	input := service.UpdateLocationInput{
		ID:   locationID,
		Code: r.FormValue("code"),
		Name: r.FormValue("name"),
		Zone: r.FormValue("zone"),
	}
	if _, err := h.locationSvc.UpdateLocation(r.Context(), actor, input); err != nil {
		respondServiceError(w, r, h.logger, err, locationErrMessages)
		return
	}

	h.renderTableWithToast(w, r, actor, "Location updated.")
}

func (h *LocationHandler) renderTableWithToast(w http.ResponseWriter, r *http.Request, actor service.Actor, msg string) {
	if !IsHTMX(r) {
		http.Redirect(w, r, "/locations", http.StatusSeeOther)
		return
	}

	result, err := h.locationSvc.ListLocations(r.Context(), actor, 1, 25)
	if err != nil {
		respondServiceError(w, r, h.logger, err, locationErrMessages)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err := partials.LocationsTable(result, canEditMasterData(actor.Role)).Render(r.Context(), w); err != nil {
		h.logger.Error("render locations table", slog.Any("error", err))
		return
	}
	if err := partials.ToastOOB("success", msg).Render(r.Context(), w); err != nil {
		h.logger.Error("render success toast", slog.Any("error", err))
	}
}
