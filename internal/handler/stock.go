package handler

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/pages"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/partials"
)

// StockHandler serves the append-only stock movement ledger and atomic mutation endpoints.
type StockHandler struct {
	stockSvc   *service.StockService
	productSvc *service.ProductService
	logger     *slog.Logger
}

// NewStockHandler constructs a StockHandler.
func NewStockHandler(stockSvc *service.StockService, productSvc *service.ProductService, logger *slog.Logger) *StockHandler {
	return &StockHandler{
		stockSvc:   stockSvc,
		productSvc: productSvc,
		logger:     logger,
	}
}

// Index renders the Stock Movement Ledger page or, for table-targeted HTMX requests, only LedgerTable.
func (h *StockHandler) Index(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	q := r.URL.Query()
	filter := service.StockMovementFilter{
		ProductID:    parseInt64Query(r, "product_id"),
		MovementType: store.StockMovementsMovementType(strings.ToUpper(strings.TrimSpace(q.Get("movement_type")))),
		FromDate:     strings.TrimSpace(q.Get("from")),
		ToDate:       strings.TrimSpace(q.Get("to")),
		Page:         parseInt32Query(r, "page", 1),
		PageSize:     25,
	}

	result, err := h.stockSvc.ListMovements(r.Context(), actor, filter)
	if err != nil {
		h.handleStockError(w, r, err)
		return
	}

	isAdmin := actor.Role == store.UsersRoleADMIN
	if IsHTMX(r) && r.Header.Get("HX-Target") == "ledger-table-wrapper" {
		RenderPartial(w, r, h.logger, http.StatusOK, partials.LedgerTable(result, isAdmin))
		return
	}

	products, err := h.productSvc.ListAllProductsSummary(r.Context(), actor)
	if err != nil {
		h.handleStockError(w, r, err)
		return
	}

	RenderPage(w, r, h.logger, "Stock Ledger", pages.Ledger(result, filter, products, isAdmin))
}

// Adjust records an atomic IN, OUT, or ADJUSTMENT movement for a product (Admin or Staff only).
func (h *StockHandler) Adjust(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	productID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || productID <= 0 {
		h.respondError(w, r, http.StatusBadRequest, "Invalid product ID.")
		return
	}
	if err := r.ParseForm(); err != nil {
		h.respondError(w, r, http.StatusBadRequest, "Malformed form submission.")
		return
	}

	rawType := store.StockMovementsMovementType(strings.ToUpper(strings.TrimSpace(r.FormValue("movement_type"))))
	qty, okQty := parseInt32Form(r.FormValue("quantity"))
	if !okQty {
		h.respondError(w, r, http.StatusUnprocessableEntity, "Quantity must be a valid whole number.")
		return
	}

	delta, okDelta := computeSignedDelta(rawType, qty)
	if !okDelta {
		h.respondError(w, r, http.StatusUnprocessableEntity, "Provide a valid movement type (IN, OUT, ADJUSTMENT) and non-zero quantity.")
		return
	}

	created, err := h.stockSvc.AdjustStock(r.Context(), actor, service.AdjustStockInput{
		ProductID:     productID,
		MovementType:  rawType,
		QuantityDelta: delta,
		Reason:        r.FormValue("reason"),
	})
	if err != nil {
		h.handleStockError(w, r, err)
		return
	}

	if !IsHTMX(r) {
		http.Redirect(w, r, "/products", http.StatusSeeOther)
		return
	}
	w.Header().Set("HX-Trigger", "productsChanged")
	msg := fmt.Sprintf("Recorded %s (%s) for %s. New stock: %d.", created.MovementType, formatDelta(created.QuantityDelta), created.ProductSku, created.BalanceAfter)
	RenderOOBToast(w, r, h.logger, http.StatusOK, "success", msg)
}

// Void reverses a non-voided stock movement by appending a compensating VOID entry (Admin only).
func (h *StockHandler) Void(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	movementID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || movementID <= 0 {
		h.respondError(w, r, http.StatusBadRequest, "Invalid movement ID.")
		return
	}
	if err := r.ParseForm(); err != nil {
		h.respondError(w, r, http.StatusBadRequest, "Malformed form submission.")
		return
	}

	voided, err := h.stockSvc.VoidMovement(r.Context(), actor, service.VoidMovementInput{
		MovementID: movementID,
		Reason:     r.FormValue("reason"),
	})
	if err != nil {
		h.handleStockError(w, r, err)
		return
	}

	if !IsHTMX(r) {
		http.Redirect(w, r, "/ledger", http.StatusSeeOther)
		return
	}
	w.Header().Set("HX-Trigger", "ledgerChanged")
	msg := fmt.Sprintf("Voided movement #%d for %s. New stock: %d.", movementID, voided.ProductSku, voided.BalanceAfter)
	RenderOOBToast(w, r, h.logger, http.StatusOK, "success", msg)
}

func (h *StockHandler) handleStockError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	msg := "An unexpected error occurred."

	switch {
	case errors.Is(err, service.ErrForbidden):
		status = http.StatusForbidden
		msg = "You do not have permission to perform this stock operation."
	case errors.Is(err, service.ErrNotFound):
		status = http.StatusNotFound
		msg = "Requested product or stock movement was not found."
	case errors.Is(err, service.ErrInsufficientStock):
		status = http.StatusUnprocessableEntity
		msg = "Insufficient stock: operation would drive inventory below zero."
	case errors.Is(err, service.ErrAlreadyVoided):
		status = http.StatusConflict
		msg = "This stock movement has already been voided."
	case errors.Is(err, service.ErrCannotVoid):
		status = http.StatusUnprocessableEntity
		msg = "A compensating VOID movement cannot be voided."
	case errors.Is(err, service.ErrValidation):
		status = http.StatusUnprocessableEntity
		msg = "Invalid stock movement input: check movement type, quantity, date range, and reason."
	default:
		h.logger.Error("stock handler service failure", slog.String("path", r.URL.Path), slog.Any("error", err))
	}

	h.respondError(w, r, status, msg)
}

func (h *StockHandler) respondError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if IsHTMX(r) {
		RenderOOBToast(w, r, h.logger, status, "error", msg)
		return
	}
	http.Error(w, msg, status)
}

func computeSignedDelta(mType store.StockMovementsMovementType, qty int32) (int32, bool) {
	switch mType {
	case store.StockMovementsMovementTypeIN:
		if qty <= 0 {
			return 0, false
		}
		return qty, true
	case store.StockMovementsMovementTypeOUT:
		if qty <= 0 {
			return 0, false
		}
		return -qty, true
	case store.StockMovementsMovementTypeADJUSTMENT:
		if qty == 0 || qty == math.MinInt32 {
			return 0, false
		}
		return qty, true
	default:
		return 0, false
	}
}

func formatDelta(delta int32) string {
	if delta > 0 {
		return fmt.Sprintf("+%d", delta)
	}
	return fmt.Sprintf("%d", delta)
}
