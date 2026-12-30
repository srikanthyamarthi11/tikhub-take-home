package store

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// ExpireStaleOrders releases stock whose hold lapsed. A sweep, not a per-order
// timer: a timer dies with its process and strands the stock forever, while a
// sweep recovers by itself after any restart.
func (d *DB) ExpireStaleOrders(ctx context.Context, limit int) (int, error) {
	released := 0

	for released < limit {
		did := false
		err := d.InTx(ctx, pgx.ReadCommitted, func(tx pgx.Tx) error {
			var orderID int64
			err := tx.QueryRow(ctx, `
				SELECT id FROM orders
				 WHERE state = 'pending_payment' AND reserve_expires_at < now()
				 ORDER BY reserve_expires_at
				   FOR UPDATE SKIP LOCKED
				 LIMIT 1`).Scan(&orderID)
			if err == pgx.ErrNoRows {
				return nil
			}
			if err != nil {
				return fmt.Errorf("store: find expired order: %w", err)
			}
			did = true

			if _, err := tx.Exec(ctx, `
				UPDATE orders SET state = 'expired', updated_at = now()
				 WHERE id = $1 AND state = 'pending_payment'`, orderID); err != nil {
				return fmt.Errorf("store: expire order: %w", err)
			}
			return releaseInventory(ctx, tx, orderID)
		})
		if err != nil {
			return released, err
		}
		if !did {
			break
		}
		released++
	}
	return released, nil
}

// MatureSettlements moves seller money from pending to withdrawable once the
// settlement period elapses. Keyed on order id, so a second sweep is a no-op.
func (d *DB) MatureSettlements(ctx context.Context, limit int) (int, error) {
	matured := 0

	for matured < limit {
		did := false
		err := d.InTx(ctx, pgx.ReadCommitted, func(tx pgx.Tx) error {
			var orderID, productID int64
			err := tx.QueryRow(ctx, `
				SELECT id, product_id FROM orders
				 WHERE state = 'delivered'
				   AND settles_at IS NOT NULL AND settles_at < now()
				   AND NOT EXISTS (
				       SELECT 1 FROM ledger_txns
				        WHERE kind = 'settlement_matured' AND order_id = orders.id)
				 ORDER BY settles_at
				   FOR UPDATE SKIP LOCKED
				 LIMIT 1`).Scan(&orderID, &productID)
			if err == pgx.ErrNoRows {
				return nil
			}
			if err != nil {
				return fmt.Errorf("store: find matured order: %w", err)
			}
			did = true

			var sellerID int64
			if err := tx.QueryRow(ctx,
				`SELECT seller_id FROM products WHERE id = $1`, productID).Scan(&sellerID); err != nil {
				return fmt.Errorf("store: load seller: %w", err)
			}

			// How much of this order still sits in pending.
			var amount int64
			if err := tx.QueryRow(ctx, `
				SELECT COALESCE(SUM(e.amount_cents), 0)
				  FROM ledger_entries e
				  JOIN ledger_txns t ON t.id = e.txn_id
				  JOIN accounts a ON a.id = e.account_id
				 WHERE t.order_id = $1 AND a.owner_id = $2 AND a.purpose = $3`,
				orderID, sellerID, AcctSellerPending).Scan(&amount); err != nil {
				return fmt.Errorf("store: compute matured amount: %w", err)
			}
			if amount <= 0 {
				// Refunded before it matured: mark it done so the sweep moves on.
				_, err := tx.Exec(ctx,
					`INSERT INTO ledger_txns (kind, order_id, idem_key) VALUES ($1, $2, $3)
					 ON CONFLICT (idem_key) DO NOTHING`,
					"settlement_matured", orderID, fmt.Sprintf("mature:%d", orderID))
				return err
			}

			pending, err := EnsureAccount(ctx, tx, &sellerID, AcctSellerPending)
			if err != nil {
				return err
			}
			withdrawable, err := EnsureAccount(ctx, tx, &sellerID, AcctSellerWithdrawable)
			if err != nil {
				return err
			}

			_, err = PostTxn(ctx, tx, "settlement_matured", &orderID,
				fmt.Sprintf("mature:%d", orderID), []Entry{
					{AccountID: pending, Amount: -amount},
					{AccountID: withdrawable, Amount: amount},
				})
			return err
		})
		if err != nil {
			return matured, err
		}
		if !did {
			break
		}
		matured++
	}
	return matured, nil
}
