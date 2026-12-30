package store

import (
	"context"
	"fmt"
	"time"

	"github.com/tikhub/marketplace/internal/domain"
)

type Product struct {
	ID             int64  `json:"id"`
	SellerID       int64  `json:"seller_id"`
	Kind           string `json:"kind"`
	Title          string `json:"title"`
	UnitPriceCents int64  `json:"unit_price_cents"`
	PlatformBPS    int    `json:"platform_bps"`
	ReferrerBPS    int    `json:"referrer_bps"`
	Available      int    `json:"available"`
}

func (d *DB) ListProducts(ctx context.Context) ([]Product, error) {
	rows, err := d.Pool.Query(ctx, `
		SELECT p.id, p.seller_id, p.kind, p.title, p.unit_price_cents,
		       p.platform_bps, p.referrer_bps,
		       (SELECT count(*) FROM inventory_items i
		         WHERE i.product_id = p.id AND i.state = 'available')
		  FROM products p
		 WHERE p.active
		 ORDER BY p.id`)
	if err != nil {
		return nil, fmt.Errorf("store: list products: %w", err)
	}
	defer rows.Close()

	out := []Product{}
	for rows.Next() {
		var p Product
		if err := rows.Scan(&p.ID, &p.SellerID, &p.Kind, &p.Title, &p.UnitPriceCents,
			&p.PlatformBPS, &p.ReferrerBPS, &p.Available); err != nil {
			return nil, fmt.Errorf("store: scan product: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type OrderRow struct {
	ID          int64      `json:"id"`
	ProductID   int64      `json:"product_id"`
	Title       string     `json:"title"`
	Quantity    int        `json:"quantity"`
	AmountCents int64      `json:"amount_cents"`
	State       string     `json:"state"`
	CreatedAt   time.Time  `json:"created_at"`
	PaidAt      *time.Time `json:"paid_at"`
	SettlesAt   *time.Time `json:"settles_at"`
}

// ListOrdersForBuyer is scoped by buyer_id in SQL, not filtered afterwards.
// Tenant isolation that depends on the caller remembering to filter is a bug
// waiting to happen; here it is impossible to ask for someone else's orders.
func (d *DB) ListOrdersForBuyer(ctx context.Context, buyerID int64, limit int) ([]OrderRow, error) {
	return d.listOrders(ctx, `o.buyer_id = $1`, buyerID, limit)
}

// ListOrdersForSeller scopes to orders of products this seller owns.
func (d *DB) ListOrdersForSeller(ctx context.Context, sellerID int64, limit int) ([]OrderRow, error) {
	return d.listOrders(ctx, `p.seller_id = $1`, sellerID, limit)
}

func (d *DB) listOrders(ctx context.Context, where string, owner int64, limit int) ([]OrderRow, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := fmt.Sprintf(`
		SELECT o.id, o.product_id, p.title, o.quantity, o.amount_cents, o.state,
		       o.created_at, o.paid_at, o.settles_at
		  FROM orders o JOIN products p ON p.id = o.product_id
		 WHERE %s
		 ORDER BY o.id DESC
		 LIMIT %d`, where, limit)

	rows, err := d.Pool.Query(ctx, q, owner)
	if err != nil {
		return nil, fmt.Errorf("store: list orders: %w", err)
	}
	defer rows.Close()

	out := []OrderRow{}
	for rows.Next() {
		var o OrderRow
		if err := rows.Scan(&o.ID, &o.ProductID, &o.Title, &o.Quantity, &o.AmountCents,
			&o.State, &o.CreatedAt, &o.PaidAt, &o.SettlesAt); err != nil {
			return nil, fmt.Errorf("store: scan order: %w", err)
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// OrderSecrets returns the delivered goods for an order, decrypting on read.
// The buyer_id is part of the query: another buyer asking for this order id
// gets nothing rather than someone else's licence keys.
func (d *DB) OrderSecrets(ctx context.Context, orderID, buyerID int64, key []byte) ([]string, error) {
	rows, err := d.Pool.Query(ctx, `
		SELECT i.secret_cipher
		  FROM inventory_items i JOIN orders o ON o.id = i.order_id
		 WHERE i.order_id = $1 AND o.buyer_id = $2 AND i.state = 'delivered'
		 ORDER BY i.id`, orderID, buyerID)
	if err != nil {
		return nil, fmt.Errorf("store: order secrets: %w", err)
	}
	defer rows.Close()

	out := []string{}
	for rows.Next() {
		var sealed []byte
		if err := rows.Scan(&sealed); err != nil {
			return nil, fmt.Errorf("store: scan secret: %w", err)
		}
		plain, err := domain.OpenSecret(key, sealed)
		if err != nil {
			return nil, err
		}
		out = append(out, plain)
	}
	return out, rows.Err()
}

type WithdrawalRow struct {
	ID          int64      `json:"id"`
	AmountCents int64      `json:"amount_cents"`
	State       string     `json:"state"`
	RequestedAt time.Time  `json:"requested_at"`
	DecidedAt   *time.Time `json:"decided_at"`
}

func (d *DB) ListWithdrawals(ctx context.Context, sellerID int64) ([]WithdrawalRow, error) {
	rows, err := d.Pool.Query(ctx, `
		SELECT id, amount_cents, state, requested_at, decided_at
		  FROM withdrawals WHERE seller_id = $1 ORDER BY id DESC LIMIT 100`, sellerID)
	if err != nil {
		return nil, fmt.Errorf("store: list withdrawals: %w", err)
	}
	defer rows.Close()

	out := []WithdrawalRow{}
	for rows.Next() {
		var w WithdrawalRow
		if err := rows.Scan(&w.ID, &w.AmountCents, &w.State, &w.RequestedAt, &w.DecidedAt); err != nil {
			return nil, fmt.Errorf("store: scan withdrawal: %w", err)
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// SellerDashboard is everything the seller view needs in one round trip.
type SellerDashboard struct {
	PendingCents      int64           `json:"pending_cents"`
	WithdrawableCents int64           `json:"withdrawable_cents"`
	LifetimeCents     int64           `json:"lifetime_cents"`
	Orders            []OrderRow      `json:"orders"`
	Withdrawals       []WithdrawalRow `json:"withdrawals"`
}

func (d *DB) SellerDashboardFor(ctx context.Context, sellerID int64) (SellerDashboard, error) {
	var out SellerDashboard

	pending, err := d.BalanceFor(ctx, &sellerID, AcctSellerPending)
	if err != nil {
		return out, err
	}
	withdrawable, err := d.BalanceFor(ctx, &sellerID, AcctSellerWithdrawable)
	if err != nil {
		return out, err
	}
	out.PendingCents = pending
	out.WithdrawableCents = withdrawable

	if err := d.Pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(e.amount_cents), 0)
		  FROM ledger_entries e
		  JOIN ledger_txns t ON t.id = e.txn_id
		  JOIN accounts a ON a.id = e.account_id
		 WHERE a.owner_id = $1 AND t.kind = 'order_paid'`,
		sellerID).Scan(&out.LifetimeCents); err != nil {
		return out, fmt.Errorf("store: lifetime earnings: %w", err)
	}

	if out.Orders, err = d.ListOrdersForSeller(ctx, sellerID, 50); err != nil {
		return out, err
	}
	if out.Withdrawals, err = d.ListWithdrawals(ctx, sellerID); err != nil {
		return out, err
	}
	return out, nil
}
