package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

// AlertFilter defines status filtering and pagination for listing inventory alerts.
type AlertFilter struct {
	Status   store.AlertsStatus
	Page     int32
	PageSize int32
}

// AlertCounts holds catalog-wide alert counts grouped by lifecycle status.
type AlertCounts struct {
	Open         int64
	Acknowledged int64
	Resolved     int64
}

// AlertListResult holds paginated alert rows, counts, and pagination metadata.
type AlertListResult struct {
	Items      []store.ListAlertsRow
	Total      int64
	Page       int32
	PageSize   int32
	TotalPages int32
	Counts     AlertCounts
}

// AlertService manages stock/forecast alert listing and operator acknowledge/resolve transitions.
type AlertService struct {
	queries   store.Querier
	publisher EventPublisher
	logger    *slog.Logger
}

// NewAlertService constructs an AlertService.
func NewAlertService(queries store.Querier, logger *slog.Logger) *AlertService {
	return &AlertService{
		queries: queries,
		logger:  logger,
	}
}

// SetEventPublisher attaches a best-effort post-commit publisher for live SSE alert badge updates.
func (s *AlertService) SetEventPublisher(pub EventPublisher) {
	s.publisher = pub
}

// ListAlerts returns paginated alerts filtered by optional status along with global status counts.
func (s *AlertService) ListAlerts(ctx context.Context, actor Actor, filter AlertFilter) (AlertListResult, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF, store.UsersRoleVIEWER); err != nil {
		return AlertListResult{}, err
	}

	limit, offset, currentPage := normalizePagination(filter.Page, filter.PageSize, 25, 100)

	var statusParam store.NullAlertsStatus
	if normalized, ok := normalizeAlertStatusFilter(filter.Status); ok {
		statusParam = store.NullAlertsStatus{
			AlertsStatus: normalized,
			Valid:        true,
		}
	} else if strings.TrimSpace(string(filter.Status)) != "" {
		return AlertListResult{}, fmt.Errorf("invalid alert status filter %q: %w", filter.Status, ErrValidation)
	}

	items, err := s.queries.ListAlerts(ctx, store.ListAlertsParams{
		Status: statusParam,
		Limit:  limit,
		Offset: offset,
	})
	if err != nil {
		return AlertListResult{}, fmt.Errorf("list alerts: %w", err)
	}

	total, err := s.queries.CountAlerts(ctx, store.CountAlertsParams{Status: statusParam})
	if err != nil {
		return AlertListResult{}, fmt.Errorf("count alerts: %w", err)
	}

	countsRow, err := s.queries.GetAlertCountsByStatus(ctx)
	if err != nil {
		return AlertListResult{}, fmt.Errorf("get alert counts by status: %w", err)
	}

	return AlertListResult{
		Items:      items,
		Total:      total,
		Page:       currentPage,
		PageSize:   limit,
		TotalPages: calcTotalPages(total, limit),
		Counts: AlertCounts{
			Open:         countsRow.OpenCount,
			Acknowledged: countsRow.AcknowledgedCount,
			Resolved:     countsRow.ResolvedCount,
		},
	}, nil
}

// AcknowledgeAlert transitions an OPEN alert to ACKNOWLEDGED (Admin or Staff only) and updates SSE badges.
func (s *AlertService) AcknowledgeAlert(ctx context.Context, actor Actor, alertID int64) (store.GetAlertByIDRow, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF); err != nil {
		return store.GetAlertByIDRow{}, err
	}
	if alertID <= 0 {
		return store.GetAlertByIDRow{}, fmt.Errorf("invalid alert id %d: %w", alertID, ErrValidation)
	}

	res, err := s.queries.AcknowledgeAlert(ctx, alertID)
	if err != nil {
		return store.GetAlertByIDRow{}, fmt.Errorf("acknowledge alert %d: %w", alertID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return store.GetAlertByIDRow{}, fmt.Errorf("check acknowledge rows affected for %d: %w", alertID, err)
	}

	current, err := s.queries.GetAlertByID(ctx, alertID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.GetAlertByIDRow{}, ErrNotFound
		}
		return store.GetAlertByIDRow{}, fmt.Errorf("load alert %d: %w", alertID, err)
	}
	if affected == 0 {
		return store.GetAlertByIDRow{}, fmt.Errorf("alert %d is already %s: %w", alertID, current.Status, ErrConflict)
	}

	s.logger.Info("alert acknowledged",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("alert_id", current.ID),
		slog.String("sku", current.ProductSku),
	)
	s.publishAlertBadge(ctx, current)
	return current, nil
}

// ResolveAlert transitions an OPEN or ACKNOWLEDGED alert to RESOLVED (Admin or Staff only) and updates SSE badges.
func (s *AlertService) ResolveAlert(ctx context.Context, actor Actor, alertID int64) (store.GetAlertByIDRow, error) {
	if err := RequireRole(actor, store.UsersRoleADMIN, store.UsersRoleSTAFF); err != nil {
		return store.GetAlertByIDRow{}, err
	}
	if alertID <= 0 {
		return store.GetAlertByIDRow{}, fmt.Errorf("invalid alert id %d: %w", alertID, ErrValidation)
	}

	res, err := s.queries.ResolveAlert(ctx, alertID)
	if err != nil {
		return store.GetAlertByIDRow{}, fmt.Errorf("resolve alert %d: %w", alertID, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return store.GetAlertByIDRow{}, fmt.Errorf("check resolve rows affected for %d: %w", alertID, err)
	}

	current, err := s.queries.GetAlertByID(ctx, alertID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return store.GetAlertByIDRow{}, ErrNotFound
		}
		return store.GetAlertByIDRow{}, fmt.Errorf("load alert %d: %w", alertID, err)
	}
	if affected == 0 {
		return store.GetAlertByIDRow{}, fmt.Errorf("alert %d is already resolved: %w", alertID, ErrConflict)
	}

	s.logger.Info("alert resolved",
		slog.Int64("actor_id", actor.UserID),
		slog.Int64("alert_id", current.ID),
		slog.String("sku", current.ProductSku),
	)
	s.publishAlertBadge(ctx, current)
	return current, nil
}

func (s *AlertService) publishAlertBadge(ctx context.Context, alert store.GetAlertByIDRow) {
	if s.publisher == nil {
		return
	}
	openCount, err := s.queries.CountOpenAlerts(ctx)
	if err != nil {
		s.logger.Warn("count open alerts after status transition", slog.Any("error", err))
		return
	}
	if err := s.publisher.PublishAlertUpdate(ctx, AlertUpdateEvent{
		OpenCount: openCount,
		ProductID: alert.ProductID,
		SKU:       alert.ProductSku,
		AlertType: string(alert.AlertType),
	}); err != nil {
		s.logger.Warn("publish alert update event", slog.Int64("alert_id", alert.ID), slog.Any("error", err))
	}
}

func normalizeAlertStatusFilter(raw store.AlertsStatus) (store.AlertsStatus, bool) {
	switch store.AlertsStatus(strings.ToUpper(strings.TrimSpace(string(raw)))) {
	case store.AlertsStatusOPEN:
		return store.AlertsStatusOPEN, true
	case store.AlertsStatusACKNOWLEDGED:
		return store.AlertsStatusACKNOWLEDGED, true
	case store.AlertsStatusRESOLVED:
		return store.AlertsStatusRESOLVED, true
	default:
		return "", false
	}
}
