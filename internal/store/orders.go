package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	ErrOutOfStock    = errors.New("store: not enough stock")
	ErrOrderNotFound = errors.New("store: order not found")
)

type Order struct {
	ID               int64     `json:"id"`
	BuyerID          int64     `json:"buyer_id"`
	ProductID        int64     `json:"product_id"`
	Quantity         int       `json:"quantity"`
	AmountCents      int64     `json:"amount_cents"`
	State            string    `json:"state"`
	ReserveExpiresAt time.Time `json:"reserve_expires_at"`
	CreatedAt        time.Time `json:"created_at"`
}

// PlaceOrder creates a pending order and reserves `quantity` units of stock.
// All-or-nothing: a short claim rolls the whole order back.
func (d *DB) PlaceOrder(ctx context.Context, buyerID, productID int64, quantity int, ttl time.Duration) (Order, error) {
	var out Order

	err := d.InTx(ctx, pgx.ReadCommitted, func(tx pgx.Tx) error {
		var unitPrice int64
		var active bool
		err := tx.QueryRow(ctx,
			`SELECT unit_price_cents, active FROM products WHERE id = $1`,
			productID).Scan(&unitPrice, &active)
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("store: product %d not found", productID)
		}
		if err != nil {
			return fmt.Errorf("store: load product: %w", err)
		}
		if !active {
			return fmt.Errorf("store: product %d is not for sale", productID)
		}

		amount := unitPrice * int64(quantity)
		expires := time.Now().Add(ttl)

		// Order row first: inventory_items.order_id references it.
		err = tx.QueryRow(ctx, `
			INSERT INTO orders (buyer_id, product_id, quantity, amount_cents, reserve_expires_at)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id, buyer_id, product_id, quantity, amount_cents, state,
			          reserve_expires_at, created_at`,
			buyerID, productID, quantity, amount, expires,
		).Scan(&out.ID, &out.BuyerID, &out.ProductID, &out.Quantity, &out.AmountCents,
			&out.State, &out.ReserveExpiresAt, &out.CreatedAt)
		if err != nil {
			return fmt.Errorf("store: insert order: %w", err)
		}

		// Claim and count in ONE statement, so there is no check-then-act window
		// to oversell through. SKIP LOCKED lets buyers claim in parallel.
		rows, err := tx.Query(ctx, `
			UPDATE inventory_items
			   SET state = 'reserved', order_id = $1
			 WHERE id IN (
			       SELECT id FROM inventory_items
			        WHERE product_id = $2 AND state = 'available'
			        ORDER BY id
			          FOR UPDATE SKIP LOCKED
			        LIMIT $3
			 )
			RETURNING id`,
			out.ID, productID, quantity)
		if err != nil {
			return fmt.Errorf("store: claim stock: %w", err)
		}
		claimed := 0
		for rows.Next() {
			claimed++
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return fmt.Errorf("store: claim stock rows: %w", err)
		}

		if claimed < quantity {
			// Partial reservations would leak stock and strand an unfulfillable order.
			return fmt.Errorf("%w: wanted %d, could claim %d", ErrOutOfStock, quantity, claimed)
		}
		return nil
	})

	if err != nil {
		return Order{}, err
	}
	return out, nil
}

// AvailableStock is for display only: it is stale the instant it returns.
func (d *DB) AvailableStock(ctx context.Context, productID int64) (int, error) {
	var n int
	err := d.Pool.QueryRow(ctx,
		`SELECT count(*) FROM inventory_items WHERE product_id = $1 AND state = 'available'`,
		productID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: available stock: %w", err)
	}
	return n, nil
}

// GetOrder loads a single order.
func (d *DB) GetOrder(ctx context.Context, id int64) (Order, error) {
	var o Order
	err := d.Pool.QueryRow(ctx, `
		SELECT id, buyer_id, product_id, quantity, amount_cents, state,
		       reserve_expires_at, created_at
		  FROM orders WHERE id = $1`, id,
	).Scan(&o.ID, &o.BuyerID, &o.ProductID, &o.Quantity, &o.AmountCents, &o.State,
		&o.ReserveExpiresAt, &o.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Order{}, ErrOrderNotFound
	}
	if err != nil {
		return Order{}, fmt.Errorf("store: get order: %w", err)
	}
	return o, nil
}
