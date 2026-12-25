package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type fakeExportQuerier struct {
	store.Querier
	rows []store.ListStockMovementsRow
}

func (f *fakeExportQuerier) ListStockMovements(_ context.Context, arg store.ListStockMovementsParams) ([]store.ListStockMovementsRow, error) {
	start := int(arg.Offset)
	if start >= len(f.rows) {
		return []store.ListStockMovementsRow{}, nil
	}
	end := start + int(arg.Limit)
	if end > len(f.rows) {
		end = len(f.rows)
	}
	return append([]store.ListStockMovementsRow(nil), f.rows[start:end]...), nil
}

type fakeExportJobStore struct {
	mu      sync.Mutex
	records map[string]ExportJobRecord
}

func newFakeExportJobStore() *fakeExportJobStore {
	return &fakeExportJobStore{records: make(map[string]ExportJobRecord)}
}

func (s *fakeExportJobStore) EnqueueLedgerExport(_ context.Context, payload ExportLedgerPayload, _ time.Duration, _ time.Time) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[payload.JobID] = ExportJobRecord{
		JobID:   payload.JobID,
		State:   ExportStateProcessing,
		Payload: raw,
	}
	return nil
}

func (s *fakeExportJobStore) GetLedgerExportJob(_ context.Context, jobID string) (ExportJobRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[jobID]
	if !ok {
		return ExportJobRecord{}, ErrNotFound
	}
	return rec, nil
}

func (s *fakeExportJobStore) completeJob(jobID string, artifact ExportArtifact) error {
	raw, err := json.Marshal(artifact)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec := s.records[jobID]
	rec.State = ExportStateReady
	rec.Result = raw
	s.records[jobID] = rec
	return nil
}

func TestExportServiceCSVAndOwnershipRBAC(t *testing.T) {
	now := time.Date(2026, 12, 25, 10, 30, 0, 0, time.UTC)
	fq := &fakeExportQuerier{
		rows: []store.ListStockMovementsRow{
			{
				ID:             1,
				ProductID:      10,
				ProductSku:     "SKU-10",
				ProductName:    "=HYPERLINK(\"http://evil\")",
				CreatedBy:      2,
				CreatedByEmail: "staff@local",
				MovementType:   store.StockMovementsMovementTypeOUT,
				QuantityDelta:  -5,
				BalanceAfter:   45,
				Reason:         "+manual check",
				IsVoided:       true,
				CreatedAt:      now,
			},
			{
				ID:               2,
				ProductID:        10,
				ProductSku:       "SKU-10",
				ProductName:      "Bolt Pack",
				CreatedBy:        1,
				CreatedByEmail:   "admin@local",
				MovementType:     store.StockMovementsMovementTypeVOID,
				QuantityDelta:    5,
				BalanceAfter:     50,
				Reason:           "Reversal",
				IsVoided:         false,
				VoidedMovementID: sql.NullInt64{Int64: 1, Valid: true},
				CreatedAt:        now.Add(time.Minute),
			},
		},
	}

	jobStore := newFakeExportJobStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := NewExportService(fq, jobStore, time.Hour, logger)
	svc.nowFn = func() time.Time { return now }

	viewer := Actor{UserID: 3, Email: "viewer@local", Role: store.UsersRoleVIEWER}
	otherStaff := Actor{UserID: 4, Email: "other@local", Role: store.UsersRoleSTAFF}
	admin := Actor{UserID: 1, Email: "admin@local", Role: store.UsersRoleADMIN}

	// Viewer is allowed to enqueue CSV exports.
	status, err := svc.EnqueueLedgerExport(context.Background(), viewer, ExportLedgerRequest{
		Format: "csv",
		Filter: StockMovementFilter{MovementType: store.StockMovementsMovementTypeOUT},
	})
	if err != nil {
		t.Fatalf("EnqueueLedgerExport failed: %v", err)
	}
	if status.State != ExportStateProcessing || status.Format != ExportFormatCSV {
		t.Fatalf("unexpected initial export status: %+v", status)
	}

	// Downloading before completion returns ErrExportNotReady.
	if _, err := svc.DownloadExport(context.Background(), viewer, status.JobID); !errors.Is(err, ErrExportNotReady) {
		t.Fatalf("expected ErrExportNotReady, got %v", err)
	}

	// Another non-admin user cannot inspect or download viewer's export.
	if _, err := svc.GetExportStatus(context.Background(), otherStaff, status.JobID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("expected ErrForbidden for cross-user status lookup, got %v", err)
	}

	// Simulate worker execution.
	rec, _ := jobStore.GetLedgerExportJob(context.Background(), status.JobID)
	var payload ExportLedgerPayload
	if err := json.Unmarshal(rec.Payload, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	artifact, err := svc.GenerateLedgerExport(context.Background(), payload)
	if err != nil {
		t.Fatalf("GenerateLedgerExport failed: %v", err)
	}
	if err := jobStore.completeJob(status.JobID, artifact); err != nil {
		t.Fatalf("completeJob failed: %v", err)
	}

	// Owner and Admin can both download.
	downloaded, err := svc.DownloadExport(context.Background(), viewer, status.JobID)
	if err != nil {
		t.Fatalf("owner DownloadExport failed: %v", err)
	}
	if _, err := svc.DownloadExport(context.Background(), admin, status.JobID); err != nil {
		t.Fatalf("admin DownloadExport failed: %v", err)
	}

	csvReader := csv.NewReader(bytes.NewReader(downloaded.Data))
	records, err := csvReader.ReadAll()
	if err != nil {
		t.Fatalf("parse generated CSV: %v", err)
	}
	if len(records) != 3 {
		t.Fatalf("expected header + 2 rows, got %d records", len(records))
	}
	// Verify CSV formula injection sanitization on text columns, while numeric delta remains "-5".
	if !strings.HasPrefix(records[1][3], "'=") {
		t.Fatalf("expected formula cell sanitized with leading apostrophe, got %q", records[1][3])
	}
	if !strings.HasPrefix(records[1][9], "'+") {
		t.Fatalf("expected leading + reason sanitized, got %q", records[1][9])
	}
	if records[1][5] != "-5" || records[1][7] != "YES" {
		t.Fatalf("unexpected numeric/voided CSV values: %+v", records[1])
	}
	if records[2][8] != "1" {
		t.Fatalf("expected reverses movement id 1, got %q", records[2][8])
	}
}

func TestExportServiceMultiPagePDF(t *testing.T) {
	now := time.Date(2026, 12, 25, 11, 0, 0, 0, time.UTC)
	rows := make([]store.ListStockMovementsRow, 0, 35)
	for i := 1; i <= 35; i++ {
		rows = append(rows, store.ListStockMovementsRow{
			ID:             int64(i),
			ProductID:      1,
			ProductSku:     fmt.Sprintf("SKU-%03d", i),
			ProductName:    fmt.Sprintf("Item (%d) \\ Unit", i),
			CreatedBy:      1,
			CreatedByEmail: "admin@local",
			MovementType:   store.StockMovementsMovementTypeIN,
			QuantityDelta:  10,
			BalanceAfter:   int32(i * 10),
			Reason:         "Batch receiving",
			IsVoided:       i == 3,
			CreatedAt:      now,
		})
	}

	fq := &fakeExportQuerier{rows: rows}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := NewExportService(fq, nil, time.Hour, logger)
	svc.nowFn = func() time.Time { return now }

	artifact, err := svc.GenerateLedgerExport(context.Background(), ExportLedgerPayload{
		JobID:             "pdf-job-1",
		RequestedByUserID: 1,
		Format:            ExportFormatPDF,
	})
	if err != nil {
		t.Fatalf("GenerateLedgerExport(pdf) failed: %v", err)
	}
	if artifact.ContentType != "application/pdf" || artifact.RowCount != 35 {
		t.Fatalf("unexpected PDF metadata: contentType=%q rows=%d", artifact.ContentType, artifact.RowCount)
	}

	pdfStr := string(artifact.Data)
	if !strings.HasPrefix(pdfStr, "%PDF-1.4\n") || !strings.HasSuffix(pdfStr, "%%EOF\n") {
		t.Fatal("generated PDF missing required PDF-1.4 header or EOF trailer")
	}
	if !strings.Contains(pdfStr, "xref\n") || !strings.Contains(pdfStr, "/Count 2") {
		t.Fatal("expected valid xref table and 2 pages for 35 rows")
	}
	if !strings.Contains(pdfStr, "Page 1 of 2") || !strings.Contains(pdfStr, "Page 2 of 2") {
		t.Fatal("expected pagination footers on both pages")
	}
	if !strings.Contains(pdfStr, "VOIDED") {
		t.Fatal("expected VOIDED marker in PDF output")
	}
	if !strings.Contains(pdfStr, `Item \(1\) \\ Unit`) {
		t.Fatal("expected parentheses and backslashes escaped in PDF string literal")
	}
}
