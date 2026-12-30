// Command mockpay is a deliberately badly-behaved payment provider: a
// well-behaved mock would prove nothing. Tunable via CALLBACK_DUPLICATE_RATE,
// CALLBACK_DELAY_MAX_MS and CALLBACK_FAILURE_RATE.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

type chargeRequest struct {
	OrderID     int64  `json:"order_id"`
	AmountCents int64  `json:"amount_cents"`
	Intent      string `json:"intent"` // "charge" or "refund"
}

type callback struct {
	EventID     string    `json:"event_id"`
	OrderID     int64     `json:"order_id"`
	Kind        string    `json:"kind"`
	AmountCents int64     `json:"amount_cents"`
	ProviderSeq int64     `json:"provider_seq"`
	OccurredAt  time.Time `json:"occurred_at"`
}

type provider struct {
	callbackBase  string
	duplicateRate float64
	delayMaxMS    int
	failureRate   float64
	seq           atomic.Int64
	log           *slog.Logger
	client        *http.Client
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))

	p := &provider{
		callbackBase:  env("CALLBACK_BASE_URL", "http://localhost:8080"),
		duplicateRate: envFloat("CALLBACK_DUPLICATE_RATE", 0.30),
		delayMaxMS:    envInt("CALLBACK_DELAY_MAX_MS", 1500),
		failureRate:   envFloat("CALLBACK_FAILURE_RATE", 0.10),
		log:           log,
		client:        &http.Client{Timeout: 10 * time.Second},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /charge", p.handleCharge)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	addr := env("MOCKPAY_ADDR", ":8081")
	log.Info("mockpay listening", "addr", addr,
		"duplicate_rate", p.duplicateRate, "failure_rate", p.failureRate)

	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	if err := srv.ListenAndServe(); err != nil {
		log.Error("mockpay stopped", "err", err)
		os.Exit(1)
	}
}

// handleCharge returns immediately; the outcome arrives later by callback.
func (p *provider) handleCharge(w http.ResponseWriter, r *http.Request) {
	var req chargeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, `{"error":"invalid JSON"}`, http.StatusBadRequest)
		return
	}
	if req.OrderID == 0 || req.AmountCents <= 0 {
		http.Error(w, `{"error":"order_id and amount_cents are required"}`, http.StatusBadRequest)
		return
	}

	kind := "payment_succeeded"
	switch {
	case req.Intent == "refund":
		kind = "refunded"
	case rand.Float64() < p.failureRate:
		kind = "payment_failed"
	}

	seq := p.seq.Add(1)
	cb := callback{
		EventID:     fmt.Sprintf("mockpay-%d-%d", req.OrderID, seq),
		OrderID:     req.OrderID,
		Kind:        kind,
		AmountCents: req.AmountCents,
		ProviderSeq: seq,
		OccurredAt:  time.Now().UTC(),
	}

	go p.deliver(cb)
	// A duplicate carries the SAME event_id: that is the whole point.
	if rand.Float64() < p.duplicateRate {
		go p.deliver(cb)
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(map[string]any{"accepted": true, "event_id": cb.EventID})
}

// deliver posts the callback after a random delay, retrying on failure.
func (p *provider) deliver(cb callback) {
	if p.delayMaxMS > 0 {
		time.Sleep(time.Duration(rand.IntN(p.delayMaxMS)) * time.Millisecond)
	}

	body, err := json.Marshal(cb)
	if err != nil {
		p.log.Error("marshal callback", "err", err)
		return
	}

	// Retries until acknowledged, like a real provider.
	for attempt := range 5 {
		resp, err := p.client.Post(p.callbackBase+"/api/payments/callback",
			"application/json", bytes.NewReader(body))
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode < 300 {
				p.log.Info("callback delivered", "event_id", cb.EventID, "kind", cb.Kind)
				return
			}
		}
		time.Sleep(time.Duration(200*(attempt+1)) * time.Millisecond)
	}
	p.log.Error("callback gave up", "event_id", cb.EventID)
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return n
	}
	return def
}

func envFloat(k string, def float64) float64 {
	if f, err := strconv.ParseFloat(os.Getenv(k), 64); err == nil {
		return f
	}
	return def
}
