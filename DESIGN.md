# Design — Problem B

## Architecture

```
   browser                                         ┌──────────────┐
  ┌─────────┐   /api (same-origin proxy)           │   mockpay    │
  │  React  │ ───────────────┐                     │  (Go, :8081) │
  │  :5173  │                │                     └──────┬───────┘
  └─────────┘                ▼                      charge│ ▲ callback
                      ┌─────────────┐                     │ │ (duplicated,
                      │     api     │◀────────────────────┘ │  delayed,
                      │ (Go, :8080) │───────────────────────┘  out of order)
                      │             │
                      │  HTTP       │
                      │  ─────────  │   3 sweeps, all idempotent:
                      │  workers ──────▶ event applier   (200ms)
                      │             │   hold expiry      (1s)
                      │             │   settlement       (2s)
                      └──────┬──────┘
                             │ SQL
                      ┌──────▼──────┐
                      │ PostgreSQL  │   single source of truth
                      │    :5433    │   (no cache, no queue)
                      └─────────────┘
```

**There is no Redis and no message broker, on purpose.** Every guarantee in this
problem is a transactional guarantee, and Postgres already provides the
primitives: row locks, `SKIP LOCKED`, serialisable isolation, durable commit.
Adding a cache or a queue would put part of the money state outside the
transaction that commits it, which is precisely what the guarantees forbid: a
balance must reconcile from the ledger entries, and a duplicated callback must
be rejected by the same commit that records it. The point at which I would
add a broker is when callback volume stops fitting in a 200 ms poll, and the
first step would be `LISTEN/NOTIFY` for latency with the sweep still underneath
as the recovery path, not instead of it.

## Data model

```
users ──┬─< products ──< inventory_items          (one row per sellable unit)
        │       │                 │
        │       └──< orders ──────┘               (orders.id referenced by reserved units)
        │              │
        │              ├──< payment_events        (event_id PK = idempotent ingest)
        │              └──< ledger_txns ──< ledger_entries
        │                        │                 (entries of one txn sum to 0)
        └──< accounts ───────────┘
        └──< withdrawals                          (idem_key UNIQUE)
```

Key choices:

- **Money is `BIGINT` cents.** No float anywhere. A float cannot hold 0.01
  exactly, so repeated splitting drifts and the books stop balancing.
- **Split percentages are basis points (`INT`)**, so the configuration is exact too.
- **No cached balance column.** A balance is `SUM(amount_cents)` over an indexed
  set of entries. A cache would be a second source of truth that can silently
  drift from the ledger; the brief asks for reconciliation *from the entries*.
  If summing ever became slow the fix is a periodic snapshot row, not a mutable
  running total.
- **Partial index `inventory_available`** on `(product_id, id) WHERE state =
  'available'` — the stock claim reads only live rows, so sold-out history does
  not slow down a flash sale.

## How each guarantee is met

| Guarantee | Mechanism |
|---|---|
| No overselling; a key is never sold twice | `UPDATE … WHERE id IN (SELECT … FOR UPDATE SKIP LOCKED LIMIT n)` — the claim and the count are **one statement**, so there is no check-then-act window. All-or-nothing: a short claim rolls the whole order back. |
| Duplicate / out-of-order / late callbacks | `payment_events.event_id` is the PK, so a duplicate is a no-op insert. Ordering is handled by **guarded transitions** (`WHERE state = <exact expected state>`), never by arrival order, so a stale failure cannot un-pay a paid order. |
| Splits add up to the cent | Platform and referrer legs floor; the seller takes the remainder. The sum equals the gross **by construction**, and `PostTxn` refuses any transaction whose entries do not sum to zero. |
| A balance is never withdrawn twice | Two independent mechanisms: `idem_key UNIQUE` (a retry returns the *same* withdrawal) **and** a balance check inside the transaction with the account row locked (a *different* request for the same money is refused). Either alone has a hole — the first lets two distinct requests each drain the balance, the second lets a retry create a second request. |
| Balances reconcile from the ledger | There is nothing else to reconcile *against*: balances are only ever computed from entries. `UnbalancedTxns()` asserts the invariant and the whole ledger sums to zero. |
| Crash consistency | All three background jobs are **sweeps over indexed columns**, not in-memory timers. A timer dies with its process and strands the stock forever; a sweep recovers by itself on restart. Every sweep is idempotent via `idem_key`. |
| A bad callback cannot stop the rest | Events carry an attempt count. After five failures the event is **parked** with its error rather than retried forever — otherwise one unapplicable callback blocks every later one, because the sweep takes the oldest first. |

## Trade-offs I made knowingly

- **Polling, not `LISTEN/NOTIFY`.** A notification is lost if nobody is
  listening at that instant, so a notify-only design silently strands events
  across a restart. Polling a partial index is cheap and self-healing. Latency
  cost: up to 200 ms.
- **`READ COMMITTED` + explicit locks, not `SERIALIZABLE` everywhere.**
  `SKIP LOCKED` is the right tool for a work queue and does not compose with
  serialisable retries. Transactions that need it get retried centrally in
  `InTx` on SQLSTATE 40001/40P01.
- **Authentication left as a stub.** Spending the time on a JWT would have
  bought nothing the brief grades; authorisation, which it does grade, is real
  and enforced in SQL.
- **One reservation path for all product kinds.** Treating datasets as unlimited
  would mean a second code path where overselling could occur.

## The two questions

### The order expired and its inventory was released, and only then does a payment-success callback arrive. What do you do?

The buyer's money has already left their account, so doing nothing is never an
option, and silently keeping it is worse.

The system **tries to take the stock back first**, in the same transaction, with
the same `SKIP LOCKED` claim used for a normal purchase. If the units are still
available the order is simply fulfilled late and settles normally — this is the
common case, because a hold lapsing by a few seconds does not mean someone else
bought the item.

If the stock is genuinely gone, the order moves to `unfulfillable` and the
system records **two** ledger transactions: the payment in, and an immediate
automatic refund out. The buyer is made whole without a human in the loop.

Recording both legs rather than "never booking the payment" matters: the money
really did arrive and really did leave, the provider's records will show both,
and a reconciliation against the provider must be able to find them. A silent
reversal would make our books disagree with theirs.

What I did *not* do: hold the payment and alert an operator. That is defensible
for high-value goods, but for a licence key the refund is cheap and certain, and
anything requiring a human is a queue that grows during exactly the incident
that created it.

### A seller has already withdrawn their money, and then the buyer gets a refund. Who bears the cost, and how is it recorded?

**The platform bears it immediately; the seller owes it back.**

The refund takes the seller's share from whichever account still holds it,
preferring `seller_pending` (not yet matured, so cleanly ours to reverse) over
`seller_withdrawable`. When the money is already gone, the withdrawable balance
is allowed to **go negative**.

That negative number is the honest representation. It is a real debt: the
platform has paid the buyer out of its own cash and is owed by the seller.
Future earnings net against it automatically, because the next sale credits the
same account. The seller's dashboard shows the negative balance with the reason,
and a withdrawal request against a negative balance is refused by the same
balance check that governs every other withdrawal — no special case.

The alternative — refusing to let the balance go negative and parking the
shortfall in a platform account — hides the exposure. You then cannot answer
"how much do sellers owe us?" without a separate reconciliation, and the
seller's own statement stops matching reality.

Verified by `TestRefundAfterWithdrawalRecordsDebt`, which asserts the balance
lands at exactly `-8000` and that the ledger still sums to zero.
