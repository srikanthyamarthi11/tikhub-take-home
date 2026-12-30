package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// TestPlatformAccountIsSingleton: platform accounts have a NULL owner_id, and
// Postgres treats NULLs as distinct in a UNIQUE constraint. Without NULLS NOT
// DISTINCT the upsert in EnsureAccount never conflicts and inserts a new row on
// every posting.
func TestPlatformAccountIsSingleton(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	for range 5 {
		err := db.InTx(ctx, pgx.ReadCommitted, func(tx pgx.Tx) error {
			_, err := EnsureAccount(ctx, tx, nil, AcctPlatformRevenue)
			return err
		})
		if err != nil {
			t.Fatalf("EnsureAccount: %v", err)
		}
	}

	var rows int
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM accounts WHERE owner_id IS NULL AND purpose = $1`,
		AcctPlatformRevenue).Scan(&rows); err != nil {
		t.Fatalf("count accounts: %v", err)
	}
	if rows != 1 {
		t.Errorf("platform account rows after 5 ensures = %d, want 1", rows)
	}
}

// TestRefundTakesFromTheOrdersOwnBucket: a refund must come out of the account
// where THAT order's money sits. A seller with other unmatured sales must not
// have the refund silently taken from those, leaving this order's matured money
// still withdrawable.
func TestRefundTakesFromTheOrdersOwnBucket(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	sellerID, buyerID, productID := seedProduct(t, db, 2, 10000)

	// Order A: paid and matured, so its money is withdrawable.
	a, err := db.PlaceOrder(ctx, buyerID, productID, 1, time.Minute)
	if err != nil {
		t.Fatalf("PlaceOrder(a): %v", err)
	}
	if _, err := db.IngestPaymentEvent(ctx, payEvent("bucket-a", a, 1)); err != nil {
		t.Fatalf("ingest a: %v", err)
	}
	if _, err := db.ProcessPendingEvents(ctx, settleFast, 10); err != nil {
		t.Fatalf("process a: %v", err)
	}
	time.Sleep(2 * settleFast)
	if _, err := db.MatureSettlements(ctx, 10); err != nil {
		t.Fatalf("mature: %v", err)
	}

	// Order B: paid but NOT matured, so it is sitting in pending.
	b, err := db.PlaceOrder(ctx, buyerID, productID, 1, time.Minute)
	if err != nil {
		t.Fatalf("PlaceOrder(b): %v", err)
	}
	if _, err := db.IngestPaymentEvent(ctx, payEvent("bucket-b", b, 2)); err != nil {
		t.Fatalf("ingest b: %v", err)
	}
	if _, err := db.ProcessPendingEvents(ctx, 24*time.Hour, 10); err != nil {
		t.Fatalf("process b: %v", err)
	}

	pendingBefore, _ := db.BalanceFor(ctx, &sellerID, AcctSellerPending)
	if pendingBefore != 8000 {
		t.Fatalf("pending before refund = %d, want 8000 (order B only)", pendingBefore)
	}

	// Refund order A, which has already matured.
	if _, err := db.IngestPaymentEvent(ctx, PaymentEvent{
		EventID: "bucket-a-refund", OrderID: a.ID, Kind: "refunded",
		AmountCents: a.AmountCents, ProviderSeq: 3, OccurredAt: time.Now(),
	}); err != nil {
		t.Fatalf("ingest refund: %v", err)
	}
	if _, err := db.ProcessPendingEvents(ctx, settleFast, 10); err != nil {
		t.Fatalf("process refund: %v", err)
	}

	pendingAfter, _ := db.BalanceFor(ctx, &sellerID, AcctSellerPending)
	withdrawableAfter, _ := db.BalanceFor(ctx, &sellerID, AcctSellerWithdrawable)

	// Order B's pending money is untouched; order A's withdrawable is reversed.
	if pendingAfter != 8000 {
		t.Errorf("pending after refunding a matured order = %d, want 8000 (order B was raided)", pendingAfter)
	}
	if withdrawableAfter != 0 {
		t.Errorf("withdrawable after refund = %d, want 0", withdrawableAfter)
	}
	assertLedgerBalances(t, db)
}

// TestPoisonEventIsParked: a callback that can never succeed must stop being
// retried, and must be visible to an operator rather than silently dropped.
func TestPoisonEventIsParked(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	_, buyerID, productID := seedProduct(t, db, 1, 10000)
	o, err := db.PlaceOrder(ctx, buyerID, productID, 1, time.Minute)
	if err != nil {
		t.Fatalf("PlaceOrder: %v", err)
	}

	if _, err := db.IngestPaymentEvent(ctx, PaymentEvent{
		EventID: "park-me", OrderID: o.ID, Kind: "payment_succeeded",
		AmountCents: o.AmountCents + 50, ProviderSeq: 1, OccurredAt: time.Now(),
	}); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	for range maxEventAttempts + 3 {
		_, _ = db.ProcessPendingEvents(ctx, settleFast, 10)
	}

	failed, err := db.FailedEvents(ctx, 10)
	if err != nil {
		t.Fatalf("FailedEvents: %v", err)
	}
	if len(failed) != 1 {
		t.Fatalf("parked events = %d, want 1", len(failed))
	}
	if failed[0].EventID != "park-me" {
		t.Errorf("parked event = %q, want %q", failed[0].EventID, "park-me")
	}
	if failed[0].LastError == "" {
		t.Error("parked event has no recorded error; an operator cannot act on it")
	}
	if failed[0].Attempts < maxEventAttempts {
		t.Errorf("attempts = %d, want at least %d", failed[0].Attempts, maxEventAttempts)
	}
}

// An admin must not be able to reverse a decision that was already recorded.
// Reversing a payout is a refund, not a second decision -- and the caller must
// be told, rather than being handed a success for something that did not happen.
func TestDecisionCannotBeContradicted(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	sellerID, buyerID, productID := seedProduct(t, db, 1, 10000)

	adminID := int64(0)
	if err := db.Pool.QueryRow(ctx,
		`INSERT INTO users (email, role) VALUES ('contradict-admin@test','admin') RETURNING id`,
	).Scan(&adminID); err != nil {
		t.Fatalf("seed admin: %v", err)
	}

	o, err := db.PlaceOrder(ctx, buyerID, productID, 1, time.Minute)
	if err != nil {
		t.Fatalf("PlaceOrder: %v", err)
	}
	if _, err := db.IngestPaymentEvent(ctx, payEvent("contradict-pay", o, 1)); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if _, err := db.ProcessPendingEvents(ctx, settleFast, 10); err != nil {
		t.Fatalf("process: %v", err)
	}
	time.Sleep(2 * settleFast)
	if _, err := db.MatureSettlements(ctx, 10); err != nil {
		t.Fatalf("mature: %v", err)
	}

	bal, err := db.BalanceFor(ctx, &sellerID, AcctSellerWithdrawable)
	if err != nil {
		t.Fatalf("balance: %v", err)
	}
	if bal <= 0 {
		t.Fatalf("seller should have matured money, got %d", bal)
	}

	w, err := db.RequestWithdrawal(ctx, sellerID, bal, "contradict-1")
	if err != nil {
		t.Fatalf("RequestWithdrawal: %v", err)
	}
	if err := db.DecideWithdrawal(ctx, w.ID, adminID, true); err != nil {
		t.Fatalf("approve: %v", err)
	}

	// Approving again is the same decision: idempotent, and no second payout.
	if err := db.DecideWithdrawal(ctx, w.ID, adminID, true); err != nil {
		t.Fatalf("re-approving the same decision should be a no-op, got %v", err)
	}

	// Rejecting an already-paid withdrawal contradicts it, and must be refused
	// rather than quietly reported as done.
	err = db.DecideWithdrawal(ctx, w.ID, adminID, false)
	if !errors.Is(err, ErrBadTransition) {
		t.Fatalf("rejecting a paid withdrawal: got %v, want ErrBadTransition", err)
	}

	after, err := db.BalanceFor(ctx, &sellerID, AcctSellerWithdrawable)
	if err != nil {
		t.Fatalf("balance after: %v", err)
	}
	if after != 0 {
		t.Fatalf("withdrawable after one payout = %d, want 0", after)
	}
	assertLedgerBalances(t, db)
}
