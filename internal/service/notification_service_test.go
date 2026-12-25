package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

type fakeNotificationQuerier struct {
	store.Querier
	alerts map[int64]store.GetAlertByIDRow
}

func (f *fakeNotificationQuerier) GetAlertByID(_ context.Context, id int64) (store.GetAlertByIDRow, error) {
	row, ok := f.alerts[id]
	if !ok {
		return store.GetAlertByIDRow{}, sql.ErrNoRows
	}
	return row, nil
}

func (f *fakeNotificationQuerier) CountOpenAlerts(_ context.Context) (int64, error) {
	var count int64
	for _, row := range f.alerts {
		if row.Status == store.AlertsStatusOPEN {
			count++
		}
	}
	return count, nil
}

type mockEmailSender struct {
	calls int
	from  string
	to    []string
	subj  string
	body  string
	err   error
}

func (m *mockEmailSender) Send(_ context.Context, from string, to []string, subject, body string) error {
	m.calls++
	m.from = from
	m.to = to
	m.subj = subject
	m.body = body
	return m.err
}

func TestNotificationServiceWebhookAndEmailMinimization(t *testing.T) {
	var receivedBody []byte
	var receivedSig string
	secret := "webhook-signing-secret"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var err error
		receivedBody, err = io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read webhook body: %v", err)
		}
		receivedSig = r.Header.Get("X-Signature-256")
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	q := &fakeNotificationQuerier{
		alerts: map[int64]store.GetAlertByIDRow{
			10: {
				ID:                  10,
				ProductID:           42,
				ProductSku:          "SKU-42",
				ProductName:         "Industrial Bearing",
				ProductCurrentQty:   3,
				ProductReorderPoint: 10,
				AlertType:           store.AlertsAlertTypeLOWSTOCK,
				Status:              store.AlertsStatusOPEN,
				Message:             "SKU SKU-42 is at or below reorder point (3 left, reorder point 10).",
				CreatedAt:           time.Date(2026, 12, 25, 2, 0, 0, 0, time.UTC),
			},
		},
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := NewNotificationService(q, NotificationConfig{
		AppBaseURL:    "https://inventory.local",
		EmailFrom:     "alerts@inventory.local",
		EmailTo:       []string{"ops@inventory.local"},
		WebhookURL:    srv.URL,
		WebhookSecret: secret,
	}, logger)
	emailMock := &mockEmailSender{}
	svc.SetEmailSender(emailMock)

	if err := svc.SendAlertNotification(context.Background(), 10); err != nil {
		t.Fatalf("SendAlertNotification failed: %v", err)
	}

	if emailMock.calls != 1 {
		t.Fatalf("expected 1 email send, got %d", emailMock.calls)
	}
	if !strings.Contains(emailMock.body, "SKU-42") || !strings.Contains(emailMock.body, "https://inventory.local/products?search=SKU-42") {
		t.Fatalf("email body missing SKU or internal link: %q", emailMock.body)
	}
	// Security plan: no unit costs or financial dumps in outbound alerts.
	if strings.Contains(strings.ToLower(emailMock.body), "unit_cost") || strings.Contains(strings.ToLower(emailMock.body), "selling_price") {
		t.Fatalf("email body must not leak pricing fields: %q", emailMock.body)
	}

	// Verify HMAC-SHA256 webhook signature.
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(receivedBody)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if receivedSig != wantSig {
		t.Fatalf("expected webhook signature %q, got %q", wantSig, receivedSig)
	}

	var rawMap map[string]any
	if err := json.Unmarshal(receivedBody, &rawMap); err != nil {
		t.Fatalf("unmarshal webhook JSON: %v", err)
	}
	if rawMap["sku"] != "SKU-42" || rawMap["link"] != "https://inventory.local/products?search=SKU-42" {
		t.Fatalf("unexpected webhook payload: %+v", rawMap)
	}
	if _, leakedCost := rawMap["unit_cost"]; leakedCost {
		t.Fatal("webhook payload must not contain unit_cost")
	}
	if _, leakedPrice := rawMap["selling_price"]; leakedPrice {
		t.Fatal("webhook payload must not contain selling_price")
	}
}

func TestNotificationServiceSkipsNonOpenAndRetriesOnTransientError(t *testing.T) {
	q := &fakeNotificationQuerier{
		alerts: map[int64]store.GetAlertByIDRow{
			11: {
				ID:         11,
				ProductID:  1,
				ProductSku: "SKU-ACK",
				Status:     store.AlertsStatusACKNOWLEDGED,
			},
			12: {
				ID:         12,
				ProductID:  2,
				ProductSku: "SKU-FAIL",
				Status:     store.AlertsStatusOPEN,
				AlertType:  store.AlertsAlertTypeLOWSTOCK,
			},
		},
	}

	failingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failingSrv.Close()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := NewNotificationService(q, NotificationConfig{
		AppBaseURL: "https://inventory.local",
		WebhookURL: failingSrv.URL,
	}, logger)

	// Non-OPEN alert should skip cleanly without hitting the failing webhook.
	if err := svc.SendAlertNotification(context.Background(), 11); err != nil {
		t.Fatalf("expected non-open alert to be skipped cleanly, got: %v", err)
	}

	// OPEN alert hitting 503 should return an error so Asynq retries with backoff.
	if err := svc.SendAlertNotification(context.Background(), 12); err == nil {
		t.Fatal("expected error on webhook HTTP 503")
	}

	// Unconfigured channels (LAN-only mode) succeed cleanly.
	lanSvc := NewNotificationService(q, NotificationConfig{AppBaseURL: "http://127.0.0.1:8080"}, logger)
	if err := lanSvc.SendAlertNotification(context.Background(), 12); err != nil {
		t.Fatalf("expected LAN-only no-op notification to succeed, got: %v", err)
	}
}
