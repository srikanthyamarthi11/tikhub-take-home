# AI_NOTES.md

## Tools and what they were used for

| Tool | Used for | Not used for |
| --- | --- | --- |
| **AI coding assistant(s)** | Producing initial drafts of Go handlers, SQL queries, React components and TypeScript types; suggesting test cases; helping investigate errors; and drafting documentation. | Making unreviewed decisions about the architecture, ledger rules, revenue-split logic or the answers in `DESIGN.md`. |

I provided the project requirements and architectural direction, including the PostgreSQL-based design, double-entry ledger approach, integer-cent monetary representation, revenue-split rules and background sweep workflows. I reviewed the generated code and made changes where its behaviour did not meet those requirements.

AI-assisted drafts were used across the backend, mock payment service, verification tooling and frontend. The final implementation was reviewed and tested rather than accepted solely on the basis of generated output.

## Where AI got it wrong

The following are examples of unsuitable AI-generated approaches that were identified and corrected during implementation and testing.

### 1. One bad callback stopped every payment

- **What the AI wrote:** An event sweep that takes the oldest unprocessed callback and retries it until it succeeds.
- **Why it was wrong:** A callback that can never be applied, such as one with an incorrect amount or an unknown order, could be retried indefinitely. Later callbacks would remain blocked behind it.
- **How I noticed:** While testing callback processing, I checked the behaviour when an invalid event was followed by a valid payment event. The invalid event prevented the later event from being processed.
- **Fix:** Added an attempt counter. After five failures, the event is parked with its error and processing moves on. See `TestBadEventDoesNotStallTheQueue` and `TestPoisonEventIsParked`.

### 2. Platform accounts multiplied on every posting

- **What the AI wrote:** A `UNIQUE (owner_id, purpose)` constraint with `ON CONFLICT` to find or create an account.
- **Why it was wrong:** PostgreSQL treats `NULL` values as distinct in a standard unique constraint. Since platform accounts have a `NULL` owner, the expected conflict did not occur and duplicate platform accounts could be inserted.
- **How I noticed:** I checked the platform-account records and the resulting ledger-account behaviour while testing repeated postings.
- **Fix:** Migration `0002_harden_money.sql` consolidates duplicates and uses `UNIQUE NULLS NOT DISTINCT`. See `TestPlatformAccountIsSingleton`.

### 3. A refund took money from the wrong order

- **What the AI wrote:** A clawback that compared the seller's total pending balance against the refund amount.
- **Why it was wrong:** If a seller had pending funds from other orders, the refund could be deducted from those funds instead of being attributed to the refunded order. That could leave the refunded order's matured amount incorrectly withdrawable.
- **How I noticed:** I reviewed and tested refund handling where the seller had funds from multiple orders in different settlement states, then checked which order's funds were affected.
- **Fix:** The clawback now checks whether the specific refunded order has matured. See `TestRefundTakesFromTheOrdersOwnBucket`.

### 4. The test suite wiped the demo data

- **What the AI wrote:** Integration tests that truncated every table while pointed at the application's database.
- **Why it was wrong:** Running the tests could silently erase the application's demo data.
- **How I noticed:** I reviewed the test database configuration and identified that the tests could target the same database used by the application.
- **Fix:** Tests use a separate database and refuse to start unless its URL contains `_test`.

## What I did to check AI output

- Ran `go run ./cmd/verify`, which exercises the HTTP API and checks the required guarantees.
- Ran the 21 integration and unit tests against a separate test database.
- Added regression tests for the identified bugs and checked that the tests detected the faulty behaviour before relying on the fixes.
- Exercised the buyer, seller and admin flows in the frontend.

**Not verified:** `docker compose up` has not yet been tested end to end on another machine. See `SOLUTION.md` for this remaining limitation.

## Scope and responsibility

AI tools accelerated implementation, but I remained responsible for defining the requirements and architecture, reviewing generated code, investigating incorrect behaviour, deciding on fixes and validating the final result. In particular, I treated payment callbacks, inventory allocation, refunds, settlement and withdrawals as correctness-critical workflows that needed database-level safeguards and tests.

The purpose of using AI was to speed up implementation within the assignment time limit, not to replace engineering review or verification.
