# Concurrency and idempotency

How state changes stay correct under concurrent buyers, duplicate callbacks and process restarts. Guarantees G1 and G2 in [overview.md](../overview.md) depend on every rule here.

## Transactions

- **Do:** run every multi-statement change through `db.InTx`. It retries serialization failures (40001) and deadlocks (40P01).
- **Do:** keep a transaction short. No network call, no sleep and no provider request inside one.
- **Do:** take locks in one order everywhere: order row, then inventory rows, then account rows. A different order in one path is a deadlock waiting for load.
- **Don't:** read a value, decide in Go, then write it. Put the condition in the statement (`WHERE state = 'pending_payment'`) or hold a row lock from the read.
- **Don't:** swallow an error from a statement inside a transaction. A failed statement aborts the transaction in Postgres.

## Claiming stock

- **Do:** claim and count in one `UPDATE ... WHERE id IN (SELECT ... FOR UPDATE SKIP LOCKED LIMIT n) RETURNING id`.
- **Do:** compare the claimed count to the requested count and roll back on a shortfall. A partial claim strands stock.
- **Don't:** check availability with a `SELECT count(*)` and then claim. `AvailableStock` is for display and is stale when it returns.
- **Do:** make a duplicate secret impossible at the schema level, with `UNIQUE (product_id, secret_hash)` over a keyed hash of the plaintext. Unique rows are not unique keys.

## Time

- **Do:** take the current time from the database (`now()`, `now() + $1::interval`) for any value another statement compares against `now()`. A hold stamped by the API clock and swept by the database clock drifts by the skew between them.
- **Don't:** derive a money deadline from a timestamp the caller supplied. `settles_at` comes from when we recorded the payment, not from the provider's `occurred_at`.

## State transitions

- **Do:** write each transition as a guarded update: `UPDATE ... SET state = <next> WHERE id = $1 AND state = <exact expected>`. Check `RowsAffected`.
- **Do:** keep one table of allowed transitions, as typed constants, and use it in the handlers and the tests. Transitions are drawn in [overview.md](../overview.md).
- **Don't:** order events by arrival. Ordering comes from the state the order is in when the event is applied.
- **Don't:** write a state name as a string literal in more than one place. Use a typed constant (`OrderState`, `EventKind`, `WithdrawalState`).
- **Do:** treat an event that cannot apply *yet* differently from one that can *never* apply. See "Callbacks" below.

## Callbacks

- **Do:** record a callback first and apply it later. The handler's only job is an `INSERT ... ON CONFLICT (event_id) DO NOTHING` and a 202.
- **Do:** apply an event in one transaction that locks the event row, locks the order row, changes state, posts to the ledger and marks the event processed.
- **Do:** check an event's amount against the order's amount for every kind, including `refunded`.
- **Do:** book money that really moved, even when we cannot honor the order. A payment for an expired, unfulfillable or already-paid order is posted and then refunded, using the same two-leg pattern as `handleLateSuccess`. Do not drop it.
- **Do:** make a second `payment_succeeded` for an already-paid order visible: book it and refund it, or flag it for review. Ignoring it loses the buyer's money.
- **Don't:** mark an event processed when it did nothing because its precondition has not happened yet. A `refunded` event for an order still in `pending_payment` must be deferred, not discarded.

### Retry and parking

- **Do:** classify failures. A transient failure (connection loss, deadlock, timeout) is retried with a delay and does not count against the event.
- **Do:** count only permanent failures (unknown order, amount mismatch, impossible state) and park the event after `maxEventAttempts`.
- **Do:** give an event a `next_attempt_at` so a retry waits. A tight loop that re-picks the same failing row burns every attempt in milliseconds.
- **Do:** stop a sweep pass on its first error and return it.
- **Don't:** discard the error from `recordEventFailure`. A lost failure record means an event that retries forever.
- **Do:** give parked events a way back: an admin action that clears `failed_at` and resets `attempts`.

## Sweeps

- **Do:** write every background job as a query over an indexed column that finds due rows, claims one with `SKIP LOCKED`, and acts on it in its own transaction.
- **Do:** make every sweep idempotent through a key (`mature:<order_id>`) or a guarded transition.
- **Don't:** schedule work with an in-memory timer. A timer dies with the process.
- **Do:** add a partial index for each sweep's `WHERE`. Check `ledger_txns (order_id, kind)`, `inventory_items (order_id)` and `payment_events (order_id)` before adding a sweep that reads them.
- **Do:** exit cleanly on shutdown. The context cancels the workers, and the server finishes in-flight requests first.

## Idempotency keys

| Operation | Key | Made by |
| --- | --- | --- |
| Payment callback | `event_id` | the provider |
| Ledger posting | `idem_key` on `ledger_txns` | the code, from the source event or entity |
| Withdrawal request | `idem_key` on `withdrawals` | the client, once per user action |

- **Do:** return the original result for a replay, not an error.
- **Do:** treat a unique violation on an idempotency key as success after re-reading the row.
- **Don't:** generate a new key on each retry. Create it when the user acts, and reuse it until the request succeeds.

## Holds

- **Do:** cap how much one buyer can hold at once, per product. Without a cap, one account locks a flash sale for the whole hold window.
- **Do:** release a hold on `payment_failed` only while the order is still `pending_payment`.

## Before you change a state or a sweep

1. Is the transition guarded on the exact expected state, with `RowsAffected` checked?
2. Can the same event arrive twice, late or before its cause, and still leave the right result?
3. Does a retry of this code path post to the ledger at most once?
4. Is the lock order the same as every other path?
5. Does a transient failure retry without consuming an attempt?
6. Does a sweep's query have a partial index, and does a restart pick the work back up?
