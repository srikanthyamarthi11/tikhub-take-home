package store

import (
	"context"
	"testing"
	"time"
)

// TestBadEventDoesNotStallTheQueue: one permanently-invalid callback must not
// stop every later callback from being applied.
func TestBadEventDoesNotStallTheQueue(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	_, buyerID, productID := seedProduct(t, db, 2, 10000)

	bad, err := db.PlaceOrder(ctx, buyerID, productID, 1, time.Minute)
	if err != nil {
		t.Fatalf("PlaceOrder(bad): %v", err)
	}
	good, err := db.PlaceOrder(ctx, buyerID, productID, 1, time.Minute)
	if err != nil {
		t.Fatalf("PlaceOrder(good): %v", err)
	}

	// A callback whose amount does not match the order. It can never succeed.
	if _, err := db.IngestPaymentEvent(ctx, PaymentEvent{
		EventID: "poison", OrderID: bad.ID, Kind: "payment_succeeded",
		AmountCents: bad.AmountCents + 1, ProviderSeq: 1, OccurredAt: time.Now(),
	}); err != nil {
		t.Fatalf("ingest poison: %v", err)
	}
	// A perfectly good callback queued behind it.
	if _, err := db.IngestPaymentEvent(ctx, payEvent("good-after-poison", good, 2)); err != nil {
		t.Fatalf("ingest good: %v", err)
	}

	// Drive the worker as the API does: repeatedly, tolerating errors.
	for range 20 {
		_, _ = db.ProcessPendingEvents(ctx, settleFast, 50)
	}

	got, err := db.GetOrder(ctx, good.ID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if got.State != "delivered" {
		t.Errorf("good order stuck in %q: one bad event blocked the whole queue", got.State)
	}
}
