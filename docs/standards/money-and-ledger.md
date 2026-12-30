# Money and the ledger

How amounts are held, split and posted. Guarantees G3, G4 and G5 in [overview.md](../overview.md) depend on every rule here.

## Amounts

- **Do:** hold every amount as `int64` cents, in Go, SQL (`BIGINT`) and on the wire.
- **Do:** hold every percentage as basis points (`INT`, 10000 = 100%).
- **Do:** format money only at the edge, in `money()` in `web/src/api.ts`.
- **Don't:** use `float32`, `float64`, `NUMERIC` or `Decimal` for an amount anywhere in the backend.
- **Don't:** divide cents by 100 for anything except display. The seller chart does this for its axis. Keep it there.
- **Do:** compute a multiplication before its division (`gross * bps / 10000`), as `money.Divide` does.

## Splitting

- **Do:** call `money.Divide` for every split. It floors the platform and referrer legs and gives the seller the remainder, so the legs always sum to the gross.
- **Do:** assert `split.Total() == gross` before posting.
- **Do:** compute a refund's split from the order's own amount and the product's percentages at the time of the refund. Today the percentages are read from the product row, so editing a product's percentages between sale and refund changes the reversal. Store the three leg amounts on the order when it settles, and reverse those.
- **Don't:** round the seller's share. Rounding dust goes to the seller by rule.

## Posting

Every movement of money is one `PostTxn` call.

- **Do:** build a slice of signed `Entry` values. Credits are positive and debits negative. They sum to zero.
- **Do:** give each posting an `idem_key` shaped `<kind>:<source id>`, such as `order_paid:<event_id>`, `refund:<event_id>`, `mature:<order_id>` or `withdrawal:<withdrawal_id>`. A replay returns `alreadyPosted` and changes nothing.
- **Do:** post in the same transaction as the state change that causes it. A state change without its posting, or the reverse, is a bug.
- **Don't:** insert into `ledger_txns` or `ledger_entries` outside `PostTxn`. `MatureSettlements` does this once for refunded-before-maturity orders. That path should post a zero-effect marker through a named helper, not raw SQL.
- **Don't:** post a zero-amount entry. `PostTxn` refuses it.

## Balances

- **Do:** read a balance as `SUM(amount_cents)` over the account's entries.
- **Don't:** add a balance column, a counter or a cache.
- **Do:** when a balance decides whether money may leave, read it while holding the lock on that account row. A read without the lock is only for display.
- **Do:** every code path that posts to an account whose balance gates a payout takes that account's lock first. That means `refundOrder` and `MatureSettlements` as well as withdrawals. A lock that only one of the writers takes protects nothing.
- **Do:** when a balance would let money leave, subtract money already promised. For a seller that is the sum of `requested` withdrawals. Return the same figure to the dashboard.

## Accounts

- **Do:** give every account purpose a one-line meaning in [overview.md](../overview.md), and say whether it is an asset, a liability, revenue or a clearing account.
- **Do:** make a platform-owned account (`owner_id IS NULL`) a singleton. The constraint is `UNIQUE NULLS NOT DISTINCT`.
- **Target:** a paid withdrawal should credit an external payout clearing account, not `platform_cash`. Platform cash should change only when real money enters or leaves the platform's own funds, so that the ledger can be reconciled against a bank. Make this change with a migration and a new purpose, not by reinterpreting `platform_cash`.
- **Don't:** add an account purpose without adding it to the `CHECK` list in the schema and to the table in overview.

## Immutability

- **Do:** correct a mistake by posting a reversing transaction.
- **Don't:** `UPDATE` or `DELETE` ledger rows in application code.
- **Target:** the application's database role has no `UPDATE` or `DELETE` on `ledger_txns` or `ledger_entries`, and a deferred constraint trigger rejects any transaction whose entries do not sum to zero. Only a migration role may rewrite history, and a migration that does must say why.
- **Do:** run `UnbalancedTxns` on a schedule or from an admin endpoint. If it returns anything, stop paying out.

## Withdrawals

- **Do:** require an `idem_key` on every request. The client generates it once per user action and reuses it on retry.
- **Do:** check the balance again when an admin approves. A refund can claw money back between request and approval.
- **Don't:** reverse a decision. A repeat of the same decision succeeds without effect, and a contradicting one returns 409.
- **Do:** let a refund after a withdrawal take the seller's withdrawable balance negative. That is the debt. A request against a negative balance is refused by the same check as any other.

## Worked example: approval without a balance check

`RequestWithdrawal` checks that `available - reserved >= amount`. `DecideWithdrawal` does not check again.

**What goes wrong:**

1. Seller has 100.00 withdrawable and requests 100.00.
2. A refund for one of those orders arrives. The withdrawable balance falls to 20.00.
3. The admin approves. The ledger posts -100.00 and the balance becomes -80.00.
4. The platform has paid out money it already refunded to the buyer.

**What fits the rules:**

- On approval, lock the seller's withdrawable account, recompute the balance excluding this request, and refuse if it is below the amount.
- Take the same account lock in `refundOrder` and `MatureSettlements`.
- Test: request, then refund, then approve, and assert the approval is refused.

## Before you add to the ledger

1. Is every amount integer cents, and every percentage basis points?
2. Does the posting go through `PostTxn` with an `idem_key` that names its source?
3. Is it in the same transaction as the state change that causes it?
4. Does every writer to an account that gates a payout take that account's lock?
5. Does the dashboard show the same figure the payout check uses?
6. Is the account purpose documented in [overview.md](../overview.md)?
