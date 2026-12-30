-- Fixes for three defects found while testing the money paths.

BEGIN;

-- 1. Platform accounts (owner_id IS NULL) were duplicated on every posting.
--    Postgres treats NULLs as distinct in a UNIQUE constraint, so the
--    ON CONFLICT in EnsureAccount never fired and a fresh row was inserted
--    each time. Collapse the duplicates, then forbid them properly.
WITH keep AS (
    SELECT purpose, min(id) AS keep_id
      FROM accounts WHERE owner_id IS NULL GROUP BY purpose
)
UPDATE ledger_entries e
   SET account_id = k.keep_id
  FROM accounts a JOIN keep k ON k.purpose = a.purpose
 WHERE e.account_id = a.id AND a.owner_id IS NULL AND a.id <> k.keep_id;

DELETE FROM accounts a
 USING (SELECT purpose, min(id) AS keep_id
          FROM accounts WHERE owner_id IS NULL GROUP BY purpose) k
 WHERE a.owner_id IS NULL AND a.purpose = k.purpose AND a.id <> k.keep_id;

ALTER TABLE accounts DROP CONSTRAINT accounts_owner_id_purpose_key;
-- NULLS NOT DISTINCT makes (NULL, 'platform_cash') collide with itself.
ALTER TABLE accounts
    ADD CONSTRAINT accounts_owner_purpose_key
    UNIQUE NULLS NOT DISTINCT (owner_id, purpose);

-- 2. A callback that can never succeed (wrong amount, unknown order) was
--    retried forever and, because the sweep takes the oldest first, blocked
--    every later callback behind it. Track attempts so a poison event can be
--    parked instead of stalling the queue.
ALTER TABLE payment_events
    ADD COLUMN attempts   INT  NOT NULL DEFAULT 0,
    ADD COLUMN last_error TEXT,
    ADD COLUMN failed_at  TIMESTAMPTZ;

DROP INDEX payment_events_unprocessed;
-- Only events that are neither applied nor parked are work for the sweep.
CREATE INDEX payment_events_unprocessed ON payment_events (received_at)
    WHERE processed_at IS NULL AND failed_at IS NULL;

-- Parked events are an operational queue: they need a human or a fixed sender.
CREATE INDEX payment_events_failed ON payment_events (failed_at)
    WHERE failed_at IS NOT NULL;

-- 3. The seeder claimed to be idempotent but had no key to conflict on, so
--    re-running it duplicated the catalogue.
ALTER TABLE products ADD CONSTRAINT products_title_key UNIQUE (title);

COMMIT;
