package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hibiken/asynq"

	"github.com/nerdarceuid/smart-inventory-system/internal/config"
	"github.com/nerdarceuid/smart-inventory-system/internal/service"
)

const (
	// TypeForecastBurnRates runs the nightly 30-day burn-rate analysis and alert deduplication pass.
	TypeForecastBurnRates = "forecast:calculate_burn_rates"
	// TypeNotifySendAlert sends minimal outbound email/webhook warnings for a single OPEN alert.
	TypeNotifySendAlert = "notify:send_alert"
	// TypeExportAuditLedger generates a CSV or PDF audit ledger export in the background.
	TypeExportAuditLedger = "export:audit_ledger"

	// QueueCritical processes time-sensitive alert notifications.
	QueueCritical = "critical"
	// QueueDefault processes scheduled forecasting jobs.
	QueueDefault = "default"
	// QueueExports processes asynchronous CSV/PDF ledger exports.
	QueueExports = "exports"

	defaultNotifyTimeout    = 30 * time.Second
	defaultNotifyMaxRetry   = 5
	defaultForecastTimeout  = 5 * time.Minute
	defaultForecastMaxRetry = 3
	defaultExportTimeout    = 2 * time.Minute
	defaultExportMaxRetry   = 2
)

// NotifySendAlertPayload identifies the alert to notify on.
type NotifySendAlertPayload struct {
	AlertID int64 `json:"alert_id"`
}

// RedisConnOpt builds an Asynq RedisClientOpt from typed application config.
func RedisConnOpt(cfg config.Config) asynq.RedisClientOpt {
	return asynq.RedisClientOpt{
		Addr:     cfg.ValkeyAddr,
		Password: cfg.ValkeyPassword,
		DB:       cfg.ValkeyDB,
	}
}

// NewForecastBurnRatesTask creates the forecast:calculate_burn_rates Asynq task.
func NewForecastBurnRatesTask() *asynq.Task {
	return asynq.NewTask(TypeForecastBurnRates, nil)
}

// NewNotifySendAlertTask creates the notify:send_alert Asynq task for alertID.
func NewNotifySendAlertTask(alertID int64) (*asynq.Task, error) {
	raw, err := json.Marshal(NotifySendAlertPayload{AlertID: alertID})
	if err != nil {
		return nil, fmt.Errorf("marshal notify:send_alert payload: %w", err)
	}
	return asynq.NewTask(TypeNotifySendAlert, raw), nil
}

// NewExportAuditLedgerTask creates the export:audit_ledger Asynq task.
func NewExportAuditLedgerTask(payload service.ExportLedgerPayload) (*asynq.Task, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal export:audit_ledger payload: %w", err)
	}
	return asynq.NewTask(TypeExportAuditLedger, raw), nil
}

// AsynqClient wraps Asynq task enqueueing and inspection behind domain service interfaces.
type AsynqClient struct {
	client    *asynq.Client
	inspector *asynq.Inspector
}

// NewAsynqClient constructs an AsynqClient backed by Valkey.
func NewAsynqClient(opt asynq.RedisClientOpt) *AsynqClient {
	return &AsynqClient{
		client:    asynq.NewClient(opt),
		inspector: asynq.NewInspector(opt),
	}
}

// Close releases both the underlying Asynq client and inspector connections.
func (c *AsynqClient) Close() error {
	var errs []error
	if c.client != nil {
		if err := c.client.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close asynq client: %w", err))
		}
	}
	if c.inspector != nil {
		if err := c.inspector.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close asynq inspector: %w", err))
		}
	}
	return errors.Join(errs...)
}

// EnqueueForecastBurnRates queues an on-demand catalog burn-rate evaluation job.
func (c *AsynqClient) EnqueueForecastBurnRates(ctx context.Context) error {
	task := NewForecastBurnRatesTask()
	_, err := c.client.EnqueueContext(
		ctx,
		task,
		asynq.Queue(QueueDefault),
		asynq.MaxRetry(defaultForecastMaxRetry),
		asynq.Timeout(defaultForecastTimeout),
	)
	if err != nil {
		return fmt.Errorf("enqueue %s: %w", TypeForecastBurnRates, err)
	}
	return nil
}

// EnqueueAlertNotification schedules a decoupled notify:send_alert task with an outage-safe deadline.
func (c *AsynqClient) EnqueueAlertNotification(ctx context.Context, alertID int64, deadline time.Time) error {
	task, err := NewNotifySendAlertTask(alertID)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.Queue(QueueCritical),
		asynq.MaxRetry(defaultNotifyMaxRetry),
		asynq.Timeout(defaultNotifyTimeout),
	}
	if !deadline.IsZero() {
		opts = append(opts, asynq.Deadline(deadline.UTC()))
	}
	if _, err := c.client.EnqueueContext(ctx, task, opts...); err != nil {
		return fmt.Errorf("enqueue %s for alert %d: %w", TypeNotifySendAlert, alertID, err)
	}
	return nil
}

// EnqueueLedgerExport schedules a background audit ledger CSV/PDF export job with result retention.
func (c *AsynqClient) EnqueueLedgerExport(
	ctx context.Context,
	payload service.ExportLedgerPayload,
	retention time.Duration,
	deadline time.Time,
) error {
	task, err := NewExportAuditLedgerTask(payload)
	if err != nil {
		return err
	}
	opts := []asynq.Option{
		asynq.TaskID(payload.JobID),
		asynq.Queue(QueueExports),
		asynq.MaxRetry(defaultExportMaxRetry),
		asynq.Timeout(defaultExportTimeout),
		asynq.Retention(retention),
	}
	if !deadline.IsZero() {
		opts = append(opts, asynq.Deadline(deadline.UTC()))
	}
	if _, err := c.client.EnqueueContext(ctx, task, opts...); err != nil {
		return fmt.Errorf("enqueue %s job %s: %w", TypeExportAuditLedger, payload.JobID, err)
	}
	return nil
}

// GetLedgerExportJob inspects the Asynq task state and retained result bytes for jobID.
func (c *AsynqClient) GetLedgerExportJob(_ context.Context, jobID string) (service.ExportJobRecord, error) {
	info, err := c.inspector.GetTaskInfo(QueueExports, jobID)
	if err != nil {
		if errors.Is(err, asynq.ErrTaskNotFound) || errors.Is(err, asynq.ErrQueueNotFound) {
			return service.ExportJobRecord{}, service.ErrNotFound
		}
		return service.ExportJobRecord{}, fmt.Errorf("inspect export job %s: %w", jobID, err)
	}

	return service.ExportJobRecord{
		JobID:     info.ID,
		State:     mapAsynqTaskState(info.State),
		Payload:   info.Payload,
		Result:    info.Result,
		LastError: info.LastErr,
	}, nil
}

func mapAsynqTaskState(state asynq.TaskState) string {
	switch state {
	case asynq.TaskStateCompleted:
		return service.ExportStateReady
	case asynq.TaskStateArchived:
		return service.ExportStateFailed
	default:
		return service.ExportStateProcessing
	}
}
