package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nerdarceuid/smart-inventory-system/internal/middleware"
	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type stubDB struct {
	err error
}

func (s stubDB) PingContext(context.Context) error {
	return s.err
}

type stubCache struct {
	err error
}

func (s stubCache) PingErr(context.Context) error {
	return s.err
}

type stubAuthVerifier struct {
	actor service.Actor
	err   error
}

func (s stubAuthVerifier) AuthenticateSession(context.Context, string) (service.Actor, error) {
	return s.actor, s.err
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestHealthCheck_OK(t *testing.T) {
	h := NewHealthHandler(stubDB{}, stubCache{}, discardLogger())
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()

	h.Check(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}
	var got healthPayload
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Status != "ok" || got.MySQL != "up" || got.Valkey != "up" {
		t.Fatalf("unexpected payload: %+v", got)
	}
}

func TestHealthCheck_Degraded(t *testing.T) {
	h := NewHealthHandler(stubDB{err: errors.New("db down")}, stubCache{}, discardLogger())
	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()

	h.Check(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected status 503, got %d", rec.Code)
	}
	var got healthPayload
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if got.Status != "degraded" || got.MySQL != "down" || got.Valkey != "up" {
		t.Fatalf("unexpected payload: %+v", got)
	}
}

func TestDualRenderHomeAndStatic(t *testing.T) {
	logger := discardLogger()
	health := NewHealthHandler(stubDB{}, stubCache{}, logger)
	home := NewHomeHandler("development", health, logger)
	authHandler := NewAuthHandler(nil, nil, 45*time.Minute, false, false, logger)
	userHandler := NewUserHandler(nil, logger)

	router := NewRouter(RouterConfig{
		Logger:       logger,
		StaticDir:    "../../static",
		CSRFAuthKey:  []byte("test-csrf-key-32-bytes-minimum!!"),
		CookieSecure: false,
		AuthVerifier: stubAuthVerifier{
			actor: service.Actor{UserID: 1, Email: "admin@local", Role: store.UsersRoleADMIN},
		},
		Health: health,
		Home:   home,
		Auth:   authHandler,
		Users:  userHandler,
	})

	t.Run("unauthenticated redirects to /login", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Fatalf("expected 303 -> /login, got %d %q", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("full page without HX-Request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "test-session"})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "<!doctype html>") && !strings.Contains(body, "<!DOCTYPE html>") {
			t.Fatalf("expected full HTML document")
		}
		if !strings.Contains(body, "/static/vendor/htmx.min.js") ||
			!strings.Contains(body, "/static/vendor/sse.js") ||
			!strings.Contains(body, "/static/vendor/alpine.min.js") {
			t.Fatalf("expected self-hosted vendor scripts in layout")
		}
		if !strings.Contains(body, "hx-headers=") || !strings.Contains(body, "X-CSRF-Token") {
			t.Fatalf("expected CSRF hx-headers on body")
		}
	})

	t.Run("partial only with HX-Request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("HX-Request", "true")
		req.AddCookie(&http.Cookie{Name: middleware.SessionCookieName, Value: "test-session"})
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		body := rec.Body.String()
		if strings.Contains(body, "<html") {
			t.Fatalf("expected partial HTML without outer layout")
		}
		if !strings.Contains(body, "Warehouse Operations Shell") {
			t.Fatalf("expected home content in partial")
		}
	})

	t.Run("static directory listing blocked", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/static/vendor/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404 on directory listing, got %d", rec.Code)
		}
	})

	t.Run("static vendor asset served", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/static/vendor/htmx.min.js", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for htmx.min.js, got %d", rec.Code)
		}
	})
}
