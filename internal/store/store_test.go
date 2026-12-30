package store

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tikhub/marketplace/internal/domain"
)

var testKey = []byte("demo-only-32-byte-key-change-me!")

// testDB connects to the TEST database and gives each test a clean slate.
//
// It will not touch DATABASE_URL. These tests truncate every table, and an
// earlier version pointed at the same database as the running app, so `go test`
// silently wiped the demo data. The test database must be named explicitly.
func testDB(t *testing.T) *DB {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping integration test (see `make testdb`)")
	}
	if !strings.Contains(url, "_test") {
		t.Fatalf("refusing to run destructive tests against %q: the database name must contain \"_test\"", url)
	}
	db, err := Open(context.Background(), url)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(db.Close)
	truncateAll(t, db)
	return db
}

func truncateAll(t *testing.T, db *DB) {
	t.Helper()
	_, err := db.Pool.Exec(context.Background(), `
		TRUNCATE ledger_entries, ledger_txns, accounts, payment_events,
		         inventory_items, orders, products, withdrawals, users
		RESTART IDENTITY CASCADE`)
	if err != nil {
		t.Fatalf("truncate: %v", err)
	}
}

// seedProduct creates a seller, a buyer and a product with `units` licence keys.
func seedProduct(t *testing.T, db *DB, units int, priceCents int64) (sellerID, buyerID, productID int64) {
	t.Helper()
	ctx := context.Background()

	if err := db.Pool.QueryRow(ctx,
		`INSERT INTO users (email, role) VALUES ('seller@test', 'seller') RETURNING id`).
		Scan(&sellerID); err != nil {
		t.Fatalf("seed seller: %v", err)
	}
	if err := db.Pool.QueryRow(ctx,
		`INSERT INTO users (email, role) VALUES ('buyer@test', 'buyer') RETURNING id`).
		Scan(&buyerID); err != nil {
		t.Fatalf("seed buyer: %v", err)
	}
	if err := db.Pool.QueryRow(ctx, `
		INSERT INTO products (seller_id, kind, title, unit_price_cents, platform_bps)
		VALUES ($1, 'license_key', 'Test Licence', $2, 2000) RETURNING id`,
		sellerID, priceCents).Scan(&productID); err != nil {
		t.Fatalf("seed product: %v", err)
	}

	for i := range units {
		sealed, err := domain.SealSecret(testKey, fmt.Sprintf("LIC-%04d", i))
		if err != nil {
			t.Fatalf("seal secret: %v", err)
		}
		if _, err := db.Pool.Exec(ctx,
			`INSERT INTO inventory_items (product_id, secret_cipher) VALUES ($1, $2)`,
			productID, sealed); err != nil {
			t.Fatalf("seed inventory: %v", err)
		}
	}
	return sellerID, buyerID, productID
}

// TestNoOversellUnderConcurrency is the headline guarantee: "no overselling
// during flash sales, and the same licence key is never sent to two buyers".
//
// 200 buyers race for 50 units. Exactly 50 must succeed.
func TestNoOversellUnderConcurrency(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	const (
		units   = 50
		buyers  = 200
		oneUnit = 1
	)
	_, buyerID, productID := seedProduct(t, db, units, 1999)

	type result struct {
		orderID int64
		err     error
	}
	results := make(chan result, buyers)
	start := make(chan struct{})

	for range buyers {
		go func() {
			<-start // release everyone at once, to maximise contention
			o, err := db.PlaceOrder(ctx, buyerID, productID, oneUnit, time.Minute)
			results <- result{orderID: o.ID, err: err}
		}()
	}
	close(start)

	var ok, outOfStock, other int
	for range buyers {
		r := <-results
		switch {
		case r.err == nil:
			ok++
		case isOutOfStock(r.err):
			outOfStock++
		default:
			other++
			t.Errorf("unexpected error from PlaceOrder: %v", r.err)
		}
	}

	if ok != units {
		t.Errorf("successful orders = %d, want exactly %d", ok, units)
	}
	if outOfStock != buyers-units {
		t.Errorf("out-of-stock rejections = %d, want %d", outOfStock, buyers-units)
	}

	// The database must agree with the counts above.
	var reserved, available, total int
	if err := db.Pool.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE state = 'reserved'),
		       count(*) FILTER (WHERE state = 'available'),
		       count(*)
		  FROM inventory_items WHERE product_id = $1`, productID).
		Scan(&reserved, &available, &total); err != nil {
		t.Fatalf("count inventory: %v", err)
	}
	if reserved != units {
		t.Errorf("reserved units = %d, want %d", reserved, units)
	}
	if available != 0 {
		t.Errorf("available units = %d, want 0", available)
	}
	if total != units {
		t.Errorf("total units = %d, want %d (stock was created or destroyed)", total, units)
	}

	// No inventory row may be attached to more than one order, and no order may
	// hold more units than it paid for.
	var dupes int
	if err := db.Pool.QueryRow(ctx, `
		SELECT count(*) FROM (
			SELECT order_id FROM inventory_items
			 WHERE product_id = $1 AND order_id IS NOT NULL
			 GROUP BY order_id HAVING count(*) <> 1
		) AS bad`, productID).Scan(&dupes); err != nil {
		t.Fatalf("check duplicate assignment: %v", err)
	}
	if dupes != 0 {
		t.Errorf("%d order(s) hold the wrong number of units", dupes)
	}
}

// TestPartialReservationRollsBack checks all-or-nothing: asking for more than
// is left must reserve nothing at all.
func TestPartialReservationRollsBack(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()

	_, buyerID, productID := seedProduct(t, db, 3, 500)

	if _, err := db.PlaceOrder(ctx, buyerID, productID, 5, time.Minute); err == nil {
		t.Fatal("PlaceOrder for 5 of 3 units succeeded, want out-of-stock error")
	} else if !isOutOfStock(err) {
		t.Fatalf("got %v, want out-of-stock error", err)
	}

	avail, err := db.AvailableStock(ctx, productID)
	if err != nil {
		t.Fatalf("AvailableStock: %v", err)
	}
	if avail != 3 {
		t.Errorf("available after failed order = %d, want 3 (stock leaked)", avail)
	}

	var orders int
	if err := db.Pool.QueryRow(ctx,
		`SELECT count(*) FROM orders WHERE product_id = $1`, productID).Scan(&orders); err != nil {
		t.Fatalf("count orders: %v", err)
	}
	if orders != 0 {
		t.Errorf("orders rows = %d, want 0 (failed order was not rolled back)", orders)
	}
}

func isOutOfStock(err error) bool {
	return err != nil && errorContains(err, "not enough stock")
}

func errorContains(err error, sub string) bool {
	return err != nil && len(sub) > 0 && contains(err.Error(), sub)
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
