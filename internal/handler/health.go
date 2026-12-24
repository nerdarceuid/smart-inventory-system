package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"
)

// DBPinger verifies database reachability.
type DBPinger interface {
	PingContext(ctx context.Context) error
}

// CachePinger verifies Valkey/Redis reachability.
type CachePinger interface {
	PingErr(ctx context.Context) error
}

// HealthHandler reports liveness and readiness of MySQL and Valkey.
type HealthHandler struct {
	db     DBPinger
	valkey CachePinger
	logger *slog.Logger
}

// NewHealthHandler constructs a HealthHandler.
func NewHealthHandler(db DBPinger, valkey CachePinger, logger *slog.Logger) *HealthHandler {
	return &HealthHandler{
		db:     db,
		valkey: valkey,
		logger: logger,
	}
}

type healthPayload struct {
	Status string `json:"status"`
	MySQL  string `json:"mysql"`
	Valkey string `json:"valkey"`
}

// Check verifies MySQL and Valkey connectivity and responds with 200 OK or 503 Service Unavailable.
func (h *HealthHandler) Check(w http.ResponseWriter, r *http.Request) {
	mysqlUp, valkeyUp := h.probe(r.Context())

	payload := healthPayload{
		Status: "ok",
		MySQL:  "up",
		Valkey: "up",
	}
	code := http.StatusOK

	if !mysqlUp {
		payload.Status = "degraded"
		payload.MySQL = "down"
		code = http.StatusServiceUnavailable
	}
	if !valkeyUp {
		payload.Status = "degraded"
		payload.Valkey = "down"
		code = http.StatusServiceUnavailable
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		h.logger.Error("encode health response", slog.Any("error", err))
	}
}

func (h *HealthHandler) probe(ctx context.Context) (mysqlUp bool, valkeyUp bool) {
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	mysqlUp = true
	if h.db == nil {
		mysqlUp = false
	} else if err := h.db.PingContext(probeCtx); err != nil {
		mysqlUp = false
		h.logger.Warn("health probe mysql failed", slog.Any("error", err))
	}

	valkeyUp = true
	if h.valkey == nil {
		valkeyUp = false
	} else if err := h.valkey.PingErr(probeCtx); err != nil {
		valkeyUp = false
		h.logger.Warn("health probe valkey failed", slog.Any("error", err))
	}

	return mysqlUp, valkeyUp
}
