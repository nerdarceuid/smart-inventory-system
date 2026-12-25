package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/pages"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/partials"
)

var productErrMessages = serviceErrorMessages{
	Forbidden:  "Staff or Admin permission is required to modify products.",
	NotFound:   "Product SKU not found.",
	Conflict:   "A product with that SKU already exists.",
	Validation: "Invalid product details: check required fields, supplier/location, and non-negative values.",
}

// ProductHandler serves the live inventory workspace and product catalog CRUD endpoints.
type ProductHandler struct {
	productSvc  *service.ProductService
	supplierSvc *service.SupplierService
	locationSvc *service.LocationService
	logger      *slog.Logger
}

// NewProductHandler constructs a ProductHandler.
func NewProductHandler(productSvc *service.ProductService, supplierSvc *service.SupplierService, locationSvc *service.LocationService, logger *slog.Logger) *ProductHandler {
	return &ProductHandler{
		productSvc:  productSvc,
		supplierSvc: supplierSvc,
		locationSvc: locationSvc,
		logger:      logger,
	}
}

// Index renders the Live Inventory Workspace page or, for table-targeted HTMX requests, only the ProductsTable partial.
func (h *ProductHandler) Index(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	q := r.URL.Query()
	filter := service.ProductFilter{
		Search:       q.Get("search"),
		Category:     q.Get("category"),
		LocationID:   parseInt64Query(r, "location_id"),
		SupplierID:   parseInt64Query(r, "supplier_id"),
		LowStockOnly: q.Get("low_stock") == "true",
		SortBy:       q.Get("sort"),
		Page:         parseInt32Query(r, "page", 1),
		PageSize:     25,
	}

	result, err := h.productSvc.ListProducts(r.Context(), actor, filter)
	if err != nil {
		respondServiceError(w, r, h.logger, err, productErrMessages)
		return
	}

	canEdit := canEditMasterData(actor.Role)
	if IsHTMX(r) && r.Header.Get("HX-Target") == "products-table-wrapper" {
		RenderPartial(w, r, h.logger, http.StatusOK, partials.ProductsTable(result, canEdit))
		return
	}

	suppliers, err := h.supplierSvc.ListAllSuppliers(r.Context(), actor)
	if err != nil {
		respondServiceError(w, r, h.logger, err, productErrMessages)
		return
	}
	locations, err := h.locationSvc.ListAllLocations(r.Context(), actor)
	if err != nil {
		respondServiceError(w, r, h.logger, err, productErrMessages)
		return
	}

	RenderPage(w, r, h.logger, "Inventory", pages.Products(result, filter, suppliers, locations, canEdit))
}

// Create validates and creates a new product SKU.
func (h *ProductHandler) Create(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Malformed form submission.")
		return
	}

	supplierID, okSup := parseInt64Form(r.FormValue("supplier_id"))
	locationID, okLoc := parseInt64Form(r.FormValue("location_id"))
	reorderPt, okReorder := parseInt32Form(r.FormValue("reorder_point"))
	leadTime, okLead := parseInt32Form(r.FormValue("lead_time_days"))
	if !okSup || !okLoc || !okReorder || !okLead {
		respondServiceError(w, r, h.logger, service.ErrValidation, productErrMessages)
		return
	}

	input := service.CreateProductInput{
		SKU:          r.FormValue("sku"),
		Name:         r.FormValue("name"),
		Category:     r.FormValue("category"),
		SupplierID:   supplierID,
		LocationID:   locationID,
		ReorderPoint: reorderPt,
		LeadTimeDays: leadTime,
		UnitCost:     r.FormValue("unit_cost"),
		SellingPrice: r.FormValue("selling_price"),
	}
	if _, err := h.productSvc.CreateProduct(r.Context(), actor, input); err != nil {
		respondServiceError(w, r, h.logger, err, productErrMessages)
		return
	}

	h.respondMutationSuccess(w, r, "Product SKU created.")
}

// Update validates and updates product metadata without altering current stock quantity.
func (h *ProductHandler) Update(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	productID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || productID <= 0 {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Invalid product ID.")
		return
	}
	if err := r.ParseForm(); err != nil {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Malformed form submission.")
		return
	}

	supplierID, okSup := parseInt64Form(r.FormValue("supplier_id"))
	locationID, okLoc := parseInt64Form(r.FormValue("location_id"))
	reorderPt, okReorder := parseInt32Form(r.FormValue("reorder_point"))
	leadTime, okLead := parseInt32Form(r.FormValue("lead_time_days"))
	if !okSup || !okLoc || !okReorder || !okLead {
		respondServiceError(w, r, h.logger, service.ErrValidation, productErrMessages)
		return
	}

	input := service.UpdateProductInput{
		ID:           productID,
		SKU:          r.FormValue("sku"),
		Name:         r.FormValue("name"),
		Category:     r.FormValue("category"),
		SupplierID:   supplierID,
		LocationID:   locationID,
		ReorderPoint: reorderPt,
		LeadTimeDays: leadTime,
		UnitCost:     r.FormValue("unit_cost"),
		SellingPrice: r.FormValue("selling_price"),
	}
	if _, err := h.productSvc.UpdateProduct(r.Context(), actor, input); err != nil {
		respondServiceError(w, r, h.logger, err, productErrMessages)
		return
	}

	h.respondMutationSuccess(w, r, "Product metadata updated.")
}

func (h *ProductHandler) respondMutationSuccess(w http.ResponseWriter, r *http.Request, msg string) {
	if !IsHTMX(r) {
		http.Redirect(w, r, "/products", http.StatusSeeOther)
		return
	}
	w.Header().Set("HX-Trigger", "productsChanged")
	RenderOOBToast(w, r, h.logger, http.StatusOK, "success", msg)
}

// ScannerLookup resolves an exact barcode/QR SKU string into an interactive quick-action partial.
func (h *ProductHandler) ScannerLookup(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	rawSKU := strings.TrimSpace(r.URL.Query().Get("sku"))
	if rawSKU == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if len(rawSKU) > 100 {
		rawSKU = rawSKU[:100]
	}

	canEdit := canEditMasterData(actor.Role)
	prod, err := h.productSvc.GetProductBySKU(r.Context(), actor, rawSKU)
	if err != nil {
		if errors.Is(err, service.ErrNotFound) {
			RenderPartial(w, r, h.logger, http.StatusOK, partials.ScannerNotFound(rawSKU, canEdit))
			return
		}
		respondServiceError(w, r, h.logger, err, productErrMessages)
		return
	}

	RenderPartial(w, r, h.logger, http.StatusOK, partials.ScannerProductCard(prod, canEdit))
}
