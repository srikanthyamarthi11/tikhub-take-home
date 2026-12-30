// Command verify checks each "Must guarantee" of Problem B one by one against a
// running system, and prints a pass/fail line for each.
//
// It drives the real HTTP API for the concurrency check -- goroutines hitting
// an in-process function would not prove that the deployed service is safe --
// and queries the database directly to assert the resulting state.
//
// Run with: make verify   (or: go run ./cmd/verify)
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/tikhub/marketplace/internal/config"
	"github.com/tikhub/marketplace/internal/store"
)

type check struct {
	name    string
	detail  string
	passed  bool
	skipped bool
}

var checks []check

func main() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Printf("verify: config: %v\n", err)
		os.Exit(2)
	}
	apiBase := envOr("API_BASE_URL", "http://localhost:8080")

	ctx := context.Background()
	db, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		fmt.Printf("verify: cannot reach database: %v\n", err)
		os.Exit(2)
	}
	defer db.Close()

	if err := waitForAPI(apiBase, 30*time.Second); err != nil {
		fmt.Printf("verify: cannot reach API at %s: %v\n", apiBase, err)
		os.Exit(2)
	}

	fmt.Println("Problem B -- Must guarantee verification")
	fmt.Println("========================================")
	fmt.Printf("API:      %s\n", apiBase)
	fmt.Printf("Database: reachable\n\n")

	h := newHarness(ctx, db, apiBase, cfg)

	h.checkNoOverselling()
	h.checkDuplicateCallbacks()
	h.checkSplitExact()
	h.checkNoDoubleWithdrawal()
	h.checkLedgerReconciles()
	h.checkPoisonEventDoesNotStall()

	// Retire the throwaway catalogue entries this run created. They must stay in
	// the database -- deleting them would destroy ledger history the checks just
	// asserted on -- but they should not clutter the storefront afterwards.
	h.retireFixtures()

	fmt.Println()
	failed := 0
	for _, c := range checks {
		mark := "PASS"
		if c.skipped {
			mark = "SKIP"
		} else if !c.passed {
			mark = "FAIL"
			failed++
		}
		fmt.Printf("[%s] %-52s %s\n", mark, c.name, c.detail)
	}
	fmt.Println()
	if failed > 0 {
		fmt.Printf("%d of %d checks FAILED\n", failed, len(checks))
		os.Exit(1)
	}
	fmt.Printf("all %d checks passed\n", len(checks))
}

type harness struct {
	ctx     context.Context
	db      *store.DB
	apiBase string
	cfg     config.Config
	client  *http.Client
}

func newHarness(ctx context.Context, db *store.DB, apiBase string, cfg config.Config) *harness {
	return &harness{ctx: ctx, db: db, apiBase: apiBase, cfg: cfg,
		client: &http.Client{Timeout: 20 * time.Second}}
}

func record(name, detail string, passed bool) {
	checks = append(checks, check{name: name, detail: detail, passed: passed})
}

// 1. No overselling during flash sales; the same key is never sent twice.
func (h *harness) checkNoOverselling() {
	const name = "No overselling; one key never sold twice"

	productID, units, err := h.freshProduct("verify-flash-sale", 30, 999)
	if err != nil {
		record(name, "setup failed: "+err.Error(), false)
		return
	}

	const buyers = 150
	var wg sync.WaitGroup
	var mu sync.Mutex
	created := 0

	wg.Add(buyers)
	start := make(chan struct{})
	for range buyers {
		go func() {
			defer wg.Done()
			<-start
			code, _, err := h.post("/api/orders", 6, map[string]any{
				"product_id": productID, "quantity": 1,
			})
			if err == nil && code == http.StatusCreated {
				mu.Lock()
				created++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()

	var reserved, available, total int
	err = h.db.Pool.QueryRow(h.ctx, `
		SELECT count(*) FILTER (WHERE state <> 'available'),
		       count(*) FILTER (WHERE state = 'available'),
		       count(*)
		  FROM inventory_items WHERE product_id = $1`, productID).
		Scan(&reserved, &available, &total)
	if err != nil {
		record(name, "query failed: "+err.Error(), false)
		return
	}

	var multiHolders int
	_ = h.db.Pool.QueryRow(h.ctx, `
		SELECT count(*) FROM (
			SELECT id FROM inventory_items
			 WHERE product_id = $1 AND order_id IS NOT NULL
			 GROUP BY id HAVING count(DISTINCT order_id) > 1) x`, productID).Scan(&multiHolders)

	ok := created == units && reserved == units && available == 0 && total == units && multiHolders == 0
	record(name, fmt.Sprintf("%d buyers raced for %d units: %d orders accepted, %d reserved, %d still available, %d units double-sold",
		buyers, units, created, reserved, available, multiHolders), ok)
}

// 2. Duplicate, out-of-order and late callbacks still produce correct money.
func (h *harness) checkDuplicateCallbacks() {
	const name = "Duplicate/out-of-order callbacks charge once"

	productID, _, err := h.freshProduct("verify-duplicates", 1, 5000)
	if err != nil {
		record(name, "setup failed: "+err.Error(), false)
		return
	}
	order, err := h.placeOrder(productID, 1)
	if err != nil {
		record(name, "order failed: "+err.Error(), false)
		return
	}

	eventID := fmt.Sprintf("verify-dup-%d", order.ID)
	// Same event eight times, plus a stale failure with a LOWER sequence that
	// arrives afterwards and must not undo the payment.
	for range 8 {
		if _, _, err := h.post("/api/payments/callback", 0, map[string]any{
			"event_id": eventID, "order_id": order.ID, "kind": "payment_succeeded",
			"amount_cents": order.AmountCents, "provider_seq": 2,
			"occurred_at": time.Now().UTC(),
		}); err != nil {
			record(name, "callback failed: "+err.Error(), false)
			return
		}
	}
	_, _, _ = h.post("/api/payments/callback", 0, map[string]any{
		"event_id": eventID + "-stale", "order_id": order.ID, "kind": "payment_failed",
		"amount_cents": order.AmountCents, "provider_seq": 1,
		"occurred_at": time.Now().Add(-time.Minute).UTC(),
	})

	h.waitForOrderState(order.ID, "delivered", 15*time.Second)

	var stored, postings int
	var state string
	_ = h.db.Pool.QueryRow(h.ctx,
		`SELECT count(*) FROM payment_events WHERE event_id = $1`, eventID).Scan(&stored)
	_ = h.db.Pool.QueryRow(h.ctx,
		`SELECT count(*) FROM ledger_txns WHERE kind='order_paid' AND order_id=$1`, order.ID).Scan(&postings)
	_ = h.db.Pool.QueryRow(h.ctx,
		`SELECT state FROM orders WHERE id=$1`, order.ID).Scan(&state)

	ok := stored == 1 && postings == 1 && state == "delivered"
	record(name, fmt.Sprintf("8 duplicates + 1 stale failure: %d event row(s), %d ledger posting(s), order is %q",
		stored, postings, state), ok)
}

// 3. The parties' amounts add up exactly to what the buyer paid.
func (h *harness) checkSplitExact() {
	const name = "Split adds up to the cent, every order"

	rows, err := h.db.Pool.Query(h.ctx, `
		SELECT t.order_id, o.amount_cents, SUM(e.amount_cents) FILTER (WHERE e.amount_cents > 0)
		  FROM ledger_txns t
		  JOIN ledger_entries e ON e.txn_id = t.id
		  JOIN orders o ON o.id = t.order_id
		 WHERE t.kind = 'order_paid'
		 GROUP BY t.order_id, o.amount_cents`)
	if err != nil {
		record(name, "query failed: "+err.Error(), false)
		return
	}
	defer rows.Close()

	checked, bad := 0, 0
	var firstBad string
	for rows.Next() {
		var orderID, paid, credited int64
		if err := rows.Scan(&orderID, &paid, &credited); err != nil {
			record(name, "scan failed: "+err.Error(), false)
			return
		}
		checked++
		if credited != paid {
			bad++
			if firstBad == "" {
				firstBad = fmt.Sprintf("order %d: buyer paid %d, parties credited %d", orderID, paid, credited)
			}
		}
	}
	detail := fmt.Sprintf("%d settled order(s) checked, %d mismatched", checked, bad)
	if firstBad != "" {
		detail += " -- " + firstBad
	}
	record(name, detail, bad == 0 && checked > 0)
}

// 4. The same balance can never be withdrawn twice.
//
// This check builds its own seller and earns its own balance rather than
// borrowing whatever happens to be in the database. An earlier run would
// otherwise have already spent the funds, and the check would report a failure
// that says nothing about the code.
func (h *harness) checkNoDoubleWithdrawal() {
	const name = "Same balance cannot be withdrawn twice"

	sellerID, err := h.freshSeller()
	if err != nil {
		record(name, "setup failed: "+err.Error(), false)
		return
	}
	productID, _, err := h.freshProductFor(sellerID, "verify-withdrawal", 1, 10000)
	if err != nil {
		record(name, "setup failed: "+err.Error(), false)
		return
	}

	order, err := h.placeOrder(productID, 1)
	if err != nil {
		record(name, "order failed: "+err.Error(), false)
		return
	}
	if _, _, err := h.post("/api/payments/callback", 0, map[string]any{
		"event_id": fmt.Sprintf("verify-wd-pay-%d", order.ID), "order_id": order.ID,
		"kind": "payment_succeeded", "amount_cents": order.AmountCents,
		"provider_seq": 1, "occurred_at": time.Now().UTC(),
	}); err != nil {
		record(name, "payment failed: "+err.Error(), false)
		return
	}
	h.waitForOrderState(order.ID, "delivered", 15*time.Second)

	// Bring the 7-day settlement forward instead of waiting for it. The sweep
	// itself is unchanged -- only the clock is moved.
	if _, err := h.db.Pool.Exec(h.ctx,
		`UPDATE orders SET settles_at = now() - interval '1 second' WHERE id = $1`, order.ID); err != nil {
		record(name, "could not mature settlement: "+err.Error(), false)
		return
	}
	if _, err := h.db.MatureSettlements(h.ctx, 10); err != nil {
		record(name, "settlement sweep failed: "+err.Error(), false)
		return
	}

	balance, err := h.db.BalanceFor(h.ctx, &sellerID, store.AcctSellerWithdrawable)
	if err != nil || balance <= 0 {
		record(name, fmt.Sprintf("seller earned no withdrawable balance (got %d, err %v)", balance, err), false)
		return
	}

	key := fmt.Sprintf("verify-wd-%d", time.Now().UnixNano())
	code1, body1, _ := h.post("/api/seller/withdrawals", sellerID, map[string]any{
		"amount_cents": balance, "idem_key": key})
	// An exact replay: the client retried, or the button was double-tapped.
	code2, body2, _ := h.post("/api/seller/withdrawals", sellerID, map[string]any{
		"amount_cents": balance, "idem_key": key})
	// A genuinely different request for money that is already spoken for.
	code3, _, _ := h.post("/api/seller/withdrawals", sellerID, map[string]any{
		"amount_cents": balance, "idem_key": key + "-other"})

	id1 := jsonInt(body1, "id")
	id2 := jsonInt(body2, "id")

	var requested int64
	_ = h.db.Pool.QueryRow(h.ctx, `
		SELECT COALESCE(SUM(amount_cents),0) FROM withdrawals
		 WHERE seller_id = $1 AND state IN ('requested','approved','paid')`, sellerID).Scan(&requested)

	// id1 != 0 matters: without it, two failed parses both yield 0, id1 == id2
	// holds, and the check passes while proving nothing. An assertion that
	// cannot fail is worse than no assertion.
	ok := code1 == http.StatusCreated &&
		id1 != 0 && id1 == id2 && // replay returned the SAME withdrawal
		code3 == http.StatusConflict && // a second claim on the same money refused
		requested == balance // exactly one claim stands

	record(name, fmt.Sprintf("earned %d: request=%d replay=%d(same id: %t) second claim=%d, total claimed %d",
		balance, code1, code2, id1 != 0 && id1 == id2, code3, requested), ok)
}

// 5. Every seller's balance can be reconciled from the ledger entries.
func (h *harness) checkLedgerReconciles() {
	const name = "Every balance reconciles from the ledger"

	bad, err := h.db.UnbalancedTxns(h.ctx)
	if err != nil {
		record(name, "query failed: "+err.Error(), false)
		return
	}

	// The ledger as a whole must also sum to zero: every cent credited somewhere
	// was debited somewhere else.
	var grand int64
	_ = h.db.Pool.QueryRow(h.ctx, `SELECT COALESCE(SUM(amount_cents),0) FROM ledger_entries`).Scan(&grand)

	var txns, entries int
	_ = h.db.Pool.QueryRow(h.ctx, `SELECT count(*) FROM ledger_txns`).Scan(&txns)
	_ = h.db.Pool.QueryRow(h.ctx, `SELECT count(*) FROM ledger_entries`).Scan(&entries)

	ok := len(bad) == 0 && grand == 0
	record(name, fmt.Sprintf("%d txns / %d entries: %d unbalanced, ledger total %d (must be 0)",
		txns, entries, len(bad), grand), ok)
}

// 6. One callback that can never succeed must not stop the rest.
func (h *harness) checkPoisonEventDoesNotStall() {
	const name = "A bad callback cannot stall the queue"

	productID, _, err := h.freshProduct("verify-poison", 2, 7000)
	if err != nil {
		record(name, "setup failed: "+err.Error(), false)
		return
	}
	bad, err := h.placeOrder(productID, 1)
	if err != nil {
		record(name, "order failed: "+err.Error(), false)
		return
	}
	good, err := h.placeOrder(productID, 1)
	if err != nil {
		record(name, "order failed: "+err.Error(), false)
		return
	}

	// An amount that does not match the order: permanently unapplicable.
	_, _, _ = h.post("/api/payments/callback", 0, map[string]any{
		"event_id": fmt.Sprintf("verify-poison-%d", bad.ID), "order_id": bad.ID,
		"kind": "payment_succeeded", "amount_cents": bad.AmountCents + 13,
		"provider_seq": 1, "occurred_at": time.Now().UTC(),
	})
	// A perfectly good callback queued behind it.
	_, _, _ = h.post("/api/payments/callback", 0, map[string]any{
		"event_id": fmt.Sprintf("verify-ok-%d", good.ID), "order_id": good.ID,
		"kind": "payment_succeeded", "amount_cents": good.AmountCents,
		"provider_seq": 2, "occurred_at": time.Now().UTC(),
	})

	h.waitForOrderState(good.ID, "delivered", 20*time.Second)

	var goodState, badState string
	var parked int
	_ = h.db.Pool.QueryRow(h.ctx, `SELECT state FROM orders WHERE id=$1`, good.ID).Scan(&goodState)
	_ = h.db.Pool.QueryRow(h.ctx, `SELECT state FROM orders WHERE id=$1`, bad.ID).Scan(&badState)
	_ = h.db.Pool.QueryRow(h.ctx,
		`SELECT count(*) FROM payment_events WHERE order_id=$1 AND failed_at IS NOT NULL`,
		bad.ID).Scan(&parked)

	ok := goodState == "delivered" && badState == "pending_payment"
	record(name, fmt.Sprintf("bad event parked=%d; order behind it is %q (bad order left %q)",
		parked, goodState, badState), ok)
}

// retireFixtures hides this run's synthetic products from the catalogue without
// touching any order, inventory or ledger row.
func (h *harness) retireFixtures() {
	tag, err := h.db.Pool.Exec(h.ctx,
		`UPDATE products SET active = false WHERE title LIKE 'verify-%' AND active`)
	if err != nil {
		fmt.Printf("warning: could not retire verification fixtures: %v\n", err)
		return
	}
	if n := tag.RowsAffected(); n > 0 {
		fmt.Printf("retired %d verification fixture product(s) from the catalogue\n", n)
	}
}

// -------------------------------------------------------------- utilities

func (h *harness) freshProduct(title string, units int, price int64) (int64, int, error) {
	var sellerID int64
	if err := h.db.Pool.QueryRow(h.ctx,
		`SELECT id FROM users WHERE role = 'seller' ORDER BY id LIMIT 1`).Scan(&sellerID); err != nil {
		return 0, 0, fmt.Errorf("no seller in database: %w", err)
	}
	return h.freshProductFor(sellerID, title, units, price)
}

// freshSeller creates a seller that no previous run has touched, so a check
// that spends a balance stays repeatable.
func (h *harness) freshSeller() (int64, error) {
	var id int64
	err := h.db.Pool.QueryRow(h.ctx, `
		INSERT INTO users (email, role) VALUES ($1, 'seller') RETURNING id`,
		fmt.Sprintf("verify-seller-%d@test", time.Now().UnixNano())).Scan(&id)
	return id, err
}

func (h *harness) freshProductFor(sellerID int64, title string, units int, price int64) (int64, int, error) {
	unique := fmt.Sprintf("%s-%d", title, time.Now().UnixNano())

	var productID int64
	if err := h.db.Pool.QueryRow(h.ctx, `
		INSERT INTO products (seller_id, kind, title, unit_price_cents, platform_bps)
		VALUES ($1, 'license_key', $2, $3, 2000) RETURNING id`,
		sellerID, unique, price).Scan(&productID); err != nil {
		return 0, 0, err
	}
	for i := range units {
		sealed, err := store.SealForSeed(h.cfg.SecretEncKey, fmt.Sprintf("VERIFY-%s-%04d", unique, i))
		if err != nil {
			return 0, 0, err
		}
		if _, err := h.db.Pool.Exec(h.ctx,
			`INSERT INTO inventory_items (product_id, secret_cipher) VALUES ($1, $2)`,
			productID, sealed); err != nil {
			return 0, 0, err
		}
	}
	return productID, units, nil
}

func (h *harness) placeOrder(productID int64, qty int) (store.Order, error) {
	code, body, err := h.post("/api/orders", 6, map[string]any{
		"product_id": productID, "quantity": qty})
	if err != nil {
		return store.Order{}, err
	}
	if code != http.StatusCreated {
		return store.Order{}, fmt.Errorf("order returned %d: %s", code, body)
	}
	var o store.Order
	if err := json.Unmarshal(body, &o); err != nil {
		return store.Order{}, err
	}
	if o.ID == 0 || o.AmountCents <= 0 {
		// A stale API binary serving different field names shows up exactly here.
		// Surfacing it beats quietly posting amount_cents=0 to the callback.
		return store.Order{}, fmt.Errorf("API returned an order this build cannot read (id=%d amount=%d): %s",
			o.ID, o.AmountCents, body)
	}
	return o, nil
}

func (h *harness) waitForOrderState(orderID int64, want string, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var got string
		if err := h.db.Pool.QueryRow(h.ctx,
			`SELECT state FROM orders WHERE id = $1`, orderID).Scan(&got); err == nil && got == want {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (h *harness) post(path string, userID int64, payload any) (int, []byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequest(http.MethodPost, h.apiBase+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if userID > 0 {
		req.Header.Set("X-User-Id", fmt.Sprint(userID))
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	buf := new(bytes.Buffer)
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes(), nil
}

func waitForAPI(base string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	client := &http.Client{Timeout: 3 * time.Second}
	var last error
	for time.Now().Before(deadline) {
		resp, err := client.Get(base + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			last = fmt.Errorf("status %d", resp.StatusCode)
		} else {
			last = err
		}
		time.Sleep(500 * time.Millisecond)
	}
	return last
}

func jsonInt(body []byte, key string) int64 {
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		return 0
	}
	if v, ok := m[key].(float64); ok {
		return int64(v)
	}
	return 0
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
