package handler

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/nerdarceuid/smart-inventory-system/internal/middleware"
	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/pages"
	"github.com/nerdarceuid/smart-inventory-system/internal/view/partials"
)

// AuthHandler serves login and logout endpoints.
type AuthHandler struct {
	authSvc      *service.AuthService
	limiter      *middleware.LoginRateLimiter
	sessionTTL   time.Duration
	cookieSecure bool
	trustProxy   bool
	logger       *slog.Logger
}

// NewAuthHandler constructs an AuthHandler.
func NewAuthHandler(
	authSvc *service.AuthService,
	limiter *middleware.LoginRateLimiter,
	sessionTTL time.Duration,
	cookieSecure bool,
	trustProxy bool,
	logger *slog.Logger,
) *AuthHandler {
	return &AuthHandler{
		authSvc:      authSvc,
		limiter:      limiter,
		sessionTTL:   sessionTTL,
		cookieSecure: cookieSecure,
		trustProxy:   trustProxy,
		logger:       logger,
	}
}

// LoginPage renders the sign-in screen (or redirects to / if already authenticated).
func (h *AuthHandler) LoginPage(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if c, err := r.Cookie(middleware.SessionCookieName); err == nil && c.Value != "" {
		if _, authErr := h.authSvc.AuthenticateSession(r.Context(), c.Value); authErr == nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
	}

	csrfToken := middleware.GetCSRFToken(r.Context())
	RenderPartial(w, r, h.logger, http.StatusOK, pages.Login(csrfToken, "", ""))
}

// Login verifies credentials, enforces Valkey sliding-window rate limits, and rotates the session cookie.
func (h *AuthHandler) Login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if err := r.ParseForm(); err != nil {
		h.renderLoginError(w, r, http.StatusBadRequest, "", "Malformed login form submission.")
		return
	}

	email := r.FormValue("email")
	password := r.FormValue("password")
	clientIP := middleware.ClientIP(r, h.trustProxy)

	if h.limiter != nil {
		allowed, retryAfter, err := h.limiter.CheckAllowed(r.Context(), clientIP, email)
		if err != nil {
			h.logger.Error("check login rate limit", slog.Any("error", err))
			h.renderLoginError(w, r, http.StatusInternalServerError, email, "Unable to process sign-in right now.")
			return
		}
		if !allowed {
			secs := max(1, int(math.Ceil(retryAfter.Seconds())))
			w.Header().Set("Retry-After", strconv.Itoa(secs))
			msg := fmt.Sprintf("Too many failed sign-in attempts. Please wait %d seconds before trying again.", secs)
			h.renderLoginError(w, r, http.StatusTooManyRequests, email, msg)
			return
		}
	}

	var prevToken string
	if c, err := r.Cookie(middleware.SessionCookieName); err == nil {
		prevToken = c.Value
	}

	actor, token, err := h.authSvc.Login(r.Context(), email, password, prevToken)
	if err != nil {
		if errors.Is(err, service.ErrUnauthorized) {
			if h.limiter != nil {
				if recErr := h.limiter.RecordFailure(r.Context(), clientIP, email); recErr != nil {
					h.logger.Warn("record failed login attempt", slog.Any("error", recErr))
				}
			}
			h.renderLoginError(w, r, http.StatusUnauthorized, email, "Invalid email or password.")
			return
		}
		h.logger.Error("login service failed", slog.Any("error", err))
		h.renderLoginError(w, r, http.StatusInternalServerError, email, "Unable to process sign-in right now.")
		return
	}

	if h.limiter != nil {
		if resetErr := h.limiter.Reset(r.Context(), clientIP, email); resetErr != nil {
			h.logger.Warn("reset login rate limit", slog.Any("error", resetErr))
		}
	}

	middleware.SetSessionCookie(w, token, h.sessionTTL, h.cookieSecure)
	h.logger.Info("user signed in",
		slog.Int64("user_id", actor.UserID),
		slog.String("role", string(actor.Role)),
	)

	if IsHTMX(r) {
		w.Header().Set("HX-Redirect", "/")
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// Logout revokes the Valkey session and clears the session cookie.
func (h *AuthHandler) Logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(middleware.SessionCookieName); err == nil && c.Value != "" {
		if delErr := h.authSvc.Logout(r.Context(), c.Value); delErr != nil {
			h.logger.Warn("logout session cleanup", slog.Any("error", delErr))
		}
	}
	middleware.ClearSessionCookie(w, h.cookieSecure)

	if IsHTMX(r) {
		w.Header().Set("HX-Redirect", "/login")
		w.WriteHeader(http.StatusOK)
		return
	}
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

func (h *AuthHandler) renderLoginError(w http.ResponseWriter, r *http.Request, status int, email, msg string) {
	if IsHTMX(r) {
		RenderPartial(w, r, h.logger, status, partials.InlineError(msg))
		return
	}
	csrfToken := middleware.GetCSRFToken(r.Context())
	RenderPartial(w, r, h.logger, status, pages.Login(csrfToken, email, msg))
}
