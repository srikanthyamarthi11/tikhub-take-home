package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

const settleFast = 50 * time.Millisecond

// payEvent builds a successful payment callback for an order.
func payEvent(eventID string, o Order, seq int64) PaymentEvent {
	return PaymentEvent{
		EventID:     eventID,
		OrderID:     o.ID,
		Kind:        "payment_succeeded",
		AmountCents: o.AmountCents,
		ProviderSeq: seq,
		OccurredAt:  time.Now(),
	}
}

// TestDuplicateCallbacksChargeOnce covers "payment and refund callbacks may be
// duplicated ... and order and money outcomes are still correct".
func TestDuplicateCallbacksChargeOnce(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	sellerID, buyerID, productID := seedProduct(t, db, 5, 10000)
	o, err := db.PlaceOrder(ctx, buyerID, productID, 1, time.Minute)
	if err != nil {
		t.Fatalf("PlaceOrder: %v", err)
	}

	// The provider sends the same event ten times.
	ev := payEvent("evt-dup-1", o, 1)
	newCount := 0
	for range 10 {
		isNew, err := db.IngestPaymentEvent(ctx, ev)
		if err != nil {
			t.Fatalf("IngestPaymentEvent: %v", err)
		}
		if isNew {
			newCount++
		}
	}
	if newCount != 1 {
		t.Errorf("accepted %d copies of the same event as new, want 1", newCount)
	}

	if _, err := db.ProcessPendingEvents(ctx, settleFast, 100); err != nil {
		t.Fatalf("ProcessPendingEvents: %v", err)
	}

	// Exactly one order_paid posting.
	var paidTxns int
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM ledger_txns WHERE kind = 'order_paid' AND order_id = $1`,
		o.ID).Scan(&paidTxns); err != nil {
		t.Fatalf("count paid txns: %v", err)
	}
	if paidTxns != 1 {
		t.Errorf("order_paid ledger transactions = %d, want 1", paidTxns)
	}

	// Seller credited once, not ten times. 20% platform share of 10000 = 2000.
	sellerBal, err := db.BalanceFor(ctx, &sellerID, AcctSellerPending)
	if err != nil {
		t.Fatalf("BalanceFor: %v", err)
	}
	if sellerBal != 8000 {
		t.Errorf("seller pending = %d, want 8000", sellerBal)
	}
	assertLedgerBalances(t, db)
}

// TestSplitAddsUpExactly covers "after each order is settled to the cent, the
// parties' amounts add up exactly to what the buyer paid".
func TestSplitAddsUpExactly(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	// A price that does not divide cleanly by the percentages.
	const price = 1999
	sellerID, buyerID, productID := seedProduct(t, db, 1, price)

	o, err := db.PlaceOrder(ctx, buyerID, productID, 1, time.Minute)
	if err != nil {
		t.Fatalf("PlaceOrder: %v", err)
	}
	if _, err := db.IngestPaymentEvent(ctx, payEvent("evt-split", o, 1)); err != nil {
		t.Fatalf("IngestPaymentEvent: %v", err)
	}
	if _, err := db.ProcessPendingEvents(ctx, settleFast, 10); err != nil {
		t.Fatalf("ProcessPendingEvents: %v", err)
	}

	seller, err := db.BalanceFor(ctx, &sellerID, AcctSellerPending)
	if err != nil {
		t.Fatalf("seller balance: %v", err)
	}
	platform, err := db.BalanceFor(ctx, nil, AcctPlatformRevenue)
	if err != nil {
		t.Fatalf("platform balance: %v", err)
	}

	if got := seller + platform; got != price {
		t.Errorf("seller(%d) + platform(%d) = %d, want exactly %d",
			seller, platform, got, price)
	}
	// 20% of 1999 floors to 399; seller keeps the rounding cent.
	if platform != 399 {
		t.Errorf("platform share = %d, want 399", platform)
	}
	if seller != 1600 {
		t.Errorf("seller share = %d, want 1600", seller)
	}
	assertLedgerBalances(t, db)
}

// TestExpiredHoldReleasesStock covers "inventory is released automatically if it
// is not paid within 15 minutes".
func TestExpiredHoldReleasesStock(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	_, buyerID, productID := seedProduct(t, db, 3, 500)

	// A hold that has already lapsed.
	o, err := db.PlaceOrder(ctx, buyerID, productID, 2, -time.Second)
	if err != nil {
		t.Fatalf("PlaceOrder: %v", err)
	}

	avail, err := db.AvailableStock(ctx, productID)
	if err != nil {
		t.Fatalf("AvailableStock: %v", err)
	}
	if avail != 1 {
		t.Fatalf("available while reserved = %d, want 1", avail)
	}

	n, err := db.ExpireStaleOrders(ctx, 10)
	if err != nil {
		t.Fatalf("ExpireStaleOrders: %v", err)
	}
	if n != 1 {
		t.Errorf("expired orders = %d, want 1", n)
	}

	avail, err = db.AvailableStock(ctx, productID)
	if err != nil {
		t.Fatalf("AvailableStock: %v", err)
	}
	if avail != 3 {
		t.Errorf("available after expiry = %d, want 3 (stock not released)", avail)
	}

	got, err := db.GetOrder(ctx, o.ID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if got.State != "expired" {
		t.Errorf("order state = %q, want %q", got.State, "expired")
	}
}

// TestLateSuccessAfterExpiryRefundsWhenStockGone covers the brief's question:
// the order expired, its stock was released, and only then does a payment
// success arrive.
func TestLateSuccessAfterExpiryRefundsWhenStockGone(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	_, buyerID, productID := seedProduct(t, db, 1, 2500)

	// Buyer A reserves the only unit with a hold that has already lapsed.
	late, err := db.PlaceOrder(ctx, buyerID, productID, 1, -time.Second)
	if err != nil {
		t.Fatalf("PlaceOrder(late): %v", err)
	}
	if _, err := db.ExpireStaleOrders(ctx, 10); err != nil {
		t.Fatalf("ExpireStaleOrders: %v", err)
	}

	// Buyer B takes the freed unit and pays.
	winner, err := db.PlaceOrder(ctx, buyerID, productID, 1, time.Minute)
	if err != nil {
		t.Fatalf("PlaceOrder(winner): %v", err)
	}
	if _, err := db.IngestPaymentEvent(ctx, payEvent("evt-winner", winner, 1)); err != nil {
		t.Fatalf("ingest winner: %v", err)
	}
	if _, err := db.ProcessPendingEvents(ctx, settleFast, 10); err != nil {
		t.Fatalf("process winner: %v", err)
	}

	// Now A's payment finally lands. Stock is gone.
	if _, err := db.IngestPaymentEvent(ctx, payEvent("evt-late", late, 2)); err != nil {
		t.Fatalf("ingest late: %v", err)
	}
	if _, err := db.ProcessPendingEvents(ctx, settleFast, 10); err != nil {
		t.Fatalf("process late: %v", err)
	}

	got, err := db.GetOrder(ctx, late.ID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if got.State != "unfulfillable" {
		t.Errorf("late order state = %q, want %q", got.State, "unfulfillable")
	}

	// The buyer must be square: payment in and refund out, both recorded.
	var in, out int
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE kind = 'payment_unfulfillable'),
		        count(*) FILTER (WHERE kind = 'auto_refund')
		   FROM ledger_txns WHERE order_id = $1`, late.ID).Scan(&in, &out); err != nil {
		t.Fatalf("count unfulfillable txns: %v", err)
	}
	if in != 1 || out != 1 {
		t.Errorf("unfulfillable postings: payment=%d refund=%d, want 1 and 1", in, out)
	}
	assertLedgerBalances(t, db)
}

// TestWithdrawalCannotBeTakenTwice covers "the same balance can never be
// withdrawn twice".
func TestWithdrawalCannotBeTakenTwice(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	sellerID, buyerID, productID := seedProduct(t, db, 1, 10000)
	o, err := db.PlaceOrder(ctx, buyerID, productID, 1, time.Minute)
	if err != nil {
		t.Fatalf("PlaceOrder: %v", err)
	}
	if _, err := db.IngestPaymentEvent(ctx, payEvent("evt-wd", o, 1)); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if _, err := db.ProcessPendingEvents(ctx, settleFast, 10); err != nil {
		t.Fatalf("process: %v", err)
	}

	// Wait out the (shortened) settlement period and mature the funds.
	time.Sleep(2 * settleFast)
	if _, err := db.MatureSettlements(ctx, 10); err != nil {
		t.Fatalf("MatureSettlements: %v", err)
	}

	bal, err := db.BalanceFor(ctx, &sellerID, AcctSellerWithdrawable)
	if err != nil {
		t.Fatalf("BalanceFor: %v", err)
	}
	if bal != 8000 {
		t.Fatalf("withdrawable after maturity = %d, want 8000", bal)
	}

	// Same idempotency key twice -> one withdrawal.
	w1, err := db.RequestWithdrawal(ctx, sellerID, 8000, "idem-A")
	if err != nil {
		t.Fatalf("RequestWithdrawal #1: %v", err)
	}
	w2, err := db.RequestWithdrawal(ctx, sellerID, 8000, "idem-A")
	if err != nil {
		t.Fatalf("RequestWithdrawal replay: %v", err)
	}
	if w1.ID != w2.ID {
		t.Errorf("replayed request created a second withdrawal (%d vs %d)", w1.ID, w2.ID)
	}

	// A different request for the same money must be refused.
	if _, err := db.RequestWithdrawal(ctx, sellerID, 8000, "idem-B"); err == nil {
		t.Error("second withdrawal of the same balance succeeded, want insufficient funds")
	}

	// Approving twice must move the money once.
	if err := db.DecideWithdrawal(ctx, w1.ID, 1, true); err != nil {
		t.Fatalf("DecideWithdrawal: %v", err)
	}
	if err := db.DecideWithdrawal(ctx, w1.ID, 1, true); err != nil {
		t.Fatalf("DecideWithdrawal replay: %v", err)
	}

	bal, err = db.BalanceFor(ctx, &sellerID, AcctSellerWithdrawable)
	if err != nil {
		t.Fatalf("BalanceFor after payout: %v", err)
	}
	if bal != 0 {
		t.Errorf("withdrawable after payout = %d, want 0 (money moved twice or not at all)", bal)
	}
	assertLedgerBalances(t, db)
}

// TestRefundAfterWithdrawalRecordsDebt covers the brief's second question: the
// seller withdrew, then the buyer got a refund.
func TestRefundAfterWithdrawalRecordsDebt(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	sellerID, buyerID, productID := seedProduct(t, db, 1, 10000)
	o, err := db.PlaceOrder(ctx, buyerID, productID, 1, time.Minute)
	if err != nil {
		t.Fatalf("PlaceOrder: %v", err)
	}
	if _, err := db.IngestPaymentEvent(ctx, payEvent("evt-rf", o, 1)); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	if _, err := db.ProcessPendingEvents(ctx, settleFast, 10); err != nil {
		t.Fatalf("process: %v", err)
	}
	time.Sleep(2 * settleFast)
	if _, err := db.MatureSettlements(ctx, 10); err != nil {
		t.Fatalf("MatureSettlements: %v", err)
	}

	w, err := db.RequestWithdrawal(ctx, sellerID, 8000, "idem-rf")
	if err != nil {
		t.Fatalf("RequestWithdrawal: %v", err)
	}
	if err := db.DecideWithdrawal(ctx, w.ID, 1, true); err != nil {
		t.Fatalf("DecideWithdrawal: %v", err)
	}

	// Money is out of the building. Now the buyer is refunded.
	if _, err := db.IngestPaymentEvent(ctx, PaymentEvent{
		EventID: "evt-rf-refund", OrderID: o.ID, Kind: "refunded",
		AmountCents: o.AmountCents, ProviderSeq: 2, OccurredAt: time.Now(),
	}); err != nil {
		t.Fatalf("ingest refund: %v", err)
	}
	if _, err := db.ProcessPendingEvents(ctx, settleFast, 10); err != nil {
		t.Fatalf("process refund: %v", err)
	}

	// The seller's share is clawed back into a negative balance: a real debt,
	// recorded rather than hidden.
	bal, err := db.BalanceFor(ctx, &sellerID, AcctSellerWithdrawable)
	if err != nil {
		t.Fatalf("BalanceFor: %v", err)
	}
	if bal != -8000 {
		t.Errorf("seller withdrawable after refund = %d, want -8000 (debt not recorded)", bal)
	}

	got, err := db.GetOrder(ctx, o.ID)
	if err != nil {
		t.Fatalf("GetOrder: %v", err)
	}
	if got.State != "refunded" {
		t.Errorf("order state = %q, want %q", got.State, "refunded")
	}
	assertLedgerBalances(t, db)
}

// assertLedgerBalances is the invariant every money test ends with: no ledger
// transaction may fail to sum to zero.
func assertLedgerBalances(t *testing.T, db *DB) {
	t.Helper()
	bad, err := db.UnbalancedTxns(context.Background())
	if err != nil {
		t.Fatalf("UnbalancedTxns: %v", err)
	}
	if len(bad) > 0 {
		t.Errorf("ledger transactions that do not sum to zero: %v", bad)
	}
}

var _ = fmt.Sprintf
