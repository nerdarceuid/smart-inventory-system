package handler

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/nerdarceuid/smart-inventory-system/internal/middleware"
	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/partials"
)

const defaultSSEHeartbeat = 25 * time.Second

// SessionActiveChecker verifies a session remains active without refreshing its sliding idle TTL.
type SessionActiveChecker interface {
	VerifySessionActive(ctx context.Context, rawToken string) (service.Actor, error)
}

// EventsHandler streams authenticated Server-Sent Events (SSE) backed by Valkey Pub/Sub.
type EventsHandler struct {
	broker            service.EventBroker
	productSvc        *service.ProductService
	stockSvc          *service.StockService
	sessionChecker    SessionActiveChecker
	heartbeatInterval time.Duration
	logger            *slog.Logger
}

// NewEventsHandler constructs an EventsHandler.
func NewEventsHandler(
	broker service.EventBroker,
	productSvc *service.ProductService,
	stockSvc *service.StockService,
	sessionChecker SessionActiveChecker,
	logger *slog.Logger,
) *EventsHandler {
	return &EventsHandler{
		broker:            broker,
		productSvc:        productSvc,
		stockSvc:          stockSvc,
		sessionChecker:    sessionChecker,
		heartbeatInterval: defaultSSEHeartbeat,
		logger:            logger,
	}
}

// Stream serves the long-lived authenticated /events SSE stream.
func (h *EventsHandler) Stream(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	// Clear http.Server.WriteTimeout for this long-lived SSE connection.
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		h.logger.Warn("clear sse write deadline", slog.Any("error", err))
	}

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// Subscribe before reading initial counts so concurrent events are not missed.
	_, ch, cancel := h.broker.Subscribe()
	defer cancel()

	var rawSessionToken string
	if c, err := r.Cookie(middleware.SessionCookieName); err == nil {
		rawSessionToken = c.Value
	}

	// Push initial open alert badge count immediately so EventSource opens cleanly.
	if h.stockSvc != nil {
		if openCount, err := h.stockSvc.CountOpenAlerts(r.Context(), actor); err == nil {
			if writeErr := h.writeComponentEvent(r.Context(), w, flusher, "alert-badge", partials.AlertBadge(openCount)); writeErr != nil {
				return
			}
		} else {
			h.logger.Warn("sse initial alert count failed", slog.Any("error", err))
		}
	}

	if _, err := fmt.Fprint(w, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()

	interval := h.heartbeatInterval
	if interval <= 0 {
		interval = defaultSSEHeartbeat
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	canEdit := canEditMasterData(actor.Role)

	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			if h.sessionChecker != nil && rawSessionToken != "" {
				if _, err := h.sessionChecker.VerifySessionActive(r.Context(), rawSessionToken); err != nil {
					return
				}
			}
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case evt, open := <-ch:
			if !open {
				return
			}
			if err := h.dispatchEvent(r.Context(), w, flusher, actor, canEdit, evt); err != nil {
				return
			}
		}
	}
}

func (h *EventsHandler) dispatchEvent(
	ctx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	actor service.Actor,
	canEdit bool,
	evt service.RealtimeEvent,
) error {
	if evt.Inventory != nil {
		if err := h.dispatchInventoryEvent(ctx, w, flusher, actor, canEdit, *evt.Inventory); err != nil {
			return err
		}
	}
	if evt.Alert != nil {
		openCount := evt.Alert.OpenCount
		if h.stockSvc != nil {
			if freshCount, err := h.stockSvc.CountOpenAlerts(ctx, actor); err == nil {
				openCount = freshCount
			}
		}
		if err := h.writeComponentEvent(ctx, w, flusher, "alert-badge", partials.AlertBadge(openCount)); err != nil {
			return err
		}
		if err := writeSSEEvent(w, flusher, "alerts-updated", "refresh"); err != nil {
			return err
		}
	}
	return nil
}

func (h *EventsHandler) dispatchInventoryEvent(
	ctx context.Context,
	w http.ResponseWriter,
	flusher http.Flusher,
	actor service.Actor,
	canEdit bool,
	evt service.InventoryUpdateEvent,
) error {
	switch evt.Kind {
	case service.InventoryEventProductCreated:
		return writeSSEEvent(w, flusher, "products-list-updated", "refresh")
	case service.InventoryEventProductUpdated, service.InventoryEventStockAdjusted, service.InventoryEventMovementVoided:
		if h.productSvc != nil && evt.ProductID > 0 {
			prod, err := h.productSvc.GetProduct(ctx, actor, evt.ProductID)
			if err == nil {
				eventName := fmt.Sprintf("product-row-%d", prod.ID)
				if writeErr := h.writeComponentEvent(ctx, w, flusher, eventName, partials.ProductRow(store.ListProductsRow(prod), canEdit)); writeErr != nil {
					return writeErr
				}
			} else if !errors.Is(err, service.ErrNotFound) {
				h.logger.Warn("sse reload product row", slog.Int64("product_id", evt.ProductID), slog.Any("error", err))
			}
		}
		if evt.Kind == service.InventoryEventStockAdjusted || evt.Kind == service.InventoryEventMovementVoided {
			return writeSSEEvent(w, flusher, "ledger-updated", "refresh")
		}
	}
	return nil
}

func (h *EventsHandler) writeComponentEvent(ctx context.Context, w http.ResponseWriter, flusher http.Flusher, eventName string, component templ.Component) error {
	var buf bytes.Buffer
	if err := component.Render(ctx, &buf); err != nil {
		h.logger.Error("render sse templ fragment", slog.String("event", eventName), slog.Any("error", err))
		return nil
	}
	return writeSSEEvent(w, flusher, eventName, buf.String())
}

func writeSSEEvent(w http.ResponseWriter, flusher http.Flusher, eventName, data string) error {
	if _, err := fmt.Fprintf(w, "event: %s\n", eventName); err != nil {
		return err
	}
	cleaned := strings.ReplaceAll(data, "\r", "")
	for _, line := range strings.Split(cleaned, "\n") {
		if _, err := fmt.Fprintf(w, "data: %s\n", line); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprint(w, "\n"); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}
