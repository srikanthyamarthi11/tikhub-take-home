# Overview

What the marketplace does, what it must guarantee, and the state machines that carry the money. Read this first. The mechanisms are in [architecture.md](architecture.md) and the rules for changing them are in [standards/](standards/).

## The product

A platform sells license keys, dataset downloads and credit packs supplied by third-party sellers. A buyer places an order, pays through an external provider, and receives the goods. Each order's money is split between the platform, the seller and an optional referrer. Seller income becomes withdrawable after a 7-day settlement period, and an admin approves each withdrawal.

| Role | Can do |
| --- | --- |
| Buyer | Browse, place orders, pay, reveal delivered keys. |
| Seller | See orders, pending and withdrawable balance, request withdrawals. |
| Admin | Approve or reject withdrawals. |
| Referrer | Earns a share on products that name them. Not a login role yet. |

## The five guarantees

Every change is judged against these. A change that weakens one is wrong, however good the feature is.

| # | Guarantee | Mechanism | Where it lives |
| --- | --- | --- | --- |
| G1 | No overselling. A key is never sent to two buyers. | One-statement `UPDATE ... FOR UPDATE SKIP LOCKED` claim. | `store/orders.go` |
| G2 | Callbacks may be duplicated, late or out of order and the outcome is still correct. | `event_id` primary key, guarded transitions, parking of unapplicable events. | `store/payments.go` |
| G3 | Each order's legs add up to exactly what the buyer paid. | Integer cents. Seller takes the remainder. `PostTxn` refuses non-zero sums. | `money/split.go`, `store/ledger.go` |
| G4 | The same balance is never withdrawn twice. | `idem_key` unique plus a locked balance check. | `store/withdrawals.go` |
| G5 | Every balance reconciles from ledger entries. | No balance column. Balance is `SUM(amount_cents)`. | `store/ledger.go` |

## Order states

```mermaid
stateDiagram-v2
    [*] --> pending_payment: place order, stock reserved
    pending_payment --> delivered: payment_succeeded
    pending_payment --> expired: hold lapsed, or payment_failed
    expired --> delivered: late payment, stock re-claimed
    expired --> unfulfillable: late payment, stock gone (paid and refunded)
    delivered --> refunded: refunded
```

- `paid` is declared in the schema but no code path reaches it. Remove it or use it.
- `delivered` is the settled state. `settles_at` is stamped when the order enters it.
- `refunded`, `unfulfillable` and `expired` are terminal, except that `expired` can still move to `delivered` or `unfulfillable` when a late payment arrives.

## Withdrawal states

```mermaid
stateDiagram-v2
    [*] --> requested
    requested --> paid: admin approves, ledger entry posted
    requested --> rejected: admin rejects
```

`approved` is declared in the schema but unused. A decision cannot be reversed. Repeating the same decision is a no-op, and a contradicting one is refused with 409.

## Where the money sits

| Account | Owner | Meaning |
| --- | --- | --- |
| `buyer_cash` | platform | Clearing account for money held at the payment provider. Goes negative as payments arrive. |
| `seller_pending` | seller | Earned, inside the 7-day window. Not withdrawable. |
| `seller_withdrawable` | seller | Matured. Can be requested. May go negative after a post-withdrawal refund. |
| `referrer_withdrawable` | referrer | Referrer commission. |
| `platform_revenue` | platform | Platform fee. |
| `platform_cash` | platform | Today the counterpart of paid withdrawals. See [money-and-ledger.md](standards/money-and-ledger.md) for the target meaning. |

## Glossary

- **Hold / reservation:** stock attached to an unpaid order for up to 15 minutes.
- **Sweep:** a background job that scans indexed columns for due work. It never relies on an in-memory timer.
- **Parked event:** a callback that failed too many times and is set aside with its error for an operator.
- **Settlement:** moving seller money from `seller_pending` to `seller_withdrawable` once `settles_at` has passed.
- **Clawback:** reversing a seller's share after a refund.
- **BPS:** basis points. 10000 BPS is 100%.
