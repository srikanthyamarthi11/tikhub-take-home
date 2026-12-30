// Package httpapi exposes the marketplace over HTTP.
//
// Authentication is a stub (X-User-Id); a real build would use a signed token.
// Authorisation is not: every query is scoped by owner in SQL, so changing an
// id cannot read another user's data.
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/tikhub/marketplace/internal/config"
	"github.com/tikhub/marketplace/internal/store"
)

type Server struct {
	db  *store.DB
	cfg config.Config
	log *slog.Logger
}

func New(db *store.DB, cfg config.Config, log *slog.Logger) *Server {
	return &Server{db: db, cfg: cfg, log: log}
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("GET /api/demo/users", s.demoUsers)
	mux.HandleFunc("GET /api/products", s.listProducts)
	mux.HandleFunc("POST /api/orders", s.createOrder)
	mux.HandleFunc("GET /api/orders", s.listMyOrders)
	mux.HandleFunc("GET /api/orders/{id}", s.getOrder)
	mux.HandleFunc("GET /api/orders/{id}/secrets", s.getOrderSecrets)

	// Unauthenticated in the demo; a real one verifies an HMAC over the body.
	mux.HandleFunc("POST /api/payments/callback", s.paymentCallback)

	mux.HandleFunc("GET /api/seller/dashboard", s.sellerDashboard)
	mux.HandleFunc("POST /api/seller/withdrawals", s.requestWithdrawal)

	mux.HandleFunc("POST /api/admin/withdrawals/{id}/decide", s.decideWithdrawal)
	mux.HandleFunc("GET /api/admin/withdrawals", s.adminListWithdrawals)

	return withCORS(withLogging(s.log, mux))
}

// ---------------------------------------------------------------- handlers

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if err := s.db.Pool.Ping(r.Context()); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "database unreachable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// demoUsers lists the seeded accounts so the UI does not hardcode ids that
// shift every time the seed changes. A demo affordance, not a real endpoint.
func (s *Server) demoUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Pool.Query(r.Context(),
		`SELECT id, email, role FROM users WHERE email LIKE '%@%.test' OR email LIKE '%@demo.test'
		  ORDER BY role, email`)
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rows.Close()

	type person struct {
		ID    int64  `json:"id"`
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	out := []person{}
	for rows.Next() {
		var p person
		if err := rows.Scan(&p.ID, &p.Email, &p.Role); err != nil {
			s.fail(w, err)
			return
		}
		out = append(out, p)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) listProducts(w http.ResponseWriter, r *http.Request) {
	products, err := s.db.ListProducts(r.Context())
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, products)
}

func (s *Server) createOrder(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireUser(w, r)
	if !ok {
		return
	}

	var body struct {
		ProductID int64 `json:"product_id"`
		Quantity  int   `json:"quantity"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if body.Quantity <= 0 || body.Quantity > 100 {
		writeErr(w, http.StatusBadRequest, "quantity must be between 1 and 100")
		return
	}

	order, err := s.db.PlaceOrder(r.Context(), userID, body.ProductID, body.Quantity, s.cfg.ReservationTTL)
	if errors.Is(err, store.ErrOutOfStock) {
		// 409, not 400: the request was fine, the world changed.
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, order)
}

func (s *Server) listMyOrders(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	orders, err := s.db.ListOrdersForBuyer(r.Context(), userID, 50)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, orders)
}

func (s *Server) getOrder(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}

	order, err := s.db.GetOrder(r.Context(), id)
	if errors.Is(err, store.ErrOrderNotFound) {
		writeErr(w, http.StatusNotFound, "order not found")
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	// 404, not 403: a 403 would confirm the id exists.
	if order.BuyerID != userID {
		writeErr(w, http.StatusNotFound, "order not found")
		return
	}
	writeJSON(w, http.StatusOK, order)
}

func (s *Server) getOrderSecrets(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireUser(w, r)
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}

	secrets, err := s.db.OrderSecrets(r.Context(), id, userID, s.cfg.SecretEncKey)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"order_id": id, "items": secrets})
}

// paymentCallback records the event and returns 202; the worker applies it.
// That split is why a retry storm is cheap and the provider never waits on us.
func (s *Server) paymentCallback(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EventID     string    `json:"event_id"`
		OrderID     int64     `json:"order_id"`
		Kind        string    `json:"kind"`
		AmountCents int64     `json:"amount_cents"`
		ProviderSeq int64     `json:"provider_seq"`
		OccurredAt  time.Time `json:"occurred_at"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if body.EventID == "" || body.OrderID == 0 {
		writeErr(w, http.StatusBadRequest, "event_id and order_id are required")
		return
	}
	if body.AmountCents <= 0 {
		// Caught here so the table's CHECK constraint is a backstop, not a 500.
		writeErr(w, http.StatusBadRequest, "amount_cents must be positive")
		return
	}
	switch body.Kind {
	case "payment_succeeded", "payment_failed", "refunded":
	default:
		writeErr(w, http.StatusBadRequest, "kind must be payment_succeeded, payment_failed or refunded")
		return
	}
	if body.OccurredAt.IsZero() {
		body.OccurredAt = time.Now()
	}

	isNew, err := s.db.IngestPaymentEvent(r.Context(), store.PaymentEvent{
		EventID:     body.EventID,
		OrderID:     body.OrderID,
		Kind:        body.Kind,
		AmountCents: body.AmountCents,
		ProviderSeq: body.ProviderSeq,
		OccurredAt:  body.OccurredAt,
	})
	if err != nil {
		s.fail(w, err)
		return
	}
	// 202 either way: a duplicate is success, and anything else means retry forever.
	writeJSON(w, http.StatusAccepted, map[string]bool{"accepted": true, "new": isNew})
}

func (s *Server) sellerDashboard(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireRole(w, r, "seller")
	if !ok {
		return
	}
	dash, err := s.db.SellerDashboardFor(r.Context(), userID)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, dash)
}

func (s *Server) requestWithdrawal(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.requireRole(w, r, "seller")
	if !ok {
		return
	}

	var body struct {
		AmountCents int64  `json:"amount_cents"`
		IdemKey     string `json:"idem_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if body.IdemKey == "" {
		writeErr(w, http.StatusBadRequest, "idem_key is required")
		return
	}

	wd, err := s.db.RequestWithdrawal(r.Context(), userID, body.AmountCents, body.IdemKey)
	if errors.Is(err, store.ErrInsufficientFunds) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, wd)
}

func (s *Server) decideWithdrawal(w http.ResponseWriter, r *http.Request) {
	adminID, ok := s.requireRole(w, r, "admin")
	if !ok {
		return
	}
	id, ok := pathID(w, r)
	if !ok {
		return
	}

	var body struct {
		Approve bool `json:"approve"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}

	if err := s.db.DecideWithdrawal(r.Context(), id, adminID, body.Approve); err != nil {
		if errors.Is(err, store.ErrWithdrawalNotFound) {
			writeErr(w, http.StatusNotFound, "withdrawal not found")
			return
		}
		if errors.Is(err, store.ErrBadTransition) {
			// The internal sentinel names the store layer; the client gets plain words.
			writeErr(w, http.StatusConflict, "this withdrawal has already been decided")
			return
		}
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) adminListWithdrawals(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireRole(w, r, "admin"); !ok {
		return
	}
	rows, err := s.db.Pool.Query(r.Context(), `
		SELECT w.id, w.seller_id, u.email, w.amount_cents, w.state, w.requested_at
		  FROM withdrawals w JOIN users u ON u.id = w.seller_id
		 ORDER BY w.id DESC LIMIT 100`)
	if err != nil {
		s.fail(w, err)
		return
	}
	defer rows.Close()

	type row struct {
		ID          int64     `json:"id"`
		SellerID    int64     `json:"seller_id"`
		SellerEmail string    `json:"seller_email"`
		AmountCents int64     `json:"amount_cents"`
		State       string    `json:"state"`
		RequestedAt time.Time `json:"requested_at"`
	}
	out := []row{}
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.ID, &x.SellerID, &x.SellerEmail, &x.AmountCents, &x.State, &x.RequestedAt); err != nil {
			s.fail(w, err)
			return
		}
		out = append(out, x)
	}
	writeJSON(w, http.StatusOK, out)
}

// ------------------------------------------------------------------ helpers

func (s *Server) requireUser(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := r.Header.Get("X-User-Id")
	if raw == "" {
		writeErr(w, http.StatusUnauthorized, "X-User-Id header is required")
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusUnauthorized, "X-User-Id must be a positive integer")
		return 0, false
	}
	return id, true
}

func (s *Server) requireRole(w http.ResponseWriter, r *http.Request, role string) (int64, bool) {
	id, ok := s.requireUser(w, r)
	if !ok {
		return 0, false
	}
	var got string
	if err := s.db.Pool.QueryRow(r.Context(),
		`SELECT role FROM users WHERE id = $1`, id).Scan(&got); err != nil {
		writeErr(w, http.StatusUnauthorized, "unknown user")
		return 0, false
	}
	if got != role {
		writeErr(w, http.StatusForbidden, fmt.Sprintf("this endpoint requires the %s role", role))
		return 0, false
	}
	return id, true
}

func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "invalid id in path")
		return 0, false
	}
	return id, true
}

// fail logs the detail and returns a generic message: internal errors leak
// table names and ids.
func (s *Server) fail(w http.ResponseWriter, err error) {
	s.log.Error("request failed", "err", err)
	writeErr(w, http.StatusInternalServerError, "internal error")
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func withLogging(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Info("http", "method", r.Method, "path", r.URL.Path, "ms", time.Since(start).Milliseconds())
	})
}

func withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-User-Id")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}
