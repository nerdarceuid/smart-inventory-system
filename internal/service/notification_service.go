package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"strings"
	"time"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

const defaultNotificationHTTPTimeout = 10 * time.Second

// NotificationConfig holds optional outbound SMTP and Webhook settings for stock alerts.
type NotificationConfig struct {
	AppBaseURL    string
	SMTPHost      string
	SMTPPort      int
	SMTPUsername  string
	SMTPPassword  string
	EmailFrom     string
	EmailTo       []string
	WebhookURL    string
	WebhookSecret string
}

// AlertWebhookPayload carries minimal operational details (no unit costs or financial dumps).
type AlertWebhookPayload struct {
	AlertID      int64     `json:"alert_id"`
	AlertType    string    `json:"alert_type"`
	SKU          string    `json:"sku"`
	ProductName  string    `json:"product_name"`
	CurrentQty   int32     `json:"current_qty"`
	ReorderPoint int32     `json:"reorder_point"`
	Message      string    `json:"message"`
	Link         string    `json:"link"`
	CreatedAt    time.Time `json:"created_at"`
}

// EmailSender abstracts SMTP delivery for unit testing.
type EmailSender interface {
	Send(ctx context.Context, from string, to []string, subject, body string) error
}

// NotificationService delivers minimal stock alerts over SMTP/webhook and broadcasts live SSE badge updates.
type NotificationService struct {
	queries     store.Querier
	publisher   EventPublisher
	cfg         NotificationConfig
	httpClient  *http.Client
	emailSender EmailSender
	logger      *slog.Logger
}

// NewNotificationService constructs a NotificationService.
func NewNotificationService(queries store.Querier, cfg NotificationConfig, logger *slog.Logger) *NotificationService {
	svc := &NotificationService{
		queries: queries,
		cfg:     cfg,
		httpClient: &http.Client{
			Timeout: defaultNotificationHTTPTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		logger: logger,
	}
	if strings.TrimSpace(cfg.SMTPHost) != "" {
		svc.emailSender = &smtpEmailSender{
			host:     strings.TrimSpace(cfg.SMTPHost),
			port:     cfg.SMTPPort,
			username: cfg.SMTPUsername,
			password: cfg.SMTPPassword,
		}
	}
	return svc
}

// SetEventPublisher attaches a best-effort publisher for real-time SSE alert badge updates.
func (s *NotificationService) SetEventPublisher(pub EventPublisher) {
	s.publisher = pub
}

// SetHTTPClient overrides the HTTP client used for webhook delivery (primarily for testing).
func (s *NotificationService) SetHTTPClient(client *http.Client) {
	if client != nil {
		s.httpClient = client
	}
}

// SetEmailSender overrides SMTP delivery (primarily for testing).
func (s *NotificationService) SetEmailSender(sender EmailSender) {
	s.emailSender = sender
}

// SendAlertNotification delivers outbound notifications for an OPEN alert and broadcasts the updated badge count.
func (s *NotificationService) SendAlertNotification(ctx context.Context, alertID int64) error {
	if alertID <= 0 {
		return fmt.Errorf("invalid alert id %d: %w", alertID, ErrValidation)
	}

	alert, err := s.queries.GetAlertByID(ctx, alertID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			s.logger.Warn("alert not found for notification; skipping", slog.Int64("alert_id", alertID))
			return nil
		}
		return fmt.Errorf("load alert %d: %w", alertID, err)
	}

	if alert.Status != store.AlertsStatusOPEN {
		s.logger.Info("skipping notification for non-open alert",
			slog.Int64("alert_id", alert.ID),
			slog.String("status", string(alert.Status)),
		)
		return nil
	}

	internalLink := buildInternalProductLink(s.cfg.AppBaseURL, alert.ProductSku)
	var deliveryErrs []error
	channelsSent := 0

	if s.emailSender != nil && strings.TrimSpace(s.cfg.EmailFrom) != "" && len(s.cfg.EmailTo) > 0 {
		subject := fmt.Sprintf("[Smart Inventory] %s: %s", alert.AlertType, alert.ProductSku)
		body := buildAlertEmailBody(alert, internalLink)
		if sendErr := s.emailSender.Send(ctx, s.cfg.EmailFrom, s.cfg.EmailTo, subject, body); sendErr != nil {
			deliveryErrs = append(deliveryErrs, fmt.Errorf("send alert email: %w", sendErr))
		} else {
			channelsSent++
		}
	}

	if webhookURL := strings.TrimSpace(s.cfg.WebhookURL); webhookURL != "" {
		payload := AlertWebhookPayload{
			AlertID:      alert.ID,
			AlertType:    string(alert.AlertType),
			SKU:          alert.ProductSku,
			ProductName:  alert.ProductName,
			CurrentQty:   alert.ProductCurrentQty,
			ReorderPoint: alert.ProductReorderPoint,
			Message:      alert.Message,
			Link:         internalLink,
			CreatedAt:    alert.CreatedAt.UTC(),
		}
		if webhookErr := s.sendWebhook(ctx, webhookURL, payload); webhookErr != nil {
			deliveryErrs = append(deliveryErrs, fmt.Errorf("send alert webhook: %w", webhookErr))
		} else {
			channelsSent++
		}
	}

	if channelsSent == 0 && len(deliveryErrs) == 0 {
		s.logger.Info("external alert channels unconfigured; relying on in-app SSE badge",
			slog.Int64("alert_id", alert.ID),
			slog.String("sku", alert.ProductSku),
			slog.String("alert_type", string(alert.AlertType)),
		)
	}

	// Broadcast fresh alert badge count to connected LAN dashboards regardless of external channel errors.
	s.publishAlertBadge(ctx, alert)

	if len(deliveryErrs) > 0 {
		return errors.Join(deliveryErrs...)
	}

	s.logger.Info("alert notification processed",
		slog.Int64("alert_id", alert.ID),
		slog.String("sku", alert.ProductSku),
		slog.String("alert_type", string(alert.AlertType)),
		slog.Int("channels_sent", channelsSent),
	)
	return nil
}

func (s *NotificationService) sendWebhook(ctx context.Context, targetURL string, payload AlertWebhookPayload) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal webhook payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build webhook request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "SmartInventory-Worker/1.0")

	if secret := s.cfg.WebhookSecret; secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		if _, err := mac.Write(body); err != nil {
			return fmt.Errorf("sign webhook payload: %w", err)
		}
		req.Header.Set("X-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}

	resp, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("execute webhook request: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}

func (s *NotificationService) publishAlertBadge(ctx context.Context, alert store.GetAlertByIDRow) {
	if s.publisher == nil {
		return
	}
	openCount, err := s.queries.CountOpenAlerts(ctx)
	if err != nil {
		s.logger.Warn("count open alerts after notification", slog.Any("error", err))
		return
	}
	if err := s.publisher.PublishAlertUpdate(ctx, AlertUpdateEvent{
		OpenCount: openCount,
		ProductID: alert.ProductID,
		SKU:       alert.ProductSku,
		AlertType: string(alert.AlertType),
	}); err != nil {
		s.logger.Warn("publish alert badge after notification", slog.Int64("alert_id", alert.ID), slog.Any("error", err))
	}
}

func buildInternalProductLink(baseURL, sku string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "http://127.0.0.1:8080"
	}
	return fmt.Sprintf("%s/products?search=%s", base, url.QueryEscape(sku))
}

func buildAlertEmailBody(alert store.GetAlertByIDRow, internalLink string) string {
	// Security Plan: keep outbound email alerts minimal (SKU, current count, internal link—no unit costs or financial dumps).
	var b strings.Builder
	b.WriteString("Smart Inventory Alert\n")
	b.WriteString("---------------------\n")
	fmt.Fprintf(&b, "Alert Type:    %s\n", alert.AlertType)
	fmt.Fprintf(&b, "SKU:           %s\n", alert.ProductSku)
	fmt.Fprintf(&b, "Product:       %s\n", alert.ProductName)
	fmt.Fprintf(&b, "Current Qty:   %d\n", alert.ProductCurrentQty)
	fmt.Fprintf(&b, "Reorder Point: %d\n", alert.ProductReorderPoint)
	fmt.Fprintf(&b, "Details:       %s\n", alert.Message)
	fmt.Fprintf(&b, "View Item:     %s\n", internalLink)
	return b.String()
}

type smtpEmailSender struct {
	host     string
	port     int
	username string
	password string
}

func (s *smtpEmailSender) Send(ctx context.Context, from string, to []string, subject, body string) error {
	addr := net.JoinHostPort(s.host, fmt.Sprintf("%d", s.port))
	dialer := &net.Dialer{Timeout: defaultNotificationHTTPTimeout}

	var conn net.Conn
	var err error
	if s.port == 465 {
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config:    &tls.Config{ServerName: s.host, MinVersion: tls.VersionTLS12},
		}
		conn, err = tlsDialer.DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("dial smtp %s: %w", addr, err)
	}

	client, err := smtp.NewClient(conn, s.host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("create smtp client: %w", err)
	}
	defer func() {
		_ = client.Close()
	}()

	if s.port != 465 {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if tlsErr := client.StartTLS(&tls.Config{ServerName: s.host, MinVersion: tls.VersionTLS12}); tlsErr != nil {
				return fmt.Errorf("smtp starttls: %w", tlsErr)
			}
		}
	}

	if s.username != "" {
		auth := smtp.PlainAuth("", s.username, s.password, s.host)
		if authErr := client.Auth(auth); authErr != nil {
			return fmt.Errorf("smtp auth: %w", authErr)
		}
	}

	cleanFrom := sanitizeHeaderValue(from)
	cleanTo := make([]string, 0, len(to))
	for _, recipient := range to {
		clean := sanitizeHeaderValue(recipient)
		if clean != "" {
			cleanTo = append(cleanTo, clean)
		}
	}
	if len(cleanTo) == 0 {
		return fmt.Errorf("no valid email recipients configured")
	}

	if err := client.Mail(cleanFrom); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	for _, rcpt := range cleanTo {
		if err := client.Rcpt(rcpt); err != nil {
			return fmt.Errorf("smtp RCPT TO %s: %w", rcpt, err)
		}
	}

	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}

	msg := fmt.Sprintf(
		"From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s",
		cleanFrom,
		strings.Join(cleanTo, ", "),
		sanitizeHeaderValue(subject),
		strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n"),
	)
	if _, err := io.WriteString(writer, msg); err != nil {
		_ = writer.Close()
		return fmt.Errorf("write smtp message: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("finalize smtp message: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("smtp QUIT: %w", err)
	}
	return nil
}

func sanitizeHeaderValue(v string) string {
	cleaned := strings.ReplaceAll(v, "\r", "")
	cleaned = strings.ReplaceAll(cleaned, "\n", "")
	return strings.TrimSpace(cleaned)
}
