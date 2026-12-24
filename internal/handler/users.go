package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/pages"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/partials"
)

// UserHandler exposes Admin-only user management endpoints.
type UserHandler struct {
	userSvc *service.UserService
	logger  *slog.Logger
}

// NewUserHandler constructs a UserHandler.
func NewUserHandler(userSvc *service.UserService, logger *slog.Logger) *UserHandler {
	return &UserHandler{
		userSvc: userSvc,
		logger:  logger,
	}
}

// Index renders the Admin User Management page (or partial on HX-Request).
func (h *UserHandler) Index(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	users, total, err := h.userSvc.ListUsers(r.Context(), actor, 100, 0)
	if err != nil {
		h.handleServiceError(w, r, err)
		return
	}

	RenderPage(w, r, h.logger, "User Management", pages.Users(users, total, actor.UserID))
}

// Create handles creating a new user account and returns the refreshed table + success toast.
func (h *UserHandler) Create(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Malformed form submission.")
		return
	}

	input := service.CreateUserInput{
		Email:    r.FormValue("email"),
		Password: r.FormValue("password"),
		Role:     store.UsersRole(r.FormValue("role")),
	}
	if _, err := h.userSvc.CreateUser(r.Context(), actor, input); err != nil {
		h.handleServiceError(w, r, err)
		return
	}

	h.renderTableWithToast(w, r, actor, "User account created.")
}

// UpdateRoleStatus updates a user's role and active status and returns the refreshed table + toast.
func (h *UserHandler) UpdateRoleStatus(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	targetID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || targetID <= 0 {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Invalid user ID.")
		return
	}
	if err := r.ParseForm(); err != nil {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Malformed form submission.")
		return
	}

	isActive := r.FormValue("is_active") == "true"
	input := service.UpdateUserRoleStatusInput{
		UserID:   targetID,
		Role:     store.UsersRole(r.FormValue("role")),
		IsActive: isActive,
	}
	if _, err := h.userSvc.UpdateUserRoleAndStatus(r.Context(), actor, input); err != nil {
		h.handleServiceError(w, r, err)
		return
	}

	h.renderTableWithToast(w, r, actor, "User role and status updated.")
}

// ResetPassword resets a user's password and revokes their active Valkey sessions.
func (h *UserHandler) ResetPassword(w http.ResponseWriter, r *http.Request) {
	actor, ok := service.ActorFromContext(r.Context())
	if !ok {
		http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
		return
	}

	targetID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || targetID <= 0 {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Invalid user ID.")
		return
	}
	if err := r.ParseForm(); err != nil {
		RenderOOBToast(w, r, h.logger, http.StatusBadRequest, "error", "Malformed form submission.")
		return
	}

	input := service.ResetUserPasswordInput{
		UserID:      targetID,
		NewPassword: r.FormValue("new_password"),
	}
	if err := h.userSvc.ResetUserPassword(r.Context(), actor, input); err != nil {
		h.handleServiceError(w, r, err)
		return
	}

	if IsHTMX(r) {
		RenderOOBToast(w, r, h.logger, http.StatusOK, "success", "Password updated and active sessions revoked.")
		return
	}
	http.Redirect(w, r, "/users", http.StatusSeeOther)
}

func (h *UserHandler) renderTableWithToast(w http.ResponseWriter, r *http.Request, actor service.Actor, msg string) {
	if !IsHTMX(r) {
		http.Redirect(w, r, "/users", http.StatusSeeOther)
		return
	}

	users, _, err := h.userSvc.ListUsers(r.Context(), actor, 100, 0)
	if err != nil {
		h.handleServiceError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err := partials.UsersTable(users, actor.UserID).Render(r.Context(), w); err != nil {
		h.logger.Error("render users table", slog.Any("error", err))
		return
	}
	if err := partials.ToastOOB("success", msg).Render(r.Context(), w); err != nil {
		h.logger.Error("render success toast", slog.Any("error", err))
	}
}

func (h *UserHandler) handleServiceError(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	msg := "An unexpected error occurred."

	switch {
	case errors.Is(err, service.ErrForbidden):
		status = http.StatusForbidden
		msg = "Admin permission is required for this action."
	case errors.Is(err, service.ErrNotFound):
		status = http.StatusNotFound
		msg = "User account not found."
	case errors.Is(err, service.ErrConflict):
		status = http.StatusConflict
		msg = "A user with that email already exists."
	case errors.Is(err, service.ErrLastAdmin):
		status = http.StatusUnprocessableEntity
		msg = "Cannot demote or deactivate the last active Admin."
	case errors.Is(err, service.ErrSelfDeactivate):
		status = http.StatusUnprocessableEntity
		msg = "You cannot deactivate your own account."
	case errors.Is(err, service.ErrValidation):
		status = http.StatusUnprocessableEntity
		msg = "Invalid input: provide a valid email, role, and password (at least 12 characters)."
	default:
		h.logger.Error("user handler service failure", slog.Any("error", err))
	}

	if IsHTMX(r) {
		RenderOOBToast(w, r, h.logger, status, "error", msg)
		return
	}
	http.Error(w, msg, status)
}
