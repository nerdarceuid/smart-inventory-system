package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

func canEditMasterData(role store.UsersRole) bool {
	return role == store.UsersRoleADMIN || role == store.UsersRoleSTAFF
}

func parseInt32Query(r *http.Request, key string, fallback int32) int32 {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return fallback
	}
	return int32(v)
}

func parseInt64Query(r *http.Request, key string) int64 {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return 0
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

func parseInt32Form(raw string) (int32, bool) {
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 32)
	if err != nil {
		return 0, false
	}
	return int32(v), true
}

func parseInt64Form(raw string) (int64, bool) {
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

type serviceErrorMessages struct {
	Forbidden  string
	NotFound   string
	Conflict   string
	Validation string
}

func respondServiceError(w http.ResponseWriter, r *http.Request, logger *slog.Logger, err error, msgs serviceErrorMessages) {
	status := http.StatusInternalServerError
	msg := "An unexpected error occurred."

	switch {
	case errors.Is(err, service.ErrForbidden):
		status = http.StatusForbidden
		msg = msgs.Forbidden
	case errors.Is(err, service.ErrNotFound):
		status = http.StatusNotFound
		msg = msgs.NotFound
	case errors.Is(err, service.ErrConflict):
		status = http.StatusConflict
		msg = msgs.Conflict
	case errors.Is(err, service.ErrValidation):
		status = http.StatusUnprocessableEntity
		msg = msgs.Validation
	default:
		logger.Error("master data service failure", slog.String("path", r.URL.Path), slog.Any("error", err))
	}

	if IsHTMX(r) {
		RenderOOBToast(w, r, logger, status, "error", msg)
		return
	}
	http.Error(w, msg, status)
}
