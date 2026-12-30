// Command api serves the marketplace HTTP API and runs the background sweeps.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/tikhub/marketplace/internal/config"
	"github.com/tikhub/marketplace/internal/httpapi"
	"github.com/tikhub/marketplace/internal/store"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))

	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	// Clean shutdown matters here: an in-flight ledger transaction must commit
	// or roll back, never be abandoned halfway.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer db.Close()

	if err := db.WaitReady(ctx, 60*time.Second); err != nil {
		return err
	}
	log.Info("database ready")

	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); runEventWorker(ctx, db, cfg, log) }()
	go func() { defer wg.Done(); runExpiryWorker(ctx, db, log) }()
	go func() { defer wg.Done(); runSettlementWorker(ctx, db, log) }()

	srv := &http.Server{
		Addr:              cfg.APIAddr,
		Handler:           httpapi.New(db, cfg, log).Routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.APIAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful shutdown failed", "err", err)
	}
	wg.Wait()
	return nil
}

// runEventWorker applies recorded callbacks. Polls rather than LISTEN/NOTIFY: a
// notification is lost if nobody is listening, so notify-only silently strands
// events across a restart. NOTIFY would be a latency layer on top, not instead.
func runEventWorker(ctx context.Context, db *store.DB, cfg config.Config, log *slog.Logger) {
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			n, err := db.ProcessPendingEvents(ctx, cfg.SettlementDelay, 100)
			if err != nil {
				log.Error("event worker", "err", err)
				continue
			}
			if n > 0 {
				log.Info("applied payment events", "count", n)
			}
		}
	}
}

func runExpiryWorker(ctx context.Context, db *store.DB, log *slog.Logger) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			n, err := db.ExpireStaleOrders(ctx, 100)
			if err != nil {
				log.Error("expiry worker", "err", err)
				continue
			}
			if n > 0 {
				log.Info("released expired reservations", "orders", n)
			}
		}
	}
}

func runSettlementWorker(ctx context.Context, db *store.DB, log *slog.Logger) {
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			n, err := db.MatureSettlements(ctx, 100)
			if err != nil {
				log.Error("settlement worker", "err", err)
				continue
			}
			if n > 0 {
				log.Info("matured settlements", "orders", n)
			}
		}
	}
}
