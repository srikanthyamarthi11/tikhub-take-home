package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// Account purposes. Platform-owned accounts have a NULL owner_id.
const (
	AcctBuyerCash            = "buyer_cash"
	AcctSellerPending        = "seller_pending"
	AcctSellerWithdrawable   = "seller_withdrawable"
	AcctReferrerWithdrawable = "referrer_withdrawable"
	AcctPlatformRevenue      = "platform_revenue"
	AcctPlatformCash         = "platform_cash"
)

var ErrUnbalanced = errors.New("store: ledger transaction does not sum to zero")

// Entry is one leg of a ledger transaction. Positive credits the account,
// negative debits it.
type Entry struct {
	AccountID int64
	Amount    int64
}

// EnsureAccount returns the id of (owner, purpose), creating it if needed.
// DO UPDATE rather than DO NOTHING so RETURNING always yields the id.
func EnsureAccount(ctx context.Context, tx pgx.Tx, ownerID *int64, purpose string) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `
		INSERT INTO accounts (owner_id, purpose) VALUES ($1, $2)
		ON CONFLICT (owner_id, purpose) DO UPDATE SET purpose = EXCLUDED.purpose
		RETURNING id`, ownerID, purpose).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("store: ensure account %s: %w", purpose, err)
	}
	return id, nil
}

// PostTxn writes one balanced ledger transaction and refuses anything else.
// Entries must sum to zero, and idemKey makes a replayed event a no-op.
// Returns alreadyPosted=true when that key was already used.
func PostTxn(ctx context.Context, tx pgx.Tx, kind string, orderID *int64, idemKey string, entries []Entry) (alreadyPosted bool, err error) {
	if len(entries) == 0 {
		return false, errors.New("store: ledger transaction has no entries")
	}
	var sum int64
	for _, e := range entries {
		if e.Amount == 0 {
			return false, errors.New("store: ledger entry with zero amount")
		}
		sum += e.Amount
	}
	if sum != 0 {
		return false, fmt.Errorf("%w: entries sum to %d", ErrUnbalanced, sum)
	}

	var txnID int64
	err = tx.QueryRow(ctx, `
		INSERT INTO ledger_txns (kind, order_id, idem_key) VALUES ($1, $2, $3)
		RETURNING id`, kind, orderID, idemKey).Scan(&txnID)
	if err != nil {
		if IsUniqueViolation(err) {
			return true, nil // replay of an event already posted
		}
		return false, fmt.Errorf("store: insert ledger txn: %w", err)
	}

	for _, e := range entries {
		if _, err := tx.Exec(ctx,
			`INSERT INTO ledger_entries (txn_id, account_id, amount_cents) VALUES ($1, $2, $3)`,
			txnID, e.AccountID, e.Amount); err != nil {
			return false, fmt.Errorf("store: insert ledger entry: %w", err)
		}
	}
	return false, nil
}

// Balance recomputes an account's balance from its entries. There is no cached
// balance column anywhere: a cache would be a second truth that can drift.
func (d *DB) Balance(ctx context.Context, accountID int64) (int64, error) {
	var bal int64
	err := d.Pool.QueryRow(ctx,
		`SELECT COALESCE(SUM(amount_cents), 0) FROM ledger_entries WHERE account_id = $1`,
		accountID).Scan(&bal)
	if err != nil {
		return 0, fmt.Errorf("store: balance: %w", err)
	}
	return bal, nil
}

// BalanceFor resolves (owner, purpose) and returns its balance, or 0 when the
// account has never been used.
func (d *DB) BalanceFor(ctx context.Context, ownerID *int64, purpose string) (int64, error) {
	var bal int64
	err := d.Pool.QueryRow(ctx, `
		SELECT COALESCE(SUM(e.amount_cents), 0)
		  FROM accounts a LEFT JOIN ledger_entries e ON e.account_id = a.id
		 WHERE a.purpose = $2
		   AND (a.owner_id = $1 OR ($1::bigint IS NULL AND a.owner_id IS NULL))`,
		ownerID, purpose).Scan(&bal)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("store: balance for %s: %w", purpose, err)
	}
	return bal, nil
}

// UnbalancedTxns returns transactions whose entries do not sum to zero.
// If this is ever non-empty the books are broken and every number is suspect.
func (d *DB) UnbalancedTxns(ctx context.Context) ([]int64, error) {
	rows, err := d.Pool.Query(ctx, `
		SELECT txn_id FROM ledger_entries
		 GROUP BY txn_id HAVING SUM(amount_cents) <> 0`)
	if err != nil {
		return nil, fmt.Errorf("store: unbalanced txns: %w", err)
	}
	defer rows.Close()

	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: scan unbalanced txn: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
