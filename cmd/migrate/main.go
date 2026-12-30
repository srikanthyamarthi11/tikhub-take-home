// Command migrate applies .sql files in filename order, each at most once.
// Hand-rolled rather than a library: the requirement is small enough that a
// dependency would not earn its keep.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/tikhub/marketplace/internal/config"
)

func main() {
	dir := flag.String("dir", "db/migrations", "directory of .sql migration files")
	flag.Parse()

	if err := run(*dir); err != nil {
		log.Fatalf("migrate: %v", err)
	}
}

func run(dir string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	conn, err := connectWithRetry(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer conn.Close(ctx)

	if _, err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			filename   TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil {
		return fmt.Errorf("scan %s: %w", dir, err)
	}
	if len(files) == 0 {
		return fmt.Errorf("no .sql files found in %s", dir)
	}
	sort.Strings(files)

	for _, path := range files {
		name := filepath.Base(path)

		var done bool
		if err := conn.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM schema_migrations WHERE filename = $1)`,
			name).Scan(&done); err != nil {
			return fmt.Errorf("check %s: %w", name, err)
		}
		if done {
			log.Printf("migrate: %s already applied", name)
			continue
		}

		body, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read %s: %w", name, err)
		}

		// File and its bookkeeping row commit together: never half-applied.
		tx, err := conn.Begin(ctx)
		if err != nil {
			return fmt.Errorf("begin %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, string(body)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("apply %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO schema_migrations (filename) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("record %s: %w", name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("commit %s: %w", name, err)
		}
		log.Printf("migrate: applied %s", name)
	}

	log.Printf("migrate: up to date (%d file(s))", len(files))
	return nil
}

// connectWithRetry tolerates Postgres still booting inside compose.
func connectWithRetry(ctx context.Context, url string) (*pgx.Conn, error) {
	var lastErr error
	for range 60 {
		conn, err := pgx.Connect(ctx, url)
		if err == nil {
			return conn, nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return nil, fmt.Errorf("connect: %w", lastErr)
}
