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
	router := NewRouter(logger, "../../static", health, home)

	t.Run("full page without HX-Request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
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
	})

	t.Run("partial only with HX-Request", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Header.Set("HX-Request", "true")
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
