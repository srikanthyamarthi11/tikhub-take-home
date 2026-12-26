# TikHub Full-Stack Engineer Take-Home

Thank you for taking the time to interview with us. Choose **one** of the three problems below and build it in this repository.

## Time and rules

- **Time limit:** you can start any time within **9 days** of receiving the invitation. Once you start, you have **48 hours** from the moment you start this assignment in CodeSubmit. We expect each problem to take about 6–8 hours of focused work, so the 48 hours gives you room to fit it around your schedule. Your submission is whatever is pushed to this repository when the time runs out, or when you submit early.
- **Choosing a problem:** write the letter of the problem you chose (A, B or C) at the top of `SOLUTION.md`.
- **Tech stack:** backend in **Go**, frontend in **React + TypeScript**, primary database **PostgreSQL**. Cache, message queue, analytics database and so on are your choice; explain why in `DESIGN.md`.
- ⚠️ **Warning on AI use:** You may use AI tools, but we can tell the difference between an engineer who uses AI and one who depends on it. We look closely at your commit history, your design choices and your walkthrough video, and we may ask you how your code is structured and why you made certain decisions. If you can't explain why your code works the way it does, the submission will not pass, however polished it looks.
- **If you run short on time:** first make sure the problem's **Must guarantee** items work, then build features and UI. Write anything unfinished in `SOLUTION.md`; don't rush to fill every gap.
- **If something is unclear:** make a reasonable assumption and write it down. If a question blocks you or affects which problem you choose, contact us at lucy@tikhub.io.
- **Data:** all scenarios are fictional. Use mock data. Don't connect to real payment providers or third-party services.

---

## Problem A: API metering and billing gateway

An API marketplace lets buyers call third-party APIs through a single gateway and charges them by plan. Build the gateway, the ledger and the buyer dashboard.

### Features

1. The gateway forwards buyers' API calls and authenticates them with an API key.
2. Support three billing models: pay per call, a fixed number of calls per month, and a fixed number of calls per month that switches to pay per call once used up.
3. A buyer's funds are split into free credits and paid balance. Free credits are used first. Refunds go back to the source they were charged from.
4. Write your own mock upstream service with configurable latency, 4xx/5xx rate and timeouts.
5. The buyer dashboard shows balance, remaining plan quota, a daily usage chart and a call log. The call log supports filters and cursor pagination.

### Must guarantee

- Under high concurrency, balance and plan quota are never over-deducted, and balance never goes negative.
- Calls are not charged when the upstream returns a 4xx or 5xx.
- If the gateway process is killed at any moment, the books are consistent again within 60 seconds of restart, with no pre-authorized amount held forever.
- If cache or queue data is lost, users never lose money and no call goes unbilled.
- At any time, each buyer's balance can be reconciled from the ledger entries.

### Answer in DESIGN.md

- The upstream times out, but the request may have succeeded. Do you charge? Why?
- When a single buyer reaches 5,000 requests per second, where does your design hit a bottleneck first, and how would you change it?

---

## Problem B: Digital goods marketplace and seller settlement

A platform sells software license keys, dataset downloads and credit packs supplied by third-party sellers. Build the full flow: order, payment callback, delivery, revenue split and withdrawal.

### Features

1. Buyers browse products, place orders, pay and receive the product. Each license key can be sold only once.
2. Inventory is reserved when an order is placed and released automatically if it is not paid within 15 minutes.
3. Write your own mock payment service that reports payment and refund results through callbacks.
4. Each order is split between the platform, the seller and a referrer, with configurable percentages. Seller income becomes withdrawable only after a 7-day settlement period.
5. Sellers can request withdrawals, which an admin approves.
6. The seller dashboard shows orders, pending settlement, withdrawable balance and withdrawal history.

### Must guarantee

- No overselling during flash sales, and the same license key is never sent to two buyers.
- Payment and refund callbacks may be duplicated, out of order or late, and order and money outcomes are still correct.
- After each order is settled to the cent, the parties' amounts add up exactly to what the buyer paid.
- The same balance can never be withdrawn twice.
- Every seller's balance can be reconciled from the ledger entries.

### Answer in DESIGN.md

- The order has expired and its inventory was released, and only then does a payment-success callback arrive. What do you do?
- A seller has already withdrawn their money, and then the buyer gets a refund. Who bears the cost, and how is it recorded in the books?

---

## Problem C: API call log platform

An API platform needs to store a log of every call so customers can troubleshoot and check their usage. Build log ingestion, aggregated statistics and a query dashboard.

### Features

1. Provide a batch ingestion endpoint. Each log entry includes at least: event ID, tenant, endpoint name, status code, latency, amount charged, event time and request headers.
2. Write your own data generator that produces at least 10 million log entries, with about 2% duplicates, 1% late arrivals (up to 48 hours late) and a small amount of malformed data.
3. Compute hourly call volume, error rate, p95 latency and amount charged.
4. The query dashboard supports combined filters by time, endpoint, status code and latency, shows the detail of a single entry, and displays charts of the statistics.
5. Set different retention periods for different types of data and clean them up automatically when they expire.

### Must guarantee

- After duplicate and late data is ingested, call volume and amount charged are still accurate.
- p95 latency is correct for any time range. If you use an approximate algorithm, state the error bound.
- If the storage service is down for 5 minutes and then recovers, no log that was acknowledged as written is lost.
- While data is being written continuously, pagination never repeats or skips entries.
- Tenants can only see their own logs, and secret fields are never stored in plain text.
- A single tenant querying the last 7 days of logs gets a p95 response time under 1 second. State the machine you tested on.

### Answer in DESIGN.md

- When ingestion exceeds what the system can handle, which data can be dropped, and which must never be dropped?
- At 100 million logs per day, how would the architecture change? Estimate the monthly storage and compute cost.

---

## What to submit

Push everything to this repository before your time runs out. Please include:

1. **Runnable code:** starts with a single `docker compose up` and comes with demo data. Keep your full commit history; don't squash it into one commit.
2. **Verification script:** runs with a single command, checks each **Must guarantee** item of your problem one by one, and prints the results.
3. **SOLUTION.md:** the problem you chose, how to start it, demo accounts, your assumptions, known issues and anything unfinished. (Leave this README as is.)
4. **DESIGN.md:** at most 2 pages, including an architecture diagram, the data model, key trade-offs and your answers to the problem's two questions.
5. **AI_NOTES.md:** which AI tools you used and for what, with at least two examples where AI gave a wrong or unsuitable solution, how you noticed and how you fixed it. If you didn't use AI, say so.
6. **A 5–8 minute screen recording:** demo the main flow and explain the design decision you found hardest. Put the link (Loom, YouTube unlisted or Google Drive) in `SOLUTION.md`.

## What we look for

In order of importance:

1. **Correctness:** data and money stay correct under concurrency, retries and failures.
2. **Design trade-offs:** the approach fits the scale of the problem, and the reasoning is clear.
3. **Code and tests:** easy to read and change, with tests that cover the key risks.
4. **Frontend:** information is clear, and loading, empty and error states are handled. Visual polish doesn't matter.

A small but reliable implementation is better than a full-featured one whose numbers don't add up.

Good luck, and we look forward to seeing your work!
