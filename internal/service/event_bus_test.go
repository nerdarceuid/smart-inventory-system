package service

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/go-playground/validator/v10"

	"github.com/nerdarceuid/smart-inventory-system/internal/store"
)

func TestValkeyEventBus_FanOutSlowClientAndClose_Race(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	bus := NewValkeyEventBus(nil, logger)

	_, fastCh, cancelFast := bus.Subscribe()
	defer cancelFast()
	_, slowCh, cancelSlow := bus.Subscribe()
	defer cancelSlow()

	if bus.SubscriberCount() != 2 {
		t.Fatalf("expected 2 subscribers, got %d", bus.SubscriberCount())
	}

	// Publish more events than subscriberBufferSize without reading slowCh to ensure Broadcast never blocks.
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := range subscriberBufferSize + 10 {
			_ = bus.PublishInventoryUpdate(context.Background(), InventoryUpdateEvent{
				Kind:      InventoryEventStockAdjusted,
				ProductID: int64(i + 1),
				SKU:       "SKU-RACE",
			})
		}
	}()

	received := 0
	timeout := time.After(2 * time.Second)
	for received < subscriberBufferSize+10 {
		select {
		case _, ok := <-fastCh:
			if !ok {
				t.Fatalf("fastCh closed early after %d events", received)
			}
			received++
		case <-timeout:
			t.Fatalf("timed out waiting for fastCh; received %d", received)
		}
	}
	wg.Wait()

	// Drain one item from slowCh to verify it received events without blocking publisher
	select {
	case evt := <-slowCh:
		if evt.Inventory == nil || evt.Inventory.SKU != "SKU-RACE" {
			t.Fatalf("unexpected event on slowCh: %+v", evt)
		}
	default:
		t.Fatalf("expected buffered events on slowCh")
	}

	// Idempotent cancel + Close must never panic under -race
	cancelFast()
	cancelFast()
	bus.Close()
	bus.Close()

	if bus.SubscriberCount() != 0 {
		t.Fatalf("expected 0 subscribers after Close, got %d", bus.SubscriberCount())
	}

	// Subscribing after Close returns an already-closed channel
	_, afterCloseCh, cancelAfter := bus.Subscribe()
	defer cancelAfter()
	if _, ok := <-afterCloseCh; ok {
		t.Fatalf("expected closed channel when subscribing after Close")
	}
}

func TestStockService_PublishesRealtimeEvents(t *testing.T) {
	st := newLockingStockStore()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	bus := NewValkeyEventBus(nil, logger)
	defer bus.Close()

	svc := NewStockService(st, st, validator.New(), logger)
	svc.SetEventPublisher(bus)

	_, ch, cancel := bus.Subscribe()
	defer cancel()

	admin := Actor{UserID: 1, Email: "admin@warehouse.local", Role: store.UsersRoleADMIN}
	ctx := context.Background()

	inRow, err := svc.AdjustStock(ctx, admin, AdjustStockInput{
		ProductID:     1,
		MovementType:  store.StockMovementsMovementTypeIN,
		QuantityDelta: 12,
		Reason:        "SSE test receipt",
	})
	if err != nil {
		t.Fatalf("AdjustStock failed: %v", err)
	}

	select {
	case evt := <-ch:
		if evt.Channel != ChannelInventoryUpdates || evt.Inventory == nil {
			t.Fatalf("expected inventory update event, got %+v", evt)
		}
		if evt.Inventory.Kind != InventoryEventStockAdjusted || evt.Inventory.CurrentQty != 12 || evt.Inventory.MovementID != inRow.ID {
			t.Fatalf("unexpected stock adjusted event: %+v", evt.Inventory)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for stock adjusted event")
	}

	voidRow, err := svc.VoidMovement(ctx, admin, VoidMovementInput{
		MovementID: inRow.ID,
		Reason:     "SSE test void",
	})
	if err != nil {
		t.Fatalf("VoidMovement failed: %v", err)
	}

	select {
	case evt := <-ch:
		if evt.Inventory == nil || evt.Inventory.Kind != InventoryEventMovementVoided || evt.Inventory.CurrentQty != 0 || evt.Inventory.MovementID != voidRow.ID {
			t.Fatalf("unexpected void event: %+v", evt.Inventory)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for movement voided event")
	}
}
