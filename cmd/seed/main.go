// Command seed loads demo data: three sellers, a referrer, buyers, an admin and
// a catalogue with real licence keys encrypted at rest.
//
// Idempotent: re-running it does not duplicate anything, so `docker compose up`
// can seed on every start without accumulating junk.
package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tikhub/marketplace/internal/config"
	"github.com/tikhub/marketplace/internal/domain"
)

type productSpec struct {
	sellerEmail   string
	referrerEmail string
	kind          string
	title         string
	priceCents    int64
	platformBPS   int
	referrerBPS   int
	units         int
}

func main() {
	if err := run(); err != nil {
		log.Fatalf("seed: %v", err)
	}
}

func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	conn, err := pgx.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.Close(ctx)

	users := map[string]string{
		"admin@demo.test":   "admin",
		"ops@demo.test":     "admin",
		"alice@seller.test": "seller",
		"bob@seller.test":   "seller",
		"carol@seller.test": "seller",
		"ref@partner.test":  "seller", // referrers are paid like sellers
		"dave@buyer.test":   "buyer",
		"erin@buyer.test":   "buyer",
		"frank@buyer.test":  "buyer",
	}
	ids := map[string]int64{}
	for email, role := range users {
		var id int64
		err := conn.QueryRow(ctx, `
			INSERT INTO users (email, role) VALUES ($1, $2)
			ON CONFLICT (email) DO UPDATE SET role = EXCLUDED.role
			RETURNING id`, email, role).Scan(&id)
		if err != nil {
			return fmt.Errorf("seed user %s: %w", email, err)
		}
		ids[email] = id
	}

	specs := []productSpec{
		{"alice@seller.test", "ref@partner.test", "license_key", "Acme IDE Pro - 1 year", 4999, 2000, 500, 40},
		{"alice@seller.test", "", "license_key", "Acme IDE Team - 1 year", 19999, 2000, 0, 10},
		{"bob@seller.test", "", "dataset", "TikTok Trends Dataset 2026 Q4", 2999, 1500, 0, 100},
		{"bob@seller.test", "ref@partner.test", "credit_pack", "10,000 API credits", 1999, 1000, 250, 200},
		{"carol@seller.test", "", "license_key", "Flash Sale - Limited Key", 999, 2500, 0, 5},
	}

	for _, sp := range specs {
		var referrerID *int64
		if sp.referrerEmail != "" {
			v := ids[sp.referrerEmail]
			referrerID = &v
		}

		var productID int64
		err := conn.QueryRow(ctx, `
			INSERT INTO products (seller_id, referrer_id, kind, title, unit_price_cents,
			                      platform_bps, referrer_bps)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
			ON CONFLICT (title) DO UPDATE SET active = true
			RETURNING id`,
			ids[sp.sellerEmail], referrerID, sp.kind, sp.title, sp.priceCents,
			sp.platformBPS, sp.referrerBPS).Scan(&productID)
		if err != nil {
			return fmt.Errorf("seed product %s: %w", sp.title, err)
		}

		var have int
		if err := conn.QueryRow(ctx,
			`SELECT count(*) FROM inventory_items WHERE product_id = $1`, productID).Scan(&have); err != nil {
			return fmt.Errorf("count stock %s: %w", sp.title, err)
		}
		for i := have; i < sp.units; i++ {
			secret := fmt.Sprintf("%s-%04d-%s", prefixFor(sp.kind), i, randomBlock())
			sealed, err := domain.SealSecret(cfg.SecretEncKey, secret)
			if err != nil {
				return fmt.Errorf("seal %s: %w", sp.title, err)
			}
			if _, err := conn.Exec(ctx,
				`INSERT INTO inventory_items (product_id, secret_cipher) VALUES ($1, $2)`,
				productID, sealed); err != nil {
				return fmt.Errorf("seed stock %s: %w", sp.title, err)
			}
		}
		log.Printf("seed: %-32s product=%d units=%d", sp.title, productID, sp.units)
	}

	log.Printf("seed: done. Demo accounts:")
	for email, role := range users {
		log.Printf("  %-22s role=%-6s X-User-Id: %d", email, role, ids[email])
	}
	return nil
}

func prefixFor(kind string) string {
	switch kind {
	case "license_key":
		return "LIC"
	case "dataset":
		return "DL"
	default:
		return "CRD"
	}
}

func randomBlock() string {
	// crypto/rand, not math/rand: these strings stand in for licence keys, and a
	// predictable key is the same bug as a leaked one.
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		panic(fmt.Sprintf("seed: read randomness: %v", err))
	}
	b := make([]byte, len(raw))
	for i, v := range raw {
		b[i] = alphabet[int(v)%len(alphabet)]
	}
	return string(b)
}
