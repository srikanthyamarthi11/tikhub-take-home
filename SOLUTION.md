# Problem B — Digital goods marketplace and seller settlement

## How to run

### With Docker (intended path)

```
docker compose up --build
```

That migrates the schema, seeds demo data and starts four services:

| Service | URL | What it is |
|---|---|---|
| web | http://localhost:5173 | React + TypeScript UI |
| api | http://localhost:8080 | Go API and background workers |
| mockpay | http://localhost:8081 | the deliberately badly-behaved payment provider |
| db | localhost:5433 | PostgreSQL 16 |

> **Honest caveat:** the Docker path is **not verified**. The machine this was
> built on could not run Docker Desktop (its Linux VM would not stay up on 7 GB
> of RAM), so `docker compose up` has never been executed end to end here. The
> compose file, both Dockerfiles and the nginx config are written and reviewed
> but untested. Everything below under "Without Docker" *is* verified, and that
> is how every result quoted in this repository was produced.
>
> Those no-Docker instructions were then followed from a clean install on a
> second Windows 11 machine, and the stack came up there. Three mistakes in
> them surfaced only on that machine and are fixed here: `&&` is a parse error
> in Windows PowerShell 5.1, the PostgreSQL installer does not put `psql` on
> `PATH`, and the default `DATABASE_URL` points at 5433 while a standard
> install listens on 5432.

### Without Docker (the verified path)

Everything below is written for a machine with nothing installed yet.

**1. Install the three dependencies.**

| | Version | Windows | macOS |
|---|---|---|---|
| Go | 1.27+ | `winget install GoLang.Go` | `brew install go` |
| Node | 22+ | `winget install OpenJS.NodeJS.LTS` | `brew install node` |
| PostgreSQL | 16+ | `winget install PostgreSQL.PostgreSQL.16` | `brew install postgresql@16` |

Close and reopen the terminal afterwards so `PATH` picks them up, then check.
Windows PowerShell 5.1 has no `&&`, so separate the commands with `;` there:

```
go version; node --version; psql --version     # PowerShell
go version && node --version && psql --version # bash / zsh
```

On Windows the PostgreSQL installer does **not** put `psql` on `PATH`, so that
last one fails even though the server is installed and running. Add it:

```
$env:PATH = "C:\Program Files\PostgreSQL\16\bin;" + $env:PATH
```

To keep it across sessions, set it once in the user environment:

```
[Environment]::SetEnvironmentVariable("PATH", "C:\Program Files\PostgreSQL\16\bin;" + [Environment]::GetEnvironmentVariable("PATH","User"), "User")
```

**2. Create the database.** A fresh install listens on **5432**; the Docker
setup maps the container to **5433**. Use whichever your server is actually on
and keep it the same in step 3 — that mismatch is the most common way to get
`connection refused` here.

```
psql -U postgres -p 5432 -c "CREATE USER marketplace WITH PASSWORD 'marketplace' CREATEDB;"
psql -U postgres -p 5432 -c "CREATE DATABASE marketplace OWNER marketplace;"
```

**3. Set the environment.** `SECRET_ENC_KEY` must be exactly 32 bytes; the
process refuses to start otherwise. `SETTLEMENT_DELAY` is 7 days in production
— shorten it or you will not see settlement happen while you watch.

macOS / Linux:

```
export DATABASE_URL='postgres://marketplace:marketplace@127.0.0.1:5432/marketplace?sslmode=disable'
export SECRET_ENC_KEY='demo-only-32-byte-key-change-me!'
export SETTLEMENT_DELAY='5s'
```

Windows PowerShell:

```
$env:DATABASE_URL   = "postgres://marketplace:marketplace@127.0.0.1:5432/marketplace?sslmode=disable"
$env:SECRET_ENC_KEY = "demo-only-32-byte-key-change-me!"
$env:SETTLEMENT_DELAY = "5s"
```

**4. Create the schema and demo data.** Both are idempotent; re-running adds
nothing.

```
go run ./cmd/migrate -dir db/migrations
go run ./cmd/seed
```

The seeder prints the demo accounts and their ids.

**5. Start three processes, each in its own terminal.** Each one runs in the
foreground and holds its terminal — that is correct, do not stop it. The two Go
processes need the environment from step 3 **in their own terminal**; variables
do not carry across windows, and the API exits immediately without
`SECRET_ENC_KEY`.

*Terminal A — the API, on :8080.* Paste step 3's line first, then:

```
cd ~/tikhub-take-home
go run ./cmd/api
```

It should sit there logging. If it returns to a prompt, read the error: a
missing `SECRET_ENC_KEY` or a `DATABASE_URL` on the wrong port are the two
usual causes. Do not go on until it stays up.

*Terminal B — the payment provider, on :8081.* Paste step 3's line first, then:

```
cd ~/tikhub-take-home
go run ./cmd/mockpay
```

*Terminal C — the web UI, on :5173.* No environment needed here:

```
cd ~/tikhub-take-home/web
npm install     # first time only
npm run dev
```

Then open **http://localhost:5173**.

If the page loads but shows *"request failed (500) — is the API running on
:8080?"*, the UI is fine and the API is not: the dev server reports an
unreachable API that way. Check terminal A, and confirm with:

```
curl http://localhost:8080/healthz      # expect {"status":"ok"}
```

On Windows the three PowerShell scripts in `scripts/` do steps 3–5 for you:
`scripts\reset-demo.ps1`, `scripts\dev-api.ps1`, `scripts\dev-mockpay.ps1`.
If Go or psql are not on `PATH`, create `scripts\local.ps1` to add them — it is
gitignored.

### Walking through it

Buying and paying are **two separate steps**, as they are in a real checkout:
the browser goes to the payment provider, and the server only learns the outcome
from the callback that comes back. So after **Buy** you must click **Pay**.

1. As `dave@buyer.test`, click **Buy**. Stock drops immediately — it is held,
   not sold.
2. Click **Pay** on that order. It becomes `delivered` on its own once the
   callback arrives; **Reveal keys** shows the decrypted licence key.
3. Switch to the seller who owns that product. Their share appears under
   *Pending settlement*, then moves to *Available to withdraw*. Click
   **Withdraw**.
4. Switch to `admin@demo.test` to **Approve** or **Reject** it. A decision
   cannot be reversed; trying returns 409.

An order that is never paid releases its stock after `RESERVATION_TTL`
(15 minutes by default).

## Verification

```
go run ./cmd/verify
```

Checks each **Must guarantee** against the running system and prints one line
per guarantee. It drives the real HTTP API for the concurrency check rather than
calling functions in-process, because only the former proves the deployed
service is safe. It is repeatable: each check builds the data it needs, and the
synthetic catalogue entries are retired at the end.

Last run on the build machine:

```
[PASS] No overselling; one key never sold twice      150 buyers raced for 30 units: 30 orders accepted, 0 units double-sold
[PASS] Duplicate/out-of-order callbacks charge once  8 duplicates + 1 stale failure: 1 event row, 1 ledger posting
[PASS] Split adds up to the cent, every order        3 settled orders checked, 0 mismatched
[PASS] Same balance cannot be withdrawn twice        replay returned the same id; second claim 409
[PASS] Every balance reconciles from the ledger      9 txns / 26 entries: 0 unbalanced, ledger total 0
[PASS] A bad callback cannot stall the queue         bad event parked; the order behind it delivered
all 6 checks passed
```

Unit and integration tests (21 tests):

```
make testdb        # creates marketplace_test and migrates it
make test          # or: TEST_DATABASE_URL=... go test ./... -count=1
```

The integration tests truncate every table, so they run against a **separate**
database and refuse to start unless the URL contains `_test`. An earlier version
shared the app's database and silently wiped the demo data.

## Demo accounts

Authentication is a stub: send the user id in an `X-User-Id` header. The UI has
a picker in the top-right that switches identity.

| Email | Role |
|---|---|
| dave@buyer.test, erin@buyer.test, frank@buyer.test | buyer |
| alice@seller.test, bob@seller.test, carol@seller.test | seller |
| admin@demo.test, ops@demo.test | admin |

Ids are assigned by the database and change between seeds, so nothing hardcodes
them: the UI reads `GET /api/demo/users`, and `go run ./cmd/seed` prints them.

## Walkthrough of the main flow

1. As a buyer, click **Buy 1**. Stock is reserved immediately and held 15 minutes.
2. The order appears under *My orders* as `pending_payment` with a **Pay** button.
   Paying is a separate step on purpose: in a real checkout the buyer goes to the
   payment provider, which is why the browser calls mockpay and not our own API.
3. mockpay answers immediately, then calls our server back after a random delay,
   duplicating ~40% of callbacks and failing ~10%.
4. The order becomes `delivered` on its own; **Reveal keys** shows the decrypted
   licence keys.
5. Switch to the seller: the sale appears under *Pending settlement*.
6. After the settlement period it moves to *Withdrawable now*; request a withdrawal.
7. Switch to **admin@demo.test**: the request is in the approval queue. Approve
   or reject it there. Deciding the same request twice is refused with 409.

To watch settlement without waiting 7 days, start the API with
`SETTLEMENT_DELAY=5s`.

## Assumptions

- **All product kinds are discrete units.** Datasets and credit packs are
  modelled as inventory rows like licence keys, seeded with ample stock. One
  reservation path means one place where overselling could occur, instead of two.
- **A referrer is paid like a seller** and shares the `users` table.
- **Refund amounts equal the original order amount.** Partial refunds are not
  implemented; the split maths would be identical but the clawback policy needs
  a product decision that was not in scope.
- **The buyer's external money is one `buyer_cash` account**, not a per-buyer
  one. Buyers do not hold a balance in this system, so per-buyer accounts would
  add rows without adding an answerable question.
- **Rounding dust goes to the seller** (platform and referrer legs floor).
- **`settles_at` is stamped at delivery**, not recomputed later, so changing the
  configured delay does not retroactively move money that already matured.

## Defects found and fixed during the build

Five bugs in my own code, all found by the tests, the verification script or
clicking through the UI — not by reading. Each has a regression test, and for
each I checked the test fails against the old code before trusting it.

1. **One bad callback stalled every payment.** The sweep takes the oldest
   unprocessed event first, and an event that can never apply (wrong amount,
   unknown order) was retried forever — so every later callback queued behind it
   was never applied. Fixed with an attempt counter: after five failures the
   event is parked with its error for an operator, and the queue moves on.
   `TestBadEventDoesNotStallTheQueue`, `TestPoisonEventIsParked`.
2. **Platform accounts multiplied without bound.** `UNIQUE (owner_id, purpose)`
   does not constrain rows where `owner_id IS NULL`, because Postgres treats
   NULLs as distinct — so `ON CONFLICT` never fired and every posting inserted a
   new platform account. Fixed with `UNIQUE NULLS NOT DISTINCT`.
   `TestPlatformAccountIsSingleton`.
3. **A refund could raid the wrong money.** The clawback compared the seller's
   *total* pending balance against the refund, so a seller with other unmatured
   sales had the refund taken from those, leaving the refunded order's matured
   money still withdrawable. Now keyed on whether that specific order matured.
   `TestRefundTakesFromTheOrdersOwnBucket`.
4. **An admin could be told a decision happened when it had not.** Deciding an
   already-decided withdrawal returned `200 {"ok":true}`. The money was safe —
   the guard stopped a second payout — but the API reported a change it had not
   made, so the UI would say "rejected" over a withdrawal that stayed paid.
   Now a repeat of the *same* decision is idempotent and a *contradicting* one
   is refused with 409. `TestDecisionCannotBeContradicted`.
5. **The seeder was not idempotent.** It claimed to be, but `products` had no
   unique key to conflict on, so re-running duplicated the catalogue. Fixed with
   `UNIQUE (title)`.

## Known gaps and what is unfinished

- **Docker is unverified**, as above. This is the biggest open risk.
- **Authentication is a header, not a token.** Authorisation is real: every
  query is scoped by owner in SQL, so changing the header cannot read another
  user's data — but anyone can claim to be anyone.
- **The payment callback endpoint is unauthenticated.** A real provider sends an
  HMAC signature and it would be verified before the row is written. The
  browser also chooses the charge amount, because it calls the provider
  directly; a server-side `POST /api/orders/{id}/checkout` would take that
  choice away from it. This is the most serious gap in the build.
- **A refund that arrives before its payment is dropped.** `applyEvent` returns
  early for a `refunded` event on an order still in `pending_payment`, and the
  caller then marks the event processed. A later success delivers the order and
  the refund never happens. An event whose precondition has not occurred *yet*
  must be deferred, not discarded — that distinction is missing.
- **Approving a withdrawal does not re-check the balance.** The balance is
  checked when the request is made; if a refund claws money back before an
  admin approves, the payout still goes through and the seller's balance goes
  negative. `refundOrder` and `MatureSettlements` would also need to take the
  same account lock for the check to mean anything.
- **A duplicate licence key can be loaded twice.** Unit rows are unique, but
  nothing constrains the key text, so the same key could reach two buyers. A
  `UNIQUE (product_id, secret_hash)` over a keyed hash would close it.
- **The verification script does not test crash recovery.** The design is
  sweep-based specifically so that killing the process is survivable, and the
  expiry/settlement sweeps are covered by tests, but there is no automated
  kill-and-restart check. This is the weakest part of the verification.
- **No pagination.** Lists are capped at 50–100 rows. The brief asks for
  pagination in Problem A, not B, so this was left out deliberately.
- **Parked callbacks have no replay UI.** They are queryable and carry their
  error, but un-parking one is a manual `UPDATE`.
- **Load was tested at 150–200 concurrent buyers**, not thousands.

## Engineering docs

`docs/` holds the working documentation for the system:

| File | What it is |
| --- | --- |
| [docs/overview.md](docs/overview.md) | The product, the five guarantees, and the state machines. Read first. |
| [docs/architecture.md](docs/architecture.md) | How it is put together, the decisions, and when to revisit them. |
| [docs/standards/](docs/standards/) | The rules for changing money, concurrency, the API and the tests. |

These separate what the code **does today** from what it **should do**, and say
so explicitly where the two differ. The gaps listed above are the same ones the
standards name as targets; they are written down rather than discovered later.

## Screen recording

<!-- TODO: paste the Loom / YouTube unlisted / Drive link here before submitting -->
