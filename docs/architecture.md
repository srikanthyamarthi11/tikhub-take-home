# Architecture

How the system is put together and why. The guarantees it protects are in [overview.md](overview.md).

## Runtime view

```mermaid
flowchart TB
    web[React + TypeScript UI]
    proxy[nginx / Vite proxy]
    api[api: HTTP handlers]
    workers[api: 3 sweep workers]
    mockpay[mockpay: payment provider]
    db[(PostgreSQL 16)]

    web --> proxy
    proxy -->|/api| api
    api -->|server-side checkout| mockpay
    mockpay -->|callback: duplicated, delayed, out of order| api
    api --> db
    workers --> db
```

Target flow: the API starts the charge on the provider, using the amount it read from the order. Today the browser calls mockpay directly with an amount it chooses. Fixing that is the first item in [standards/api-and-errors.md](standards/api-and-errors.md).

## Components

| Component | Does | Does not |
| --- | --- | --- |
| `cmd/api` | Serves HTTP. Runs the event, expiry and settlement workers in the same process. | Hold any state in memory that the database does not also hold. |
| `cmd/mockpay` | Plays a badly-behaved provider: duplicates, delays and fails callbacks. | Know anything about orders beyond the id and amount it is given. |
| `cmd/migrate`, `cmd/seed` | Create the schema and demo data. Both are idempotent. | Run on a schedule. |
| `cmd/verify` | Checks each guarantee against the running system over HTTP. | Call store functions in-process. |
| PostgreSQL | The only source of truth for orders, stock and money. | Hold derived balances. |

## Code layout

```
cmd/            entry points only; no business logic
internal/
  config/       environment loading and validation
  money/        pure integer arithmetic; no I/O
  domain/       types, constants and rules that have no I/O (secrets, states)
  store/        all SQL and every transaction
  httpapi/      routing, auth, validation, error mapping
db/migrations/  numbered, forward-only SQL
web/src/        UI; one view per role
docs/           this folder
```

**Dependencies point inward.** `httpapi` depends on `store`. `store` depends on `money` and `domain`. `money` and `domain` depend on nothing in this repo.

**The target is stricter than the code.** `store` is one package holding the order state machine, ledger posting, split logic and workers. `httpapi` also contains three raw SQL queries. Do not add to either problem. Move SQL out of `httpapi` when you touch it, and split `store` by feature (`orders`, `payments`, `ledger`, `withdrawals`) only when a change needs it.

## Decisions and when to revisit them

| Decision | Why | Revisit when |
| --- | --- | --- |
| No Redis, no queue. | Every guarantee is transactional. Money state outside the transaction that commits it could drift or be lost. | Callback volume no longer fits a 200 ms poll. Add `LISTEN/NOTIFY` for latency and keep the sweep as the recovery path. |
| Sweeps, not timers. | A timer dies with the process and strands stock. A sweep recovers itself. | Never. Add `NOTIFY` on top, not instead. |
| `READ COMMITTED` with explicit row locks. | `SKIP LOCKED` does not compose with serializable retries. | A path needs a read that must not change across statements. Lock the rows it reads. |
| Balance is `SUM(entries)`. | A cached balance is a second truth. | A balance read becomes slow. Add a periodic snapshot row with an `as_of` entry id, never a mutable running total. |
| Callback is recorded, then applied by a worker. | The provider never waits on business logic, and a retry storm is cheap. | Never for the recording step. |
| One reservation path for every product kind. | A second path for "unlimited" goods is a second place to oversell. | A product kind truly has no stock limit. Model it as a product flag, not a missing check. |

## Request flows

**Place an order.** One transaction: insert the order, then claim `quantity` units in one statement. If fewer are claimed, roll back everything and return 409.

**Pay.** The provider answers at once and calls back later. The order stays `pending_payment` until the worker applies the callback.

**Apply a callback.** Insert the event with its `event_id` as the key. A worker later locks the oldest unprocessed event, locks the order, applies a guarded transition, posts the ledger transaction and marks the event processed, all in one transaction.

**Expire.** The sweep takes the oldest `pending_payment` order past its hold, sets `expired` and releases its units.

**Settle.** The sweep takes `delivered` orders past `settles_at`, moves the order's pending amount to withdrawable, and records a `settlement_matured` transaction keyed on the order.

**Withdraw.** Request: lock the seller's withdrawable account, check balance minus open requests, insert the request. Decide: lock the request, then post the ledger entry on approval.

## Scaling limits

- **Workers are replica-safe.** Each sweep claims rows with `SKIP LOCKED`, so several API replicas can run them. The cost is more polling queries against Postgres.
- **The first bottleneck is the hot product's stock claim.** Concurrent buyers contend on the same index range. A pool of 20 connections limits that contention on purpose.
- **The second is balance reads.** `SUM` over an account's entries grows with its history. See the snapshot rule above.
- **The third is the single event queue.** One slow event does not block others thanks to parking, but throughput is bounded by one sweep loop per replica.
