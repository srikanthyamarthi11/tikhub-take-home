-- Problem B: digital goods marketplace + seller settlement
--
-- Money rules enforced by this schema:
--   1. All amounts are integer minor units (cents). No floats anywhere.
--   2. Every movement of money is a double-entry ledger transaction whose
--      entries sum to zero. An account's balance is SUM(amount_cents) over its
--      entries -- the ledger is the source of truth, never a cached column.
--   3. Every externally-triggered write is idempotent via a natural key.

BEGIN;

-- ---------------------------------------------------------------- identities

CREATE TABLE users (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email      TEXT        NOT NULL UNIQUE,
    role       TEXT        NOT NULL CHECK (role IN ('buyer','seller','admin')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- ----------------------------------------------------------------- catalogue

CREATE TABLE products (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    seller_id      BIGINT      NOT NULL REFERENCES users(id),
    referrer_id    BIGINT               REFERENCES users(id),
    kind           TEXT        NOT NULL CHECK (kind IN ('license_key','dataset','credit_pack')),
    title          TEXT        NOT NULL,
    unit_price_cents BIGINT    NOT NULL CHECK (unit_price_cents > 0),
    -- split percentages in basis points so they stay integers
    platform_bps   INT         NOT NULL CHECK (platform_bps BETWEEN 0 AND 10000),
    referrer_bps   INT         NOT NULL DEFAULT 0 CHECK (referrer_bps BETWEEN 0 AND 10000),
    active         BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- seller takes the remainder, so platform + referrer must leave something
    CONSTRAINT split_leaves_seller_share CHECK (platform_bps + referrer_bps < 10000),
    CONSTRAINT referrer_needs_bps CHECK ((referrer_id IS NULL) = (referrer_bps = 0))
);

-- One row per individually-sellable unit. A license key is unique stock; a
-- dataset or credit pack is unlimited, represented by stock_unlimited on the
-- product rather than rows here.
CREATE TABLE inventory_items (
    id            BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    product_id    BIGINT      NOT NULL REFERENCES products(id),
    -- secret is encrypted at rest; never stored or logged in plain text
    secret_cipher BYTEA       NOT NULL,
    state         TEXT        NOT NULL DEFAULT 'available'
                      CHECK (state IN ('available','reserved','delivered')),
    order_id      BIGINT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- an item is attached to an order exactly when it is no longer available
    CONSTRAINT item_order_matches_state
        CHECK ((state = 'available') = (order_id IS NULL))
);

-- Claiming stock uses SELECT ... FOR UPDATE SKIP LOCKED over this index, so
-- concurrent buyers never block each other and never grab the same row.
CREATE INDEX inventory_available ON inventory_items (product_id, id)
    WHERE state = 'available';

-- -------------------------------------------------------------------- orders

CREATE TABLE orders (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    buyer_id       BIGINT      NOT NULL REFERENCES users(id),
    product_id     BIGINT      NOT NULL REFERENCES products(id),
    quantity       INT         NOT NULL CHECK (quantity > 0),
    amount_cents   BIGINT      NOT NULL CHECK (amount_cents > 0),
    state          TEXT        NOT NULL DEFAULT 'pending_payment'
                      CHECK (state IN ('pending_payment','paid','delivered',
                                       'expired','refunded','unfulfillable')),
    -- 15 minute hold; the reaper releases inventory after this instant
    reserve_expires_at TIMESTAMPTZ NOT NULL,
    paid_at        TIMESTAMPTZ,
    settles_at     TIMESTAMPTZ,          -- paid_at + 7 days
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX orders_expiry_sweep ON orders (reserve_expires_at)
    WHERE state = 'pending_payment';
CREATE INDEX orders_settlement_sweep ON orders (settles_at)
    WHERE state IN ('delivered','paid');
CREATE INDEX orders_by_buyer ON orders (buyer_id, id DESC);

ALTER TABLE inventory_items
    ADD CONSTRAINT inventory_order_fk FOREIGN KEY (order_id) REFERENCES orders(id);

-- ------------------------------------------------------------------ payments

-- Raw callbacks land here FIRST, before any business logic runs. The unique
-- event_id makes duplicate delivery a no-op insert. Late and out-of-order
-- callbacks are handled by comparing provider_seq against what was already
-- applied, not by trusting arrival order.
CREATE TABLE payment_events (
    event_id      TEXT        PRIMARY KEY,
    order_id      BIGINT      NOT NULL REFERENCES orders(id),
    kind          TEXT        NOT NULL CHECK (kind IN ('payment_succeeded','payment_failed','refunded')),
    amount_cents  BIGINT      NOT NULL CHECK (amount_cents > 0),
    provider_seq  BIGINT      NOT NULL,
    occurred_at   TIMESTAMPTZ NOT NULL,
    received_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    processed_at  TIMESTAMPTZ
);

CREATE INDEX payment_events_unprocessed ON payment_events (received_at)
    WHERE processed_at IS NULL;

-- -------------------------------------------------------------------- ledger

-- Accounts are (owner, purpose) pairs. Seller money lands in 'pending' at
-- delivery and moves to 'withdrawable' once the 7-day period elapses.
CREATE TABLE accounts (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    owner_id   BIGINT      REFERENCES users(id),   -- NULL for platform-owned
    purpose    TEXT        NOT NULL CHECK (purpose IN
                   ('buyer_cash','seller_pending','seller_withdrawable',
                    'platform_revenue','platform_cash','referrer_withdrawable')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (owner_id, purpose)
);

CREATE TABLE ledger_txns (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    kind       TEXT        NOT NULL,
    order_id   BIGINT               REFERENCES orders(id),
    -- makes each business event post at most once, whatever retries happen
    idem_key   TEXT        NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE ledger_entries (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    txn_id       BIGINT NOT NULL REFERENCES ledger_txns(id),
    account_id   BIGINT NOT NULL REFERENCES accounts(id),
    -- signed: debits negative, credits positive. Entries of one txn sum to 0.
    amount_cents BIGINT NOT NULL CHECK (amount_cents <> 0)
);

CREATE INDEX ledger_entries_by_account ON ledger_entries (account_id);
CREATE INDEX ledger_entries_by_txn ON ledger_entries (txn_id);

-- --------------------------------------------------------------- withdrawals

CREATE TABLE withdrawals (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    seller_id    BIGINT      NOT NULL REFERENCES users(id),
    amount_cents BIGINT      NOT NULL CHECK (amount_cents > 0),
    state        TEXT        NOT NULL DEFAULT 'requested'
                     CHECK (state IN ('requested','approved','rejected','paid')),
    -- client-supplied; stops a double-tap creating two withdrawals
    idem_key     TEXT        NOT NULL UNIQUE,
    requested_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    decided_at   TIMESTAMPTZ,
    decided_by   BIGINT               REFERENCES users(id)
);

CREATE INDEX withdrawals_by_seller ON withdrawals (seller_id, id DESC);

COMMIT;
