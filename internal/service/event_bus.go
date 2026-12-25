package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// ChannelInventoryUpdates carries real-time SKU metadata and stock level updates over Valkey Pub/Sub.
	ChannelInventoryUpdates = "inventory:updates"
	// ChannelInventoryAlerts carries real-time alert badge and stock alert notifications over Valkey Pub/Sub.
	ChannelInventoryAlerts = "inventory:alerts"

	subscriberBufferSize = 32
)

// InventoryEventKind classifies mutations published on inventory:updates.
type InventoryEventKind string

const (
	InventoryEventProductCreated InventoryEventKind = "product_created"
	InventoryEventProductUpdated InventoryEventKind = "product_updated"
	InventoryEventStockAdjusted  InventoryEventKind = "stock_adjusted"
	InventoryEventMovementVoided InventoryEventKind = "movement_voided"
)

// InventoryUpdateEvent is the JSON payload published on inventory:updates.
type InventoryUpdateEvent struct {
	Kind         InventoryEventKind `json:"kind"`
	ProductID    int64              `json:"product_id"`
	SKU          string             `json:"sku"`
	CurrentQty   int32              `json:"current_qty"`
	ReorderPoint int32              `json:"reorder_point"`
	MovementID   int64              `json:"movement_id,omitempty"`
	OccurredAt   time.Time          `json:"occurred_at"`
}

// AlertUpdateEvent is the JSON payload published on inventory:alerts.
type AlertUpdateEvent struct {
	OpenCount  int64     `json:"open_count"`
	ProductID  int64     `json:"product_id,omitempty"`
	SKU        string    `json:"sku,omitempty"`
	AlertType  string    `json:"alert_type,omitempty"`
	OccurredAt time.Time `json:"occurred_at"`
}

// RealtimeEvent wraps a decoded Pub/Sub message dispatched to SSE subscribers.
type RealtimeEvent struct {
	Channel   string
	Inventory *InventoryUpdateEvent
	Alert     *AlertUpdateEvent
}

// EventPublisher emits post-commit domain events to Valkey Pub/Sub.
type EventPublisher interface {
	PublishInventoryUpdate(ctx context.Context, evt InventoryUpdateEvent) error
	PublishAlertUpdate(ctx context.Context, evt AlertUpdateEvent) error
}

// EventBroker fans out Pub/Sub events to connected SSE clients.
type EventBroker interface {
	Subscribe() (uint64, <-chan RealtimeEvent, func())
}

// ValkeyEventBus bridges Valkey Pub/Sub channels to in-process SSE subscribers.
type ValkeyEventBus struct {
	client *redis.Client
	logger *slog.Logger

	mu          sync.RWMutex
	nextID      uint64
	subscribers map[uint64]chan RealtimeEvent
	closed      bool
}

// NewValkeyEventBus constructs a ValkeyEventBus backed by client (client may be nil in isolated unit tests).
func NewValkeyEventBus(client *redis.Client, logger *slog.Logger) *ValkeyEventBus {
	return &ValkeyEventBus{
		client:      client,
		logger:      logger,
		subscribers: make(map[uint64]chan RealtimeEvent),
	}
}

// PublishInventoryUpdate publishes evt on ChannelInventoryUpdates.
func (b *ValkeyEventBus) PublishInventoryUpdate(ctx context.Context, evt InventoryUpdateEvent) error {
	if evt.OccurredAt.IsZero() {
		evt.OccurredAt = time.Now().UTC()
	}
	payload, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("marshal inventory update event: %w", err)
	}
	if b.client == nil {
		b.Broadcast(RealtimeEvent{Channel: ChannelInventoryUpdates, Inventory: &evt})
		return nil
	}
	if err := b.client.Publish(ctx, ChannelInventoryUpdates, payload).Err(); err != nil {
		return fmt.Errorf("publish inventory update: %w", err)
	}
	return nil
}

// PublishAlertUpdate publishes evt on ChannelInventoryAlerts.
func (b *ValkeyEventBus) PublishAlertUpdate(ctx context.Context, evt AlertUpdateEvent) error {
	if evt.OccurredAt.IsZero() {
		evt.OccurredAt = time.Now().UTC()
	}
	payload, err := json.Marshal(evt)
	if err != nil {
		return fmt.Errorf("marshal alert update event: %w", err)
	}
	if b.client == nil {
		b.Broadcast(RealtimeEvent{Channel: ChannelInventoryAlerts, Alert: &evt})
		return nil
	}
	if err := b.client.Publish(ctx, ChannelInventoryAlerts, payload).Err(); err != nil {
		return fmt.Errorf("publish alert update: %w", err)
	}
	return nil
}

// Subscribe registers a new SSE client channel and returns its ID, read-only channel, and cleanup callback.
func (b *ValkeyEventBus) Subscribe() (uint64, <-chan RealtimeEvent, func()) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		closedCh := make(chan RealtimeEvent)
		close(closedCh)
		return 0, closedCh, func() {}
	}

	b.nextID++
	id := b.nextID
	ch := make(chan RealtimeEvent, subscriberBufferSize)
	b.subscribers[id] = ch

	cancel := func() {
		b.mu.Lock()
		if existing, ok := b.subscribers[id]; ok {
			delete(b.subscribers, id)
			close(existing)
		}
		b.mu.Unlock()
	}
	return id, ch, cancel
}

// Broadcast delivers evt to all active subscribers without blocking on slow clients.
func (b *ValkeyEventBus) Broadcast(evt RealtimeEvent) {
	b.mu.RLock()
	defer b.mu.RUnlock()

	for _, ch := range b.subscribers {
		select {
		case ch <- evt:
		default:
			// Drop for slow/stalled client so one disconnected tab cannot stall the broker.
		}
	}
}

// Close shuts down the broker and closes all active client channels.
func (b *ValkeyEventBus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return
	}
	b.closed = true
	for id, ch := range b.subscribers {
		delete(b.subscribers, id)
		close(ch)
	}
}

// SubscriberCount reports the current number of connected SSE subscribers.
func (b *ValkeyEventBus) SubscriberCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subscribers)
}

// Run subscribes to Valkey Pub/Sub channels and fans out decoded messages until ctx is canceled.
func (b *ValkeyEventBus) Run(ctx context.Context) {
	defer b.Close()
	if b.client == nil {
		<-ctx.Done()
		return
	}

	for {
		if ctx.Err() != nil {
			return
		}
		b.consumeLoop(ctx)
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (b *ValkeyEventBus) consumeLoop(ctx context.Context) {
	pubsub := b.client.Subscribe(ctx, ChannelInventoryUpdates, ChannelInventoryAlerts)
	defer func() {
		if err := pubsub.Close(); err != nil && ctx.Err() == nil {
			b.logger.Warn("close valkey pubsub", slog.Any("error", err))
		}
	}()

	if _, err := pubsub.Receive(ctx); err != nil {
		if ctx.Err() == nil {
			b.logger.Warn("valkey pubsub subscribe failed; retrying", slog.Any("error", err))
		}
		return
	}
	b.logger.Info("valkey pubsub subscribed",
		slog.String("updates_channel", ChannelInventoryUpdates),
		slog.String("alerts_channel", ChannelInventoryAlerts),
	)

	msgCh := pubsub.Channel()
	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-msgCh:
			if !ok {
				if ctx.Err() == nil {
					b.logger.Warn("valkey pubsub channel closed; reconnecting")
				}
				return
			}
			b.handleMessage(msg.Channel, msg.Payload)
		}
	}
}

func (b *ValkeyEventBus) handleMessage(channel, payload string) {
	switch channel {
	case ChannelInventoryUpdates:
		var evt InventoryUpdateEvent
		if err := json.Unmarshal([]byte(payload), &evt); err != nil {
			b.logger.Warn("decode inventory update pubsub payload", slog.Any("error", err))
			return
		}
		b.Broadcast(RealtimeEvent{
			Channel:   ChannelInventoryUpdates,
			Inventory: &evt,
		})
	case ChannelInventoryAlerts:
		var evt AlertUpdateEvent
		if err := json.Unmarshal([]byte(payload), &evt); err != nil {
			b.logger.Warn("decode alert update pubsub payload", slog.Any("error", err))
			return
		}
		b.Broadcast(RealtimeEvent{
			Channel: ChannelInventoryAlerts,
			Alert:   &evt,
		})
	}
}
