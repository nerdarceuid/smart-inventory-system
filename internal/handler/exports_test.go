package handler

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nerdarceuid/smart-inventory-system/internal/service"
	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type stubExportLimiter struct {
	allow      bool
	retryAfter time.Duration
	err        error
}

func (s *stubExportLimiter) Allow(_ context.Context, _ int64) (bool, time.Duration, error) {
	return s.allow, s.retryAfter, s.err
}

type stubHandlerExportJobStore struct {
	mu      sync.Mutex
	records map[string]service.ExportJobRecord
}

func newStubHandlerExportJobStore() *stubHandlerExportJobStore {
	return &stubHandlerExportJobStore{records: make(map[string]service.ExportJobRecord)}
}

func (s *stubHandlerExportJobStore) EnqueueLedgerExport(_ context.Context, payload service.ExportLedgerPayload, _ time.Duration, _ time.Time) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[payload.JobID] = service.ExportJobRecord{
		JobID:   payload.JobID,
		State:   service.ExportStateProcessing,
		Payload: raw,
	}
	return nil
}

func (s *stubHandlerExportJobStore) GetLedgerExportJob(_ context.Context, jobID string) (service.ExportJobRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[jobID]
	if !ok {
		return service.ExportJobRecord{}, service.ErrNotFound
	}
	return rec, nil
}

func (s *stubHandlerExportJobStore) markReady(jobID string, artifact service.ExportArtifact) {
	raw, _ := json.Marshal(artifact)
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.records[jobID]
	rec.State = service.ExportStateReady
	rec.Result = raw
	s.records[jobID] = rec
}

func TestExportHandlerLifecycleAndRateLimiting(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	jobStore := newStubHandlerExportJobStore()
	exportSvc := service.NewExportService(newStubStockQuerier(), jobStore, time.Hour, logger)
	limiter := &stubExportLimiter{allow: true}
	h := NewExportHandler(exportSvc, limiter, logger)

	r := chi.NewRouter()
	r.Post("/ledger/export", h.Create)
	r.Get("/exports/{id}", h.Status)
	r.Get("/exports/{id}/download", h.Download)

	viewer := service.Actor{UserID: 5, Email: "viewer@local", Role: store.UsersRoleVIEWER}

	// 1. POST /ledger/export queues job and returns HTMX polling fragment.
	form := url.Values{}
	form.Set("format", "csv")
	req := httptest.NewRequest(http.MethodPost, "/ledger/export", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	req = req.WithContext(service.ContextWithActor(req.Context(), viewer))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `hx-trigger="every 1s"`) {
		t.Fatalf("expected polling fragment, got: %s", rec.Body.String())
	}

	var jobID string
	for id := range jobStore.records {
		jobID = id
	}
	if jobID == "" {
		t.Fatal("expected enqueued export job ID")
	}

	// 2. Mark job ready and poll GET /exports/{id} -> stops polling and renders download link.
	jobStore.markReady(jobID, service.ExportArtifact{
		JobID:             jobID,
		RequestedByUserID: viewer.UserID,
		Format:            service.ExportFormatCSV,
		Filename:          "stock-ledger-test.csv",
		ContentType:       "text/csv; charset=utf-8",
		RowCount:          3,
		GeneratedAt:       time.Now().UTC(),
		Data:              []byte("Movement ID\n1\n"),
	})

	pollReq := httptest.NewRequest(http.MethodGet, "/exports/"+jobID, nil)
	pollReq.Header.Set("HX-Request", "true")
	pollReq = pollReq.WithContext(service.ContextWithActor(pollReq.Context(), viewer))
	pollRec := httptest.NewRecorder()
	r.ServeHTTP(pollRec, pollReq)

	if pollRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on ready status poll, got %d", pollRec.Code)
	}
	if strings.Contains(pollRec.Body.String(), `hx-trigger="every 1s"`) {
		t.Fatal("ready export fragment must stop polling")
	}
	if !strings.Contains(pollRec.Body.String(), "/exports/"+jobID+"/download") {
		t.Fatalf("expected download link in ready fragment: %s", pollRec.Body.String())
	}

	// 3. Download streams CSV with security headers.
	dlReq := httptest.NewRequest(http.MethodGet, "/exports/"+jobID+"/download", nil)
	dlReq = dlReq.WithContext(service.ContextWithActor(dlReq.Context(), viewer))
	dlRec := httptest.NewRecorder()
	r.ServeHTTP(dlRec, dlReq)

	if dlRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on download, got %d", dlRec.Code)
	}
	if dlRec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected nosniff header, got %q", dlRec.Header().Get("X-Content-Type-Options"))
	}
	if !strings.Contains(dlRec.Header().Get("Content-Disposition"), "stock-ledger-test.csv") {
		t.Fatalf("unexpected Content-Disposition: %q", dlRec.Header().Get("Content-Disposition"))
	}
	if dlRec.Body.String() != "Movement ID\n1\n" {
		t.Fatalf("unexpected download payload: %q", dlRec.Body.String())
	}

	// 4. Rate limit exceeded returns 429 + Retry-After + HX-Reswap: none.
	limiter.allow = false
	limiter.retryAfter = 42 * time.Second
	rlReq := httptest.NewRequest(http.MethodPost, "/ledger/export", strings.NewReader(form.Encode()))
	rlReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rlReq.Header.Set("HX-Request", "true")
	rlReq = rlReq.WithContext(service.ContextWithActor(rlReq.Context(), viewer))
	rlRec := httptest.NewRecorder()
	r.ServeHTTP(rlRec, rlReq)

	if rlRec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 Too Many Requests, got %d", rlRec.Code)
	}
	if rlRec.Header().Get("Retry-After") != "42" {
		t.Fatalf("expected Retry-After=42, got %q", rlRec.Header().Get("Retry-After"))
	}
	if rlRec.Header().Get("HX-Reswap") != "none" {
		t.Fatalf("expected HX-Reswap=none on error toast, got %q", rlRec.Header().Get("HX-Reswap"))
	}
}
