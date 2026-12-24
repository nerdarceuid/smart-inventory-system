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

var supplierErrMessages = serviceErrorMessages{
	Forbidden:  "Staff or Admin permission is required to modify suppliers.",
	NotFound:   "Supplier not found.",
	Conflict:   "Supplier conflicts with an existing record.",
	Validation: "Invalid supplier details: provide a name, valid email, and non-negative lead time.",
}

// SupplierHandler serves supplier master data views and CRUD endpoints.
type SupplierHandler struct {
	supplierSvc *service.SupplierService
	logger      *slog.Logger
}

// NewSupplierHandler constructs a SupplierHandler.
func NewSupplierHandler(supplierSvc *service.SupplierService, logger *slog.Logger) *SupplierHandler {
	return &SupplierHandler{
		supplierSvc: supplierSvc,
		logger:      logger,
	}
}

// Index renders the Suppliers page or, for table-targeted HTMX requests, the SuppliersTable partial.
func (h *SupplierHandler) Index(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	page := parseInt32Query(r, "page", 1)
	result, err := h.supplierSvc.ListSuppliers(r.Context(), actor, page, 25)
	if err != nil {
		respondServiceError(w, r, h.logger, err, supplierErrMessages)
		return
	}

	canEdit := canEditMasterData(actor.Role)
	if IsHTMX(r) && r.Header.Get("HX-Target") == "suppliers-table-wrapper" {
		RenderPartial(w, r, h.logger, http.StatusOK, partials.SuppliersTable(result, canEdit))
		return
	}

	RenderPage(w, r, h.logger, "Suppliers", pages.Suppliers(result, canEdit))
}

// Create validates and creates a supplier record.
func (h *SupplierHandler) Create(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Malformed form submission.")
		return
	}

	leadTime, okLead := parseInt32Form(r.FormValue("default_lead_time_days"))
	if !okLead {
		respondServiceError(w, r, h.logger, service.ErrValidation, supplierErrMessages)
		return
	}

	input := service.CreateSupplierInput{
		Name:                r.FormValue("name"),
		ContactEmail:        r.FormValue("contact_email"),
		DefaultLeadTimeDays: leadTime,
	}
	if _, err := h.supplierSvc.CreateSupplier(r.Context(), actor, input); err != nil {
		respondServiceError(w, r, h.logger, err, supplierErrMessages)
		return
	}

	h.renderTableWithToast(w, r, actor, "Supplier created.")
}

// Update validates and updates an existing supplier record.
func (h *SupplierHandler) Update(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	supplierID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || supplierID <= 0 {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Invalid supplier ID.")
		return
	}
	if err := r.ParseForm(); err != nil {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Malformed form submission.")
		return
	}

	leadTime, okLead := parseInt32Form(r.FormValue("default_lead_time_days"))
	if !okLead {
		respondServiceError(w, r, h.logger, service.ErrValidation, supplierErrMessages)
		return
	}

	input := service.UpdateSupplierInput{
		ID:                  supplierID,
		Name:                r.FormValue("name"),
		ContactEmail:        r.FormValue("contact_email"),
		DefaultLeadTimeDays: leadTime,
	}
	if _, err := h.supplierSvc.UpdateSupplier(r.Context(), actor, input); err != nil {
		respondServiceError(w, r, h.logger, err, supplierErrMessages)
		return
	}

	h.renderTableWithToast(w, r, actor, "Supplier updated.")
}

func (h *SupplierHandler) renderTableWithToast(w http.ResponseWriter, r *http.Request, actor service.Actor, msg string) {
	if !IsHTMX(r) {
		http.Redirect(w, r, "/suppliers", http.StatusSeeOther)
		return
	}

	result, err := h.supplierSvc.ListSuppliers(r.Context(), actor, 1, 25)
	if err != nil {
		respondServiceError(w, r, h.logger, err, supplierErrMessages)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err := partials.SuppliersTable(result, canEditMasterData(actor.Role)).Render(r.Context(), w); err != nil {
		h.logger.Error("render suppliers table", slog.Any("error", err))
		return
	}
	if err := partials.ToastOOB("success", msg).Render(r.Context(), w); err != nil {
		h.logger.Error("render success toast", slog.Any("error", err))
	}
}
