package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tikhub/marketplace/internal/money"
)

// PaymentEvent is a callback as the provider sent it.
type PaymentEvent struct {
	EventID     string
	OrderID     int64
	Kind        string // payment_succeeded | payment_failed | refunded
	AmountCents int64
	ProviderSeq int64
	OccurredAt  time.Time
}

// IngestPaymentEvent records a callback and reports whether it was new.
// Recording is all the HTTP handler does: it is fast, cannot fail for business
// reasons, and event_id being the PK makes a duplicate delivery a no-op.
func (d *DB) IngestPaymentEvent(ctx context.Context, ev PaymentEvent) (isNew bool, err error) {
	tag, err := d.Pool.Exec(ctx, `
		INSERT INTO payment_events (event_id, order_id, kind, amount_cents, provider_seq, occurred_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (event_id) DO NOTHING`,
		ev.EventID, ev.OrderID, ev.Kind, ev.AmountCents, ev.ProviderSeq, ev.OccurredAt)
	if err != nil {
		return false, fmt.Errorf("store: ingest payment event: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// maxEventAttempts caps retries before an event is parked. Retrying forever
// sounds safe but is not: the sweep takes the oldest first, so one bad callback
// would block every later one and payments would stop entirely.
const maxEventAttempts = 5

// ProcessPendingEvents applies every unprocessed callback. Safe to run
// concurrently with itself: each event row is claimed with SKIP LOCKED.
func (d *DB) ProcessPendingEvents(ctx context.Context, settlementDelay time.Duration, limit int) (int, error) {
	processed := 0
	var firstErr error

	for processed < limit {
		did, err := d.processOneEvent(ctx, settlementDelay)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if !did {
			break
		}
		processed++
	}
	return processed, firstErr
}

// FailedEvents lists callbacks that were parked after repeated failures.
func (d *DB) FailedEvents(ctx context.Context, limit int) ([]FailedEvent, error) {
	rows, err := d.Pool.Query(ctx, `
		SELECT event_id, order_id, kind, attempts, COALESCE(last_error, ''), failed_at
		  FROM payment_events WHERE failed_at IS NOT NULL
		 ORDER BY failed_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("store: list failed events: %w", err)
	}
	defer rows.Close()

	out := []FailedEvent{}
	for rows.Next() {
		var f FailedEvent
		if err := rows.Scan(&f.EventID, &f.OrderID, &f.Kind, &f.Attempts, &f.LastError, &f.FailedAt); err != nil {
			return nil, fmt.Errorf("store: scan failed event: %w", err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// FailedEvent is a callback that could not be applied and was parked.
type FailedEvent struct {
	EventID   string    `json:"event_id"`
	OrderID   int64     `json:"order_id"`
	Kind      string    `json:"kind"`
	Attempts  int       `json:"attempts"`
	LastError string    `json:"last_error"`
	FailedAt  time.Time `json:"failed_at"`
}

func (d *DB) processOneEvent(ctx context.Context, settlementDelay time.Duration) (bool, error) {
	var claimed string
	found := false

	err := d.InTx(ctx, pgx.ReadCommitted, func(tx pgx.Tx) error {
		var ev PaymentEvent
		err := tx.QueryRow(ctx, `
			SELECT event_id, order_id, kind, amount_cents, provider_seq, occurred_at
			  FROM payment_events
			 WHERE processed_at IS NULL AND failed_at IS NULL
			 ORDER BY received_at
			   FOR UPDATE SKIP LOCKED
			 LIMIT 1`).
			Scan(&ev.EventID, &ev.OrderID, &ev.Kind, &ev.AmountCents, &ev.ProviderSeq, &ev.OccurredAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("store: claim payment event: %w", err)
		}
		found = true
		claimed = ev.EventID

		if err := applyEvent(ctx, tx, ev, settlementDelay); err != nil {
			return err
		}

		_, err = tx.Exec(ctx,
			`UPDATE payment_events SET processed_at = now(), attempts = attempts + 1
			  WHERE event_id = $1`, ev.EventID)
		if err != nil {
			return fmt.Errorf("store: mark event processed: %w", err)
		}
		return nil
	})

	if err != nil && claimed != "" {
		// The work rolled back, so the attempt count has to be written by a
		// separate transaction or it would roll back with it.
		d.recordEventFailure(ctx, claimed, err)
	}
	return found, err
}

// recordEventFailure counts the attempt and parks the event once it has failed
// too often. Needs its own transaction: the work's transaction just rolled back.
func (d *DB) recordEventFailure(ctx context.Context, eventID string, cause error) {
	_, _ = d.Pool.Exec(ctx, `
		UPDATE payment_events
		   SET attempts   = attempts + 1,
		       last_error = $2,
		       failed_at  = CASE WHEN attempts + 1 >= $3 THEN now() ELSE NULL END
		 WHERE event_id = $1`, eventID, cause.Error(), maxEventAttempts)
}

// applyEvent moves the order's state machine and posts the money. Ordering comes
// from guarded transitions ("move FROM this exact state"), never arrival order,
// so a stale failure arriving after a success finds nothing to do.
func applyEvent(ctx context.Context, tx pgx.Tx, ev PaymentEvent, settlementDelay time.Duration) error {
	// Lock the order for the rest of the transaction.
	var state string
	var productID int64
	var amount int64
	var expiresAt time.Time
	err := tx.QueryRow(ctx, `
		SELECT state, product_id, amount_cents, reserve_expires_at
		  FROM orders WHERE id = $1 FOR UPDATE`, ev.OrderID).
		Scan(&state, &productID, &amount, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("store: payment event %s references unknown order %d", ev.EventID, ev.OrderID)
	}
	if err != nil {
		return fmt.Errorf("store: lock order: %w", err)
	}

	switch ev.Kind {
	case "payment_failed":
		// Only meaningful while still awaiting payment. Anything else is stale.
		_, err := tx.Exec(ctx,
			`UPDATE orders SET state = 'expired', updated_at = now()
			  WHERE id = $1 AND state = 'pending_payment'`, ev.OrderID)
		if err != nil {
			return fmt.Errorf("store: apply payment_failed: %w", err)
		}
		return releaseInventory(ctx, tx, ev.OrderID)

	case "payment_succeeded":
		if ev.AmountCents != amount {
			return fmt.Errorf("store: event %s pays %d but order %d is %d",
				ev.EventID, ev.AmountCents, ev.OrderID, amount)
		}
		switch state {
		case "paid", "delivered":
			return nil // already applied; duplicate or replay
		case "refunded":
			return nil // already reversed; a late success changes nothing
		case "expired":
			// Hold lapsed and stock went back on sale, but the money arrived anyway.
			return handleLateSuccess(ctx, tx, ev, productID, settlementDelay)
		case "pending_payment":
			return settleOrder(ctx, tx, ev, productID, settlementDelay)
		default:
			return fmt.Errorf("store: order %d in unexpected state %q", ev.OrderID, state)
		}

	case "refunded":
		if state != "paid" && state != "delivered" {
			return nil // nothing to reverse
		}
		return refundOrder(ctx, tx, ev)

	default:
		return fmt.Errorf("store: unknown event kind %q", ev.Kind)
	}
}

// settleOrder marks an order paid, delivers its units and posts the split.
func settleOrder(ctx context.Context, tx pgx.Tx, ev PaymentEvent, productID int64, settlementDelay time.Duration) error {
	var sellerID int64
	var referrerID *int64
	var platformBPS, referrerBPS int
	err := tx.QueryRow(ctx, `
		SELECT seller_id, referrer_id, platform_bps, referrer_bps
		  FROM products WHERE id = $1`, productID).
		Scan(&sellerID, &referrerID, &platformBPS, &referrerBPS)
	if err != nil {
		return fmt.Errorf("store: load product for split: %w", err)
	}

	split, err := money.Divide(ev.AmountCents, platformBPS, referrerBPS)
	if err != nil {
		return fmt.Errorf("store: divide order %d: %w", ev.OrderID, err)
	}
	// The split must equal what the buyer paid, exactly.
	if split.Total() != ev.AmountCents {
		return fmt.Errorf("store: split of order %d sums to %d, buyer paid %d",
			ev.OrderID, split.Total(), ev.AmountCents)
	}

	paidAt := ev.OccurredAt
	_, err = tx.Exec(ctx, `
		UPDATE orders
		   SET state = 'delivered', paid_at = $2, settles_at = $3, updated_at = now()
		 WHERE id = $1 AND state IN ('pending_payment','expired')`,
		ev.OrderID, paidAt, paidAt.Add(settlementDelay))
	if err != nil {
		return fmt.Errorf("store: mark order paid: %w", err)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE inventory_items SET state = 'delivered'
		 WHERE order_id = $1 AND state = 'reserved'`, ev.OrderID); err != nil {
		return fmt.Errorf("store: deliver inventory: %w", err)
	}

	buyerCash, err := platformAccount(ctx, tx, AcctBuyerCash)
	if err != nil {
		return err
	}
	sellerPending, err := EnsureAccount(ctx, tx, &sellerID, AcctSellerPending)
	if err != nil {
		return err
	}
	platformRev, err := platformAccount(ctx, tx, AcctPlatformRevenue)
	if err != nil {
		return err
	}

	entries := []Entry{
		{AccountID: buyerCash, Amount: -ev.AmountCents},
		{AccountID: sellerPending, Amount: split.Seller},
		{AccountID: platformRev, Amount: split.Platform},
	}
	if split.Referrer > 0 && referrerID != nil {
		refAcct, err := EnsureAccount(ctx, tx, referrerID, AcctReferrerWithdrawable)
		if err != nil {
			return err
		}
		entries = append(entries, Entry{AccountID: refAcct, Amount: split.Referrer})
	} else if split.Referrer > 0 {
		// No referrer on the product but a non-zero share: the platform keeps it
		// rather than leaving the transaction unbalanced.
		entries = append(entries, Entry{AccountID: platformRev, Amount: split.Referrer})
	}

	orderID := ev.OrderID
	_, err = PostTxn(ctx, tx, "order_paid", &orderID, "order_paid:"+ev.EventID, entries)
	return err
}

// handleLateSuccess handles payment arriving after the hold lapsed: take the
// stock back if it is still there, otherwise record the payment AND an immediate
// refund. Both legs are booked because both really happened at the provider.
func handleLateSuccess(ctx context.Context, tx pgx.Tx, ev PaymentEvent, productID int64, settlementDelay time.Duration) error {
	var quantity int
	if err := tx.QueryRow(ctx,
		`SELECT quantity FROM orders WHERE id = $1`, ev.OrderID).Scan(&quantity); err != nil {
		return fmt.Errorf("store: load quantity: %w", err)
	}

	rows, err := tx.Query(ctx, `
		UPDATE inventory_items SET state = 'reserved', order_id = $1
		 WHERE id IN (
		       SELECT id FROM inventory_items
		        WHERE product_id = $2 AND state = 'available'
		        ORDER BY id FOR UPDATE SKIP LOCKED LIMIT $3)
		RETURNING id`, ev.OrderID, productID, quantity)
	if err != nil {
		return fmt.Errorf("store: re-reserve stock: %w", err)
	}
	reclaimed := 0
	for rows.Next() {
		reclaimed++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("store: re-reserve rows: %w", err)
	}

	if reclaimed == quantity {
		return settleOrder(ctx, tx, ev, productID, settlementDelay)
	}

	// Cannot fulfil: release anything grabbed, then refund.
	if reclaimed > 0 {
		if err := releaseInventory(ctx, tx, ev.OrderID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE orders SET state = 'unfulfillable', paid_at = $2, updated_at = now()
		 WHERE id = $1`, ev.OrderID, ev.OccurredAt); err != nil {
		return fmt.Errorf("store: mark unfulfillable: %w", err)
	}

	// Money in, money straight back out.
	buyerCash, err := platformAccount(ctx, tx, AcctBuyerCash)
	if err != nil {
		return err
	}
	platformCash, err := platformAccount(ctx, tx, AcctPlatformCash)
	if err != nil {
		return err
	}
	orderID := ev.OrderID
	if _, err := PostTxn(ctx, tx, "payment_unfulfillable", &orderID,
		"unfulfillable_in:"+ev.EventID, []Entry{
			{AccountID: buyerCash, Amount: -ev.AmountCents},
			{AccountID: platformCash, Amount: ev.AmountCents},
		}); err != nil {
		return err
	}
	_, err = PostTxn(ctx, tx, "auto_refund", &orderID,
		"unfulfillable_out:"+ev.EventID, []Entry{
			{AccountID: platformCash, Amount: -ev.AmountCents},
			{AccountID: buyerCash, Amount: ev.AmountCents},
		})
	return err
}

// refundOrder reverses a settled order. If the seller already withdrew, their
// withdrawable balance goes NEGATIVE: a real debt the platform fronts and future
// earnings net against. Hiding it would make the ledger disagree with reality.
func refundOrder(ctx context.Context, tx pgx.Tx, ev PaymentEvent) error {
	var productID int64
	if err := tx.QueryRow(ctx,
		`SELECT product_id FROM orders WHERE id = $1`, ev.OrderID).Scan(&productID); err != nil {
		return fmt.Errorf("store: load order for refund: %w", err)
	}

	var sellerID int64
	var referrerID *int64
	var platformBPS, referrerBPS int
	if err := tx.QueryRow(ctx, `
		SELECT seller_id, referrer_id, platform_bps, referrer_bps
		  FROM products WHERE id = $1`, productID).
		Scan(&sellerID, &referrerID, &platformBPS, &referrerBPS); err != nil {
		return fmt.Errorf("store: load product for refund: %w", err)
	}

	split, err := money.Divide(ev.AmountCents, platformBPS, referrerBPS)
	if err != nil {
		return fmt.Errorf("store: divide refund: %w", err)
	}

	buyerCash, err := platformAccount(ctx, tx, AcctBuyerCash)
	if err != nil {
		return err
	}
	platformRev, err := platformAccount(ctx, tx, AcctPlatformRevenue)
	if err != nil {
		return err
	}

	sellerLeg, err := chooseSellerClawbackAccount(ctx, tx, sellerID, ev.OrderID)
	if err != nil {
		return err
	}

	entries := []Entry{
		{AccountID: buyerCash, Amount: ev.AmountCents},
		{AccountID: sellerLeg, Amount: -split.Seller},
		{AccountID: platformRev, Amount: -split.Platform},
	}
	if split.Referrer > 0 && referrerID != nil {
		refAcct, err := EnsureAccount(ctx, tx, referrerID, AcctReferrerWithdrawable)
		if err != nil {
			return err
		}
		entries = append(entries, Entry{AccountID: refAcct, Amount: -split.Referrer})
	} else if split.Referrer > 0 {
		entries = append(entries, Entry{AccountID: platformRev, Amount: -split.Referrer})
	}

	if _, err := tx.Exec(ctx,
		`UPDATE orders SET state = 'refunded', updated_at = now() WHERE id = $1`,
		ev.OrderID); err != nil {
		return fmt.Errorf("store: mark refunded: %w", err)
	}

	orderID := ev.OrderID
	_, err = PostTxn(ctx, tx, "order_refunded", &orderID, "refund:"+ev.EventID, entries)
	return err
}

// chooseSellerClawbackAccount returns the account where THIS order's money sits.
// Keying on the seller's total pending balance instead would let a refund raid
// another order's unmatured money and leave this one's still withdrawable.
func chooseSellerClawbackAccount(ctx context.Context, tx pgx.Tx, sellerID, orderID int64) (int64, error) {
	var matured bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM ledger_txns
		                WHERE kind = 'settlement_matured' AND order_id = $1)`,
		orderID).Scan(&matured); err != nil {
		return 0, fmt.Errorf("store: check settlement maturity: %w", err)
	}
	if !matured {
		return EnsureAccount(ctx, tx, &sellerID, AcctSellerPending)
	}
	// Matured, maybe already withdrawn: this may go negative, which is the debt.
	return EnsureAccount(ctx, tx, &sellerID, AcctSellerWithdrawable)
}

func platformAccount(ctx context.Context, tx pgx.Tx, purpose string) (int64, error) {
	return EnsureAccount(ctx, tx, nil, purpose)
}

// releaseInventory puts an order's reserved units back on sale.
func releaseInventory(ctx context.Context, tx pgx.Tx, orderID int64) error {
	_, err := tx.Exec(ctx, `
		UPDATE inventory_items SET state = 'available', order_id = NULL
		 WHERE order_id = $1 AND state = 'reserved'`, orderID)
	if err != nil {
		return fmt.Errorf("store: release inventory: %w", err)
	}
	return nil
}
