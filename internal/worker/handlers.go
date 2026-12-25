package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/hibiken/asynq"

	"github.com/nerdarceuid/smart-inventory-system/internal/config"
	"github.com/nerdarceuid/smart-inventory-system/internal/service"
)

// ForecastRunner abstracts catalog burn-rate evaluation for worker task handling and testing.
type ForecastRunner interface {
	EvaluateAllProducts(ctx context.Context) (service.ForecastSummary, error)
}

// AlertNotifier abstracts outbound alert notification delivery for worker task handling and testing.
type AlertNotifier interface {
	SendAlertNotification(ctx context.Context, alertID int64) error
}

// LedgerExporter abstracts background CSV/PDF audit ledger generation for worker task handling and testing.
type LedgerExporter interface {
	GenerateLedgerExport(ctx context.Context, payload service.ExportLedgerPayload) (service.ExportArtifact, error)
}

// Handler wires Asynq task handlers to domain services.
type Handler struct {
	forecast ForecastRunner
	notifier AlertNotifier
	exporter LedgerExporter
	logger   *slog.Logger
}

// NewHandler constructs a worker Handler.
func NewHandler(forecast ForecastRunner, notifier AlertNotifier, exporter LedgerExporter, logger *slog.Logger) *Handler {
	return &Handler{
		forecast: forecast,
		notifier: notifier,
		exporter: exporter,
		logger:   logger,
	}
}

// Mux returns an Asynq ServeMux registered with all Phase 7 task handlers.
func (h *Handler) Mux() *asynq.ServeMux {
	mux := asynq.NewServeMux()
	mux.HandleFunc(TypeForecastBurnRates, h.HandleForecastBurnRates)
	mux.HandleFunc(TypeNotifySendAlert, h.HandleNotifySendAlert)
	mux.HandleFunc(TypeExportAuditLedger, h.HandleExportAuditLedger)
	return mux
}

// HandleForecastBurnRates executes the nightly 30-day burn-rate analysis and alert deduplication job.
func (h *Handler) HandleForecastBurnRates(ctx context.Context, _ *asynq.Task) error {
	if h.forecast == nil {
		return fmt.Errorf("forecast runner not configured: %w", asynq.SkipRetry)
	}
	summary, err := h.forecast.EvaluateAllProducts(ctx)
	if err != nil {
		return fmt.Errorf("handle %s: %w", TypeForecastBurnRates, err)
	}
	h.logger.Info("completed forecast task",
		slog.String("task_type", TypeForecastBurnRates),
		slog.Int("evaluated_products", summary.EvaluatedProducts),
		slog.Int("alerts_created", summary.AlertsCreated),
		slog.Int("alerts_deduplicated", summary.AlertsDeduplicated),
	)
	return nil
}

// HandleNotifySendAlert delivers an alert notification; invalid payloads skip retries cleanly.
func (h *Handler) HandleNotifySendAlert(ctx context.Context, t *asynq.Task) error {
	if h.notifier == nil {
		return fmt.Errorf("alert notifier not configured: %w", asynq.SkipRetry)
	}
	var payload NotifySendAlertPayload
	if err := json.Unmarshal(t.Payload(), &payload); err != nil {
		return fmt.Errorf("decode %s payload: %w: %w", TypeNotifySendAlert, err, asynq.SkipRetry)
	}
	if payload.AlertID <= 0 {
		return fmt.Errorf("invalid alert_id %d: %w", payload.AlertID, asynq.SkipRetry)
	}

	if err := h.notifier.SendAlertNotification(ctx, payload.AlertID); err != nil {
		if errors.Is(err, service.ErrValidation) {
			return fmt.Errorf("invalid alert notification %d: %w: %w", payload.AlertID, err, asynq.SkipRetry)
		}
		return fmt.Errorf("handle %s for alert %d: %w", TypeNotifySendAlert, payload.AlertID, err)
	}
	return nil
}

// HandleExportAuditLedger generates a CSV or PDF audit ledger export and stores it in Asynq's result writer.
func (h *Handler) HandleExportAuditLedger(ctx context.Context, t *asynq.Task) error {
	if h.exporter == nil {
		return fmt.Errorf("ledger exporter not configured: %w", asynq.SkipRetry)
	}
	var payload service.ExportLedgerPayload
	if err := json.Unmarshal(t.Payload(), &payload); err != nil {
		return fmt.Errorf("decode %s payload: %w: %w", TypeExportAuditLedger, err, asynq.SkipRetry)
	}

	artifact, err := h.exporter.GenerateLedgerExport(ctx, payload)
	if err != nil {
		if errors.Is(err, service.ErrValidation) {
			return fmt.Errorf("invalid export payload %s: %w: %w", payload.JobID, err, asynq.SkipRetry)
		}
		return fmt.Errorf("handle %s job %s: %w", TypeExportAuditLedger, payload.JobID, err)
	}

	rawResult, err := json.Marshal(artifact)
	if err != nil {
		return fmt.Errorf("marshal export artifact %s: %w", payload.JobID, err)
	}

	if rw := t.ResultWriter(); rw != nil {
		if _, err := rw.Write(rawResult); err != nil {
			return fmt.Errorf("write export artifact result %s: %w", payload.JobID, err)
		}
	}
	return nil
}

// NewServer creates an Asynq worker server configured with priority queues and structured slog logging.
func NewServer(opt asynq.RedisClientOpt, cfg config.Config, logger *slog.Logger) *asynq.Server {
	return asynq.NewServer(opt, asynq.Config{
		Concurrency: cfg.WorkerConcurrency,
		Queues: map[string]int{
			QueueCritical: 6,
			QueueDefault:  3,
			QueueExports:  1,
		},
		Logger:   newSlogAdapter(logger),
		LogLevel: mapSlogLevel(cfg.LogLevel),
		ErrorHandler: asynq.ErrorHandlerFunc(func(_ context.Context, task *asynq.Task, err error) {
			logger.Error("asynq task failed",
				slog.String("task_type", task.Type()),
				slog.Any("error", err),
			)
		}),
	})
}

// NewScheduler creates an Asynq cron scheduler registered with the nightly burn-rate forecasting job.
func NewScheduler(opt asynq.RedisClientOpt, cfg config.Config, logger *slog.Logger) (*asynq.Scheduler, error) {
	scheduler := asynq.NewScheduler(opt, &asynq.SchedulerOpts{
		Location: time.UTC,
		Logger:   newSlogAdapter(logger),
		LogLevel: mapSlogLevel(cfg.LogLevel),
		PostEnqueueFunc: func(info *asynq.TaskInfo, err error) {
			if err != nil {
				logger.Error("scheduler failed to enqueue task", slog.Any("error", err))
				return
			}
			logger.Info("scheduler enqueued task",
				slog.String("task_id", info.ID),
				slog.String("task_type", info.Type),
				slog.String("queue", info.Queue),
			)
		},
	})

	entryID, err := scheduler.Register(
		cfg.ForecastCronSpec,
		NewForecastBurnRatesTask(),
		asynq.Queue(QueueDefault),
		asynq.MaxRetry(defaultForecastMaxRetry),
		asynq.Timeout(defaultForecastTimeout),
		asynq.Unique(20*time.Hour),
	)
	if err != nil {
		return nil, fmt.Errorf("register forecast cron %q: %w", cfg.ForecastCronSpec, err)
	}

	logger.Info("registered forecast cron schedule",
		slog.String("entry_id", entryID),
		slog.String("cron_spec", cfg.ForecastCronSpec),
		slog.String("task_type", TypeForecastBurnRates),
	)
	return scheduler, nil
}

type slogAdapter struct {
	logger *slog.Logger
}

func newSlogAdapter(logger *slog.Logger) *slogAdapter {
	return &slogAdapter{logger: logger}
}

func (a *slogAdapter) Debug(args ...any) {
	a.logger.Debug(fmt.Sprint(args...))
}

func (a *slogAdapter) Info(args ...any) {
	a.logger.Info(fmt.Sprint(args...))
}

func (a *slogAdapter) Warn(args ...any) {
	a.logger.Warn(fmt.Sprint(args...))
}

func (a *slogAdapter) Error(args ...any) {
	a.logger.Error(fmt.Sprint(args...))
}

func (a *slogAdapter) Fatal(args ...any) {
	a.logger.Error(fmt.Sprint(args...))
}

func mapSlogLevel(level string) asynq.LogLevel {
	switch level {
	case "debug":
		return asynq.DebugLevel
	case "warn", "warning":
		return asynq.WarnLevel
	case "error":
		return asynq.ErrorLevel
	default:
		return asynq.InfoLevel
	}
}
