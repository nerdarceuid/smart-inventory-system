package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/partials"
)

// ExportLimiter throttles background export requests per authenticated user.
type ExportLimiter interface {
	Allow(ctx context.Context, userID int64) (bool, time.Duration, error)
}

// ExportHandler handles asynchronous CSV/PDF audit ledger export requests, polling, and downloads.
type ExportHandler struct {
	exportSvc *service.ExportService
	limiter   ExportLimiter
	logger    *slog.Logger
}

// NewExportHandler constructs an ExportHandler.
func NewExportHandler(exportSvc *service.ExportService, limiter ExportLimiter, logger *slog.Logger) *ExportHandler {
	return &ExportHandler{
		exportSvc: exportSvc,
		limiter:   limiter,
		logger:    logger,
	}
}

// Create queues a background CSV or PDF audit ledger export on Asynq.
func (h *ExportHandler) Create(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	if h.limiter != nil {
		allowed, retryAfter, err := h.limiter.Allow(r.Context(), actor.UserID)
		if err != nil {
			h.logger.Error("export rate limiter failure", slog.Int64("actor_id", actor.UserID), slog.Any("error", err))
			h.respondExportError(w, r, http.StatusInternalServerError, "Export rate limiter is temporarily unavailable.")
			return
		}
		if !allowed {
			secs := int(math.Ceil(retryAfter.Seconds()))
			if secs < 1 {
				secs = 1
			}
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			h.respondExportError(w, r, http.StatusTooManyRequests, fmt.Sprintf("Too many export requests. Please retry in %d seconds.", secs))
			return
		}
	}

	if err := r.ParseForm(); err != nil {
		h.respondExportError(w, r, http.StatusBadRequest, "Malformed export request.")
		return
	}

	var productID int64
	if rawProd := strings.TrimSpace(r.FormValue("product_id")); rawProd != "" {
		parsed, okID := parseInt64Form(rawProd)
		if !okID || parsed < 0 {
			h.respondExportError(w, r, http.StatusUnprocessableEntity, "Invalid product filter for export.")
			return
		}
		productID = parsed
	}

	status, err := h.exportSvc.EnqueueLedgerExport(r.Context(), actor, service.ExportLedgerRequest{
		Format: r.FormValue("format"),
		Filter: service.StockMovementFilter{
			ProductID:    productID,
			MovementType: store.StockMovementsMovementType(strings.ToUpper(strings.TrimSpace(r.FormValue("movement_type")))),
			FromDate:     strings.TrimSpace(r.FormValue("from")),
			ToDate:       strings.TrimSpace(r.FormValue("to")),
		},
	})
	if err != nil {
		h.handleExportError(w, r, err)
		return
	}

	if !IsHTMX(r) {
		http.Redirect(w, r, fmt.Sprintf("/exports/%s", status.JobID), http.StatusSeeOther)
		return
	}

	RenderPartial(w, r, h.logger, http.StatusAccepted, partials.ExportJobStatus(status))
}

// Status returns the current HTMX status fragment for a background export job.
func (h *ExportHandler) Status(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	jobID := strings.TrimSpace(chi.URLParam(r, "id"))
	status, err := h.exportSvc.GetExportStatus(r.Context(), actor, jobID)
	if err != nil {
		if errors.Is(err, service.ErrNotFound) && IsHTMX(r) {
			RenderPartial(w, r, h.logger, http.StatusOK, partials.ExportJobStatus(service.ExportJobStatus{
				JobID:        jobID,
				State:        service.ExportStateFailed,
				ErrorMessage: "Export job expired or could not be found. Please generate a new export.",
			}))
			return
		}
		h.handleExportError(w, r, err)
		return
	}

	RenderPartial(w, r, h.logger, http.StatusOK, partials.ExportJobStatus(status))
}

// Download streams the completed CSV or PDF audit ledger export to the browser.
func (h *ExportHandler) Download(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	jobID := strings.TrimSpace(chi.URLParam(r, "id"))
	artifact, err := h.exportSvc.DownloadExport(r.Context(), actor, jobID)
	if err != nil {
		h.handleExportError(w, r, err)
		return
	}

	safeFilename := sanitizeDownloadFilename(artifact.Filename)
	w.Header().Set("Content-Type", artifact.ContentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", safeFilename))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(artifact.Data)))
	w.WriteHeader(http.StatusOK)
	if _, writeErr := w.Write(artifact.Data); writeErr != nil {
		h.logger.Warn("stream export download", slog.String("job_id", jobID), slog.Any("error", writeErr))
	}
}

func (h *ExportHandler) handleExportError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	msg := "An unexpected error occurred while processing the export."

	switch {
	case errors.Is(err, service.ErrForbidden):
		status = http.StatusForbidden
		msg = "You do not have permission to access this export."
	case errors.Is(err, service.ErrNotFound):
		status = http.StatusNotFound
		msg = "Export job not found or has expired."
	case errors.Is(err, service.ErrValidation):
		status = http.StatusUnprocessableEntity
		msg = "Invalid export format or filter parameters."
	case errors.Is(err, service.ErrExportNotReady):
		status = http.StatusConflict
		msg = "Export is still generating. Please wait a moment and try again."
	case errors.Is(err, service.ErrExportFailed):
		status = http.StatusUnprocessableEntity
		msg = "Export generation failed. Please trigger a new export."
	default:
		h.logger.Error("export handler service failure", slog.String("path", r.URL.Path), slog.Any("error", err))
	}

	h.respondExportError(w, r, status, msg)
}

func (h *ExportHandler) respondExportError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if IsHTMX(r) {
		w.Header().Set("HX-Reswap", "none")
		RenderOOBToast(w, r, h.logger, status, "error", msg)
		return
	}
	http.Error(w, msg, status)
}

func sanitizeDownloadFilename(name string) string {
	cleaned := strings.ReplaceAll(name, `"`, "")
	cleaned = strings.ReplaceAll(cleaned, "\r", "")
	cleaned = strings.ReplaceAll(cleaned, "\n", "")
	cleaned = strings.ReplaceAll(cleaned, "/", "")
	cleaned = strings.ReplaceAll(cleaned, `\`, "")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return "stock-ledger-export"
	}
	return cleaned
}
