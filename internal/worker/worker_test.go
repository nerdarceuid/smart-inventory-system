package worker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/hibiken/asynq"

	"github.com/nerdarceuid/smart-inventory-system/internal/service"
)

type stubForecastRunner struct {
	called  int
	summary service.ForecastSummary
	err     error
}

func (s *stubForecastRunner) EvaluateAllProducts(_ context.Context) (service.ForecastSummary, error) {
	s.called++
	return s.summary, s.err
}

type stubAlertNotifier struct {
	alertIDs []int64
	err      error
}

func (s *stubAlertNotifier) SendAlertNotification(_ context.Context, alertID int64) error {
	s.alertIDs = append(s.alertIDs, alertID)
	return s.err
}

type stubLedgerExporter struct {
	payloads []service.ExportLedgerPayload
	artifact service.ExportArtifact
	err      error
}

func (s *stubLedgerExporter) GenerateLedgerExport(_ context.Context, payload service.ExportLedgerPayload) (service.ExportArtifact, error) {
	s.payloads = append(s.payloads, payload)
	return s.artifact, s.err
}

func TestWorkerMuxHandlesAllPhase7Tasks(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	forecast := &stubForecastRunner{summary: service.ForecastSummary{EvaluatedProducts: 12, AlertsCreated: 2}}
	notifier := &stubAlertNotifier{}
	exporter := &stubLedgerExporter{
		artifact: service.ExportArtifact{
			JobID:    "job-123",
			Format:   service.ExportFormatCSV,
			Filename: "stock-ledger.csv",
			RowCount: 5,
			Data:     []byte("id\n1\n"),
		},
	}

	h := NewHandler(forecast, notifier, exporter, logger)
	mux := h.Mux()

	// 1. forecast:calculate_burn_rates
	if err := mux.ProcessTask(context.Background(), NewForecastBurnRatesTask()); err != nil {
		t.Fatalf("forecast task failed: %v", err)
	}
	if forecast.called != 1 {
		t.Fatalf("expected forecast called once, got %d", forecast.called)
	}

	// 2. notify:send_alert
	notifyTask, err := NewNotifySendAlertTask(77)
	if err != nil {
		t.Fatalf("NewNotifySendAlertTask failed: %v", err)
	}
	if err := mux.ProcessTask(context.Background(), notifyTask); err != nil {
		t.Fatalf("notify task failed: %v", err)
	}
	if len(notifier.alertIDs) != 1 || notifier.alertIDs[0] != 77 {
		t.Fatalf("expected alertID 77, got %+v", notifier.alertIDs)
	}

	// 3. export:audit_ledger
	exportTask, err := NewExportAuditLedgerTask(service.ExportLedgerPayload{
		JobID:             "job-123",
		RequestedByUserID: 9,
		Format:            service.ExportFormatCSV,
	})
	if err != nil {
		t.Fatalf("NewExportAuditLedgerTask failed: %v", err)
	}
	if err := mux.ProcessTask(context.Background(), exportTask); err != nil {
		t.Fatalf("export task failed: %v", err)
	}
	if len(exporter.payloads) != 1 || exporter.payloads[0].JobID != "job-123" {
		t.Fatalf("unexpected exporter payloads: %+v", exporter.payloads)
	}

	// 4. Malformed payloads return asynq.SkipRetry so poison pills don't spin.
	badNotify := asynq.NewTask(TypeNotifySendAlert, []byte(`{"alert_id":0}`))
	if err := mux.ProcessTask(context.Background(), badNotify); !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("expected SkipRetry on invalid alert_id, got %v", err)
	}

	badJSON := asynq.NewTask(TypeExportAuditLedger, []byte(`{bad-json`))
	if err := mux.ProcessTask(context.Background(), badJSON); !errors.Is(err, asynq.SkipRetry) {
		t.Fatalf("expected SkipRetry on malformed export JSON, got %v", err)
	}

	// 5. Payload round-trip check
	var decoded NotifySendAlertPayload
	if err := json.Unmarshal(notifyTask.Payload(), &decoded); err != nil || decoded.AlertID != 77 {
		t.Fatalf("unexpected notify task payload: %v %+v", err, decoded)
	}
}
