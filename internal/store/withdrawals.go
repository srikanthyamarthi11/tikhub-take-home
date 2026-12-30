package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

var (
	ErrInsufficientFunds  = errors.New("store: insufficient withdrawable balance")
	ErrWithdrawalNotFound = errors.New("store: withdrawal not found")
	ErrBadTransition      = errors.New("store: withdrawal is not in a decidable state")
)

type Withdrawal struct {
	ID          int64  `json:"id"`
	SellerID    int64  `json:"seller_id"`
	AmountCents int64  `json:"amount_cents"`
	State       string `json:"state"`
}

// RequestWithdrawal creates a withdrawal against matured funds. Two mechanisms,
// because either alone leaks: idem_key UNIQUE stops a retry creating a second
// request, and a locked balance check stops two distinct requests draining the
// same money.
func (d *DB) RequestWithdrawal(ctx context.Context, sellerID, amount int64, idemKey string) (Withdrawal, error) {
	var out Withdrawal

	err := d.InTx(ctx, pgx.ReadCommitted, func(tx pgx.Tx) error {
		if amount <= 0 {
			return errors.New("store: withdrawal amount must be positive")
		}

		// Exact replay: answer from the existing row.
		var existingID int64
		var existingAmt int64
		var existingState string
		err := tx.QueryRow(ctx,
			`SELECT id, amount_cents, state FROM withdrawals WHERE idem_key = $1`, idemKey).
			Scan(&existingID, &existingAmt, &existingState)
		if err == nil {
			out = Withdrawal{ID: existingID, SellerID: sellerID, AmountCents: existingAmt, State: existingState}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("store: check withdrawal idempotency: %w", err)
		}

		acct, err := EnsureAccount(ctx, tx, &sellerID, AcctSellerWithdrawable)
		if err != nil {
			return err
		}

		// Lock the account so concurrent requests cannot both read a stale balance.
		if _, err := tx.Exec(ctx,
			`SELECT 1 FROM accounts WHERE id = $1 FOR UPDATE`, acct); err != nil {
			return fmt.Errorf("store: lock seller account: %w", err)
		}

		var available int64
		if err := tx.QueryRow(ctx,
			`SELECT COALESCE(SUM(amount_cents), 0) FROM ledger_entries WHERE account_id = $1`,
			acct).Scan(&available); err != nil {
			return fmt.Errorf("store: read withdrawable balance: %w", err)
		}

		// Money promised to a pending withdrawal is not available again.
		var reserved int64
		if err := tx.QueryRow(ctx, `
			SELECT COALESCE(SUM(amount_cents), 0) FROM withdrawals
			 WHERE seller_id = $1 AND state IN ('requested','approved')`,
			sellerID).Scan(&reserved); err != nil {
			return fmt.Errorf("store: read reserved withdrawals: %w", err)
		}

		if available-reserved < amount {
			return fmt.Errorf("%w: available %d, already requested %d, asked %d",
				ErrInsufficientFunds, available, reserved, amount)
		}

		err = tx.QueryRow(ctx, `
			INSERT INTO withdrawals (seller_id, amount_cents, idem_key)
			VALUES ($1, $2, $3) RETURNING id, seller_id, amount_cents, state`,
			sellerID, amount, idemKey).
			Scan(&out.ID, &out.SellerID, &out.AmountCents, &out.State)
		if err != nil {
			if IsUniqueViolation(err) {
				// Lost a race with an identical request: that is still success.
				return tx.QueryRow(ctx,
					`SELECT id, seller_id, amount_cents, state FROM withdrawals WHERE idem_key = $1`,
					idemKey).Scan(&out.ID, &out.SellerID, &out.AmountCents, &out.State)
			}
			return fmt.Errorf("store: insert withdrawal: %w", err)
		}
		return nil
	})

	if err != nil {
		return Withdrawal{}, err
	}
	return out, nil
}

// DecideWithdrawal is the admin approval step: approving posts the ledger entry
// that moves the money out, rejecting leaves the balance untouched.
func (d *DB) DecideWithdrawal(ctx context.Context, withdrawalID, adminID int64, approve bool) error {
	return d.InTx(ctx, pgx.ReadCommitted, func(tx pgx.Tx) error {
		var sellerID, amount int64
		var state string
		err := tx.QueryRow(ctx, `
			SELECT seller_id, amount_cents, state FROM withdrawals
			 WHERE id = $1 FOR UPDATE`, withdrawalID).
			Scan(&sellerID, &amount, &state)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrWithdrawalNotFound
		}
		if err != nil {
			return fmt.Errorf("store: lock withdrawal: %w", err)
		}
		if state != "requested" {
			// Replaying the same decision is idempotent; a contradicting one is
			// refused, so a caller is never told a change happened that did not.
			if (approve && state == "paid") || (!approve && state == "rejected") {
				return nil
			}
			return fmt.Errorf("%w (already %s)", ErrBadTransition, state)
		}

		next := "rejected"
		if approve {
			next = "paid"
		}
		if _, err := tx.Exec(ctx, `
			UPDATE withdrawals
			   SET state = $2, decided_at = now(), decided_by = $3
			 WHERE id = $1 AND state = 'requested'`,
			withdrawalID, next, adminID); err != nil {
			return fmt.Errorf("store: decide withdrawal: %w", err)
		}
		if !approve {
			return nil
		}

		withdrawable, err := EnsureAccount(ctx, tx, &sellerID, AcctSellerWithdrawable)
		if err != nil {
			return err
		}
		platformCash, err := platformAccount(ctx, tx, AcctPlatformCash)
		if err != nil {
			return err
		}

		_, err = PostTxn(ctx, tx, "withdrawal_paid", nil,
			fmt.Sprintf("withdrawal:%d", withdrawalID), []Entry{
				{AccountID: withdrawable, Amount: -amount},
				{AccountID: platformCash, Amount: amount},
			})
		return err
	})
}
