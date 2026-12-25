package service

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

const (
	// ExportFormatCSV generates an RFC 4180 CSV file of audit ledger entries.
	ExportFormatCSV = "csv"
	// ExportFormatPDF generates a printable tabular PDF audit ledger report.
	ExportFormatPDF = "pdf"

	// ExportStateProcessing indicates the Asynq export task is queued or actively running.
	ExportStateProcessing = "processing"
	// ExportStateReady indicates the export artifact is ready for download.
	ExportStateReady = "ready"
	// ExportStateFailed indicates the export task failed after exhausting retries.
	ExportStateFailed = "failed"

	defaultExportRetentionTTL = 1 * time.Hour
	defaultExportJobDeadline  = 15 * time.Minute
	exportBatchSize           = int32(500)
	maxExportRows             = 10000
)

// ExportLedgerRequest describes a user's request to generate a background audit ledger export.
type ExportLedgerRequest struct {
	Format string
	Filter StockMovementFilter
}

// ExportLedgerPayload is serialized into the Asynq export:audit_ledger task.
type ExportLedgerPayload struct {
	JobID             string                           `json:"job_id"`
	RequestedByUserID int64                            `json:"requested_by_user_id"`
	RequestedByEmail  string                           `json:"requested_by_email"`
	Format            string                           `json:"format"`
	ProductID         int64                            `json:"product_id,omitempty"`
	MovementType      store.StockMovementsMovementType `json:"movement_type,omitempty"`
	FromDate          string                           `json:"from_date,omitempty"`
	ToDate            string                           `json:"to_date,omitempty"`
	RequestedAt       time.Time                        `json:"requested_at"`
}

// ExportArtifact holds the generated export file bytes and metadata stored in the Asynq task result.
type ExportArtifact struct {
	JobID             string    `json:"job_id"`
	RequestedByUserID int64     `json:"requested_by_user_id"`
	Format            string    `json:"format"`
	Filename          string    `json:"filename"`
	ContentType       string    `json:"content_type"`
	RowCount          int       `json:"row_count"`
	Truncated         bool      `json:"truncated"`
	GeneratedAt       time.Time `json:"generated_at"`
	Data              []byte    `json:"data"`
}

// ExportJobStatus summarizes the current state of an asynchronous export job for the UI.
type ExportJobStatus struct {
	JobID        string
	Format       string
	State        string
	Filename     string
	RowCount     int
	Truncated    bool
	GeneratedAt  time.Time
	ErrorMessage string
}

// ExportJobRecord mirrors Asynq task inspection state for a ledger export job.
type ExportJobRecord struct {
	JobID     string
	State     string
	Payload   []byte
	Result    []byte
	LastError string
}

// ExportJobStore abstracts Asynq client enqueueing and inspector lookups for audit ledger exports.
type ExportJobStore interface {
	EnqueueLedgerExport(ctx context.Context, payload ExportLedgerPayload, retention time.Duration, deadline time.Time) error
	GetLedgerExportJob(ctx context.Context, jobID string) (ExportJobRecord, error)
}

// ExportService coordinates background CSV/PDF audit ledger exports with dual-layer RBAC and ownership checks.
type ExportService struct {
	queries      store.Querier
	jobs         ExportJobStore
	retentionTTL time.Duration
	logger       *slog.Logger
	nowFn        func() time.Time
}

// NewExportService constructs an ExportService.
func NewExportService(queries store.Querier, jobs ExportJobStore, retentionTTL time.Duration, logger *slog.Logger) *ExportService {
	if retentionTTL <= 0 {
		retentionTTL = defaultExportRetentionTTL
	}
	return &ExportService{
		queries:      queries,
		jobs:         jobs,
		retentionTTL: retentionTTL,
		logger:       logger,
		nowFn:        func() time.Time { return time.Now().UTC() },
	}
}

// EnqueueLedgerExport validates access and filters, then enqueues a background export job on Asynq.
func (s *ExportService) EnqueueLedgerExport(ctx context.Context, actor Actor, req ExportLedgerRequest) (ExportJobStatus, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return ExportJobStatus{}, err
	}
	if s.jobs == nil {
		return ExportJobStatus{}, fmt.Errorf("export job store not configured")
	}

	format, err := normalizeExportFormat(req.Format)
	if err != nil {
		return ExportJobStatus{}, err
	}
	if _, _, _, _, err := parseStockMovementFilter(req.Filter); err != nil {
		return ExportJobStatus{}, err
	}

	now := s.nowFn().UTC()
	jobID := uuid.NewString()
	payload := ExportLedgerPayload{
		JobID:             jobID,
		RequestedByUserID: actor.UserID,
		RequestedByEmail:  actor.Email,
		Format:            format,
		ProductID:         req.Filter.ProductID,
		MovementType:      store.StockMovementsMovementType(strings.ToUpper(strings.TrimSpace(string(req.Filter.MovementType)))),
		FromDate:          strings.TrimSpace(req.Filter.FromDate),
		ToDate:            strings.TrimSpace(req.Filter.ToDate),
		RequestedAt:       now,
	}

	if err := s.jobs.EnqueueLedgerExport(ctx, payload, s.retentionTTL, now.Add(defaultExportJobDeadline)); err != nil {
		return ExportJobStatus{}, fmt.Errorf("enqueue ledger export %s: %w", jobID, err)
	}

	s.logger.Info("ledger export queued",
		slog.String("job_id", jobID),
		slog.Int64("actor_id", actor.UserID),
		slog.String("format", format),
	)
	return ExportJobStatus{
		JobID:  jobID,
		Format: format,
		State:  ExportStateProcessing,
	}, nil
}

// GetExportStatus returns the current status of a queued or completed export job.
func (s *ExportService) GetExportStatus(ctx context.Context, actor Actor, jobID string) (ExportJobStatus, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return ExportJobStatus{}, err
	}
	rec, payload, err := s.loadAuthorizedJob(ctx, actor, jobID)
	if err != nil {
		return ExportJobStatus{}, err
	}

	status := ExportJobStatus{
		JobID:  rec.JobID,
		Format: payload.Format,
		State:  rec.State,
	}

	switch rec.State {
	case ExportStateReady:
		var artifact ExportArtifact
		if err := json.Unmarshal(rec.Result, &artifact); err != nil {
			return ExportJobStatus{}, fmt.Errorf("decode export artifact metadata %s: %w", rec.JobID, err)
		}
		status.Filename = artifact.Filename
		status.RowCount = artifact.RowCount
		status.Truncated = artifact.Truncated
		status.GeneratedAt = artifact.GeneratedAt
	case ExportStateFailed:
		status.ErrorMessage = "Export generation failed. Please try again."
	}

	return status, nil
}

// DownloadExport returns the completed CSV or PDF artifact bytes after verifying actor ownership.
func (s *ExportService) DownloadExport(ctx context.Context, actor Actor, jobID string) (ExportArtifact, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return ExportArtifact{}, err
	}
	rec, _, err := s.loadAuthorizedJob(ctx, actor, jobID)
	if err != nil {
		return ExportArtifact{}, err
	}

	switch rec.State {
	case ExportStateReady:
		var artifact ExportArtifact
		if err := json.Unmarshal(rec.Result, &artifact); err != nil {
			return ExportArtifact{}, fmt.Errorf("decode export artifact %s: %w", rec.JobID, err)
		}
		return artifact, nil
	case ExportStateFailed:
		return ExportArtifact{}, ErrExportFailed
	default:
		return ExportArtifact{}, ErrExportNotReady
	}
}

// GenerateLedgerExport executes inside the Asynq worker to build the CSV or PDF audit ledger artifact.
func (s *ExportService) GenerateLedgerExport(ctx context.Context, payload ExportLedgerPayload) (ExportArtifact, error) {
	format, err := normalizeExportFormat(payload.Format)
	if err != nil {
		return ExportArtifact{}, err
	}

	productParam, typeParam, fromParam, toParam, err := parseStockMovementFilter(StockMovementFilter{
		ProductID:    payload.ProductID,
		MovementType: payload.MovementType,
		FromDate:     payload.FromDate,
		ToDate:       payload.ToDate,
	})
	if err != nil {
		return ExportArtifact{}, err
	}

	rows := make([]store.ListStockMovementsRow, 0, exportBatchSize)
	truncated := false

	for offset := int32(0); len(rows) < maxExportRows; offset += exportBatchSize {
		remaining := maxExportRows - len(rows)
		limit := exportBatchSize
		// Request 1 extra row on the final page to detect truncation accurately.
		if int(limit) > remaining+1 {
			limit = int32(remaining + 1)
		}

		batch, err := s.queries.ListStockMovements(ctx, store.ListStockMovementsParams{
			ProductID:     productParam,
			MovementType:  typeParam,
			FromCreatedAt: fromParam,
			ToCreatedAt:   toParam,
			Limit:         limit,
			Offset:        offset,
		})
		if err != nil {
			return ExportArtifact{}, fmt.Errorf("query stock movements for export at offset %d: %w", offset, err)
		}
		if len(batch) == 0 {
			break
		}

		if len(rows)+len(batch) > maxExportRows {
			rows = append(rows, batch[:maxExportRows-len(rows)]...)
			truncated = true
			break
		}
		rows = append(rows, batch...)
		if len(batch) < int(limit) {
			break
		}
	}

	now := s.nowFn().UTC()
	stamp := now.Format("20060102-150405Z")

	var data []byte
	var contentType string
	var filename string

	switch format {
	case ExportFormatCSV:
		data, err = renderLedgerCSV(rows)
		if err != nil {
			return ExportArtifact{}, fmt.Errorf("render ledger csv: %w", err)
		}
		contentType = "text/csv; charset=utf-8"
		filename = fmt.Sprintf("stock-ledger-%s.csv", stamp)
	case ExportFormatPDF:
		filterDesc := buildExportFilterSummary(payload, truncated)
		data, err = renderLedgerPDF(rows, now, filterDesc)
		if err != nil {
			return ExportArtifact{}, fmt.Errorf("render ledger pdf: %w", err)
		}
		contentType = "application/pdf"
		filename = fmt.Sprintf("stock-ledger-%s.pdf", stamp)
	}

	s.logger.Info("ledger export generated",
		slog.String("job_id", payload.JobID),
		slog.String("format", format),
		slog.Int("row_count", len(rows)),
		slog.Bool("truncated", truncated),
		slog.Int("bytes", len(data)),
	)

	return ExportArtifact{
		JobID:             payload.JobID,
		RequestedByUserID: payload.RequestedByUserID,
		Format:            format,
		Filename:          filename,
		ContentType:       contentType,
		RowCount:          len(rows),
		Truncated:         truncated,
		GeneratedAt:       now,
		Data:              data,
	}, nil
}

func (s *ExportService) loadAuthorizedJob(ctx context.Context, actor Actor, jobID string) (ExportJobRecord, ExportLedgerPayload, error) {
	if s.jobs == nil {
		return ExportJobRecord{}, ExportLedgerPayload{}, fmt.Errorf("export job store not configured")
	}
	cleanID := strings.TrimSpace(jobID)
	if _, err := uuid.Parse(cleanID); err != nil {
		return ExportJobRecord{}, ExportLedgerPayload{}, fmt.Errorf("invalid export job id: %w", ErrValidation)
	}

	rec, err := s.jobs.GetLedgerExportJob(ctx, cleanID)
	if err != nil {
		return ExportJobRecord{}, ExportLedgerPayload{}, err
	}

	var payload ExportLedgerPayload
	if err := json.Unmarshal(rec.Payload, &payload); err != nil {
		return ExportJobRecord{}, ExportLedgerPayload{}, fmt.Errorf("decode export job payload %s: %w", cleanID, err)
	}

	if payload.RequestedByUserID != actor.UserID && actor.Role != store.UsersRoleADMIN {
		return ExportJobRecord{}, ExportLedgerPayload{}, ErrForbidden
	}

	return rec, payload, nil
}

func normalizeExportFormat(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ExportFormatCSV:
		return ExportFormatCSV, nil
	case ExportFormatPDF:
		return ExportFormatPDF, nil
	default:
		return "", fmt.Errorf("unsupported export format %q: %w", raw, ErrValidation)
	}
}

func parseStockMovementFilter(filter StockMovementFilter) (
	sql.NullInt64,
	store.NullStockMovementsMovementType,
	sql.NullTime,
	sql.NullTime,
	error,
) {
	var productParam sql.NullInt64
	if filter.ProductID > 0 {
		productParam = sql.NullInt64{Int64: filter.ProductID, Valid: true}
	}

	var typeParam store.NullStockMovementsMovementType
	if normalizedType, ok := normalizeMovementTypeFilter(filter.MovementType); ok {
		typeParam = store.NullStockMovementsMovementType{
			StockMovementsMovementType: normalizedType,
			Valid:                      true,
		}
	} else if strings.TrimSpace(string(filter.MovementType)) != "" {
		return sql.NullInt64{}, store.NullStockMovementsMovementType{}, sql.NullTime{}, sql.NullTime{}, fmt.Errorf("invalid movement_type filter: %w", ErrValidation)
	}

	var fromParam sql.NullTime
	if raw := strings.TrimSpace(filter.FromDate); raw != "" {
		parsed, err := time.Parse("2006-01-02", raw)
		if err != nil {
			return sql.NullInt64{}, store.NullStockMovementsMovementType{}, sql.NullTime{}, sql.NullTime{}, fmt.Errorf("invalid from date: %w", ErrValidation)
		}
		fromParam = sql.NullTime{Time: parsed.UTC(), Valid: true}
	}

	var toParam sql.NullTime
	if raw := strings.TrimSpace(filter.ToDate); raw != "" {
		parsed, err := time.Parse("2006-01-02", raw)
		if err != nil {
			return sql.NullInt64{}, store.NullStockMovementsMovementType{}, sql.NullTime{}, sql.NullTime{}, fmt.Errorf("invalid to date: %w", ErrValidation)
		}
		endOfDay := parsed.UTC().Add(23*time.Hour + 59*time.Minute + 59*time.Second)
		toParam = sql.NullTime{Time: endOfDay, Valid: true}
	}

	if fromParam.Valid && toParam.Valid && fromParam.Time.After(toParam.Time) {
		return sql.NullInt64{}, store.NullStockMovementsMovementType{}, sql.NullTime{}, sql.NullTime{}, fmt.Errorf("from date cannot be after to date: %w", ErrValidation)
	}

	return productParam, typeParam, fromParam, toParam, nil
}

func renderLedgerCSV(rows []store.ListStockMovementsRow) ([]byte, error) {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)

	headers := []string{
		"Movement ID",
		"Timestamp (UTC)",
		"SKU",
		"Product Name",
		"Movement Type",
		"Quantity Delta",
		"Balance After",
		"Voided",
		"Reverses Movement ID",
		"Reason",
		"Recorded By",
	}
	if err := w.Write(headers); err != nil {
		return nil, err
	}

	for _, row := range rows {
		voidedStr := "NO"
		if row.IsVoided {
			voidedStr = "YES"
		}
		reversesStr := ""
		if row.VoidedMovementID.Valid {
			reversesStr = strconv.FormatInt(row.VoidedMovementID.Int64, 10)
		}

		record := []string{
			strconv.FormatInt(row.ID, 10),
			row.CreatedAt.UTC().Format("2006-01-02 15:04:05"),
			sanitizeCSVText(row.ProductSku),
			sanitizeCSVText(row.ProductName),
			string(row.MovementType),
			strconv.FormatInt(int64(row.QuantityDelta), 10),
			strconv.FormatInt(int64(row.BalanceAfter), 10),
			voidedStr,
			reversesStr,
			sanitizeCSVText(row.Reason),
			sanitizeCSVText(row.CreatedByEmail),
		}
		if err := w.Write(record); err != nil {
			return nil, err
		}
	}

	w.Flush()
	if err := w.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// sanitizeCSVText neutralizes spreadsheet formula injection in free-text CSV cells.
func sanitizeCSVText(v string) string {
	if v == "" {
		return v
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	default:
		return v
	}
}

func buildExportFilterSummary(payload ExportLedgerPayload, truncated bool) string {
	parts := make([]string, 0, 5)
	if payload.ProductID > 0 {
		parts = append(parts, fmt.Sprintf("Product #%d", payload.ProductID))
	}
	if payload.MovementType != "" {
		parts = append(parts, fmt.Sprintf("Type=%s", payload.MovementType))
	}
	if payload.FromDate != "" {
		parts = append(parts, fmt.Sprintf("From=%s", payload.FromDate))
	}
	if payload.ToDate != "" {
		parts = append(parts, fmt.Sprintf("To=%s", payload.ToDate))
	}
	if len(parts) == 0 {
		parts = append(parts, "All movements")
	}
	if truncated {
		parts = append(parts, fmt.Sprintf("Capped at %d rows", maxExportRows))
	}
	return strings.Join(parts, " | ")
}
