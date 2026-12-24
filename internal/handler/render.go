package handler

import (
	"log/slog"
	"net/http"

	"github.com/a-h/templ"

	"github.com/nerdarceuid/smart-inventory-system/internal/middleware"
	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/layouts"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/partials"
)

// IsHTMX reports whether the request was initiated by HTMX.
func IsHTMX(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true"
}

// RenderPartial renders a templ component directly as an HTML response.
func RenderPartial(w http.ResponseWriter, r *http.Request, logger *slog.Logger, status int, component templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := component.Render(r.Context(), w); err != nil {
		logger.Error("render templ component", slog.String("path", r.URL.Path), slog.Any("error", err))
	}
}

// RenderPage renders only the target component for HTMX requests or wraps it in the base layout for full page loads.
func RenderPage(w http.ResponseWriter, r *http.Request, logger *slog.Logger, title string, component templ.Component) {
	if IsHTMX(r) {
		RenderPartial(w, r, logger, http.StatusOK, component)
		return
	}

	csrfToken := middleware.GetCSRFToken(r.Context())
	var actorPtr *service.Actor
	if actor, ok := service.ActorFromContext(r.Context()); ok {
		actorPtr = &actor
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err := layouts.Base(title, csrfToken, actorPtr).Render(templ.WithChildren(r.Context(), component), w); err != nil {
		logger.Error("render base layout", slog.String("path", r.URL.Path), slog.Any("error", err))
	}
}

// RenderOOBToast writes an out-of-band toast notification without swapping the caller's target.
func RenderOOBToast(w http.ResponseWriter, r *http.Request, logger *slog.Logger, status int, kind, message string) {
	w.Header().Set("HX-Reswap", "none")
	RenderPartial(w, r, logger, status, partials.ToastOOB(kind, message))
}
