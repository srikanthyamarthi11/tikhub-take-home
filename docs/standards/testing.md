# Testing

What a test must prove here. The brief ranks correctness first, so the tests exist to catch money and concurrency bugs, not to raise a coverage number.

## Layers

| Layer | Where | Proves |
| --- | --- | --- |
| Unit | `internal/money`, `internal/domain` | Pure rules: the split sums to the gross, sealed secrets round-trip and reject tampering. |
| Integration | `internal/store/*_test.go` | A real Postgres, real transactions, real locks. This is where guarantees are proven. |
| End to end | `cmd/verify` | The running system over HTTP, one line per guarantee. |

## Rules

- **Do:** run store tests against a real PostgreSQL. A mock cannot show a lock, a deadlock or `SKIP LOCKED`.
- **Do:** use a separate database. The tests truncate every table, so they refuse to start unless `TEST_DATABASE_URL` contains `_test`.
- **Do:** write a failing test first for every bug. Check that it fails against the old code before trusting it.
- **Do:** name a test for the behavior (`TestRefundTakesFromTheOrdersOwnBucket`), not for the function.
- **Do:** assert money by checking the ledger, not just the order state. Every money test checks `UnbalancedTxns` is empty and the expected balances.
- **Do:** make concurrency tests start their goroutines together and assert on counts, not on timing.
- **Don't:** use `time.Sleep` to wait for a worker. Call the sweep function directly, or poll with a deadline.
- **Don't:** weaken a test to make it pass. If a test and the code disagree, decide which is right.

## What must be covered

Each guarantee needs at least one test that would fail if its mechanism were removed.

| Guarantee | Cases |
| --- | --- |
| G1 No overselling | Many buyers for few units. A short claim rolls back and leaves no reserved units. A duplicate key text cannot be loaded twice. One buyer cannot hold more than the cap. |
| G2 Callbacks | Duplicate event. Failure after success. **Refund before payment.** **Second payment for a paid order.** Wrong amount. Late success with stock available, and with stock gone. A transient error retries without parking. A permanent error parks after the limit and does not block later events. |
| G3 Split | Many amounts and percentages, including amounts that do not divide evenly. A refund reverses exactly what was posted, even after a product's percentages change. |
| G4 Withdrawals | Same key twice. Two different requests for the same money. **Request, then refund, then approve.** Approving twice. Contradicting a decision. |
| G5 Reconciliation | After any sequence above, every txn sums to zero and every balance equals the sum of its entries. |

Cases in bold are not tested today.

## Restart and recovery

- **Do:** test that a hold which expired while the process was down is released on the next sweep.
- **Do:** test that a settlement that came due while the process was down matures on the next sweep.
- **Do:** add one check to `cmd/verify` that kills the API mid-run, restarts it and confirms the books reconcile within a minute. This is the weakest part of the current verification.

## HTTP

- **Do:** test at least one money endpoint over HTTP with `httptest`, including the signed callback, the role check and the error mapping.
- **Do:** test that a missing or wrong signature on the callback writes nothing.

## `cmd/verify`

- **Do:** print one line per guarantee, with the evidence (counts, ids), and exit non-zero on any failure.
- **Do:** make it repeatable. Each check builds its own data and retires it.
- **Don't:** call store functions from it. It drives the HTTP API, because only that proves the deployed service is safe.

## Before you open a change

1. Does every bug fix come with a test that failed first?
2. Does each money test check the ledger and `UnbalancedTxns`?
3. Does a new state, event or endpoint have a test for the duplicate and out-of-order case?
4. Do the tests pass from a clean test database with `make test`?
