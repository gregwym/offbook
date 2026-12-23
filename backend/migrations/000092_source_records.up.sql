-- ADR 0049: one table for everything a bank connection or a file said. An
-- entry in the ledger can have several of these records behind it, so the
-- entry no longer carries an ID of its own from the bank or the file.
ALTER TABLE plaid_source_rows RENAME TO source_records;
ALTER SEQUENCE plaid_source_rows_id_seq RENAME TO source_records_id_seq;
ALTER TABLE source_records RENAME COLUMN provider_id TO source_key;
ALTER TABLE source_records RENAME COLUMN payload_digest TO digest;
ALTER TABLE source_records RENAME CONSTRAINT plaid_source_rows_pkey TO source_records_pkey;
ALTER TABLE source_records RENAME CONSTRAINT plaid_source_rows_plaid_item_id_product_provider_account_id_key TO source_records_version;
ALTER TABLE source_records RENAME CONSTRAINT plaid_source_rows_user_id_fkey TO source_records_user_id_fkey;
ALTER TABLE source_records RENAME CONSTRAINT plaid_source_rows_account_id_fkey TO source_records_account_id_fkey;
ALTER TABLE source_records RENAME CONSTRAINT plaid_source_rows_plaid_item_id_fkey TO source_records_plaid_item_id_fkey;
ALTER TABLE source_records RENAME CONSTRAINT plaid_source_rows_transaction_id_fkey TO source_records_transaction_id_fkey;
ALTER TABLE source_records RENAME CONSTRAINT plaid_source_rows_cash_transaction_id_fkey TO source_records_cash_transaction_id_fkey;
ALTER TABLE source_records DROP CONSTRAINT plaid_source_rows_event_check, DROP CONSTRAINT plaid_source_rows_product_check;
ALTER INDEX plaid_source_rows_account_date RENAME TO source_records_account_date;
ALTER INDEX plaid_source_rows_transaction RENAME TO source_records_transaction;
ALTER INDEX plaid_source_rows_cash_transaction RENAME TO source_records_cash_transaction;

ALTER TABLE source_records
    ALTER COLUMN plaid_item_id DROP NOT NULL,
    ALTER COLUMN provider_account_id SET DEFAULT '',
    ALTER COLUMN product SET DEFAULT '',
    ALTER COLUMN event SET DEFAULT '',
    ALTER COLUMN first_request_id SET DEFAULT '',
    ADD COLUMN source TEXT NOT NULL DEFAULT 'plaid',
    ADD COLUMN job_id BIGINT REFERENCES ingestion_jobs(id) ON DELETE CASCADE,
    ADD COLUMN line INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN asset_id BIGINT REFERENCES assets(id),
    ADD COLUMN amount NUMERIC(30,18),
    ADD COLUMN reference_digest TEXT,
    ADD COLUMN original TEXT NOT NULL DEFAULT '',
    ADD COLUMN current BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE source_records ALTER COLUMN source DROP DEFAULT;

UPDATE source_records s SET
    amount = -(s.payload::jsonb ->> 'amount')::numeric,
    asset_id = a.primary_quote_asset_id
FROM accounts a
WHERE a.id = s.account_id AND s.product = 'bank' AND s.payload <> '' AND abs((s.payload::jsonb ->> 'amount')::numeric) < 1e12;

-- The IDs on the entries become links. A trade is one record with a holding
-- side and a cash side.
CREATE TEMP TABLE entry_links ON COMMIT DROP AS
SELECT user_id, account_id, key, COALESCE(entry, cash_entry) AS entry, CASE WHEN entry IS NOT NULL THEN cash_entry END AS cash_entry
FROM (SELECT user_id, account_id, key,
       (array_agg(id ORDER BY deleted_at IS NOT NULL, id DESC) FILTER (WHERE NOT cash))[1] AS entry,
       (array_agg(id ORDER BY deleted_at IS NOT NULL, id DESC) FILTER (WHERE cash))[1] AS cash_entry
FROM (SELECT id, user_id, account_id, deleted_at,
             regexp_replace(plaid_transaction_id, ':cash$', '') AS key, plaid_transaction_id LIKE '%:cash' AS cash
      FROM transactions WHERE plaid_transaction_id IS NOT NULL) t
GROUP BY user_id, account_id, key) sides;

-- The owner may have moved an entry since. Its ID stays with the account the
-- bank reported it for, where the next sync looks for it.
ALTER TABLE entry_links ADD COLUMN reported_for BIGINT;
UPDATE entry_links l SET reported_for = COALESCE(
    (SELECT s.account_id FROM source_records s
     WHERE s.user_id = l.user_id AND s.source_key = l.key AND s.event <> 'removed' AND s.account_id IS NOT NULL
       AND (s.account_id = l.account_id
            OR NOT EXISTS (SELECT 1 FROM entry_links o WHERE o.user_id = l.user_id AND o.key = l.key AND o.account_id = s.account_id))
     ORDER BY s.account_id = l.account_id DESC, s.id DESC LIMIT 1),
    l.account_id);

UPDATE source_records s SET current = TRUE, outcome = 'booked', transaction_id = l.entry, cash_transaction_id = l.cash_entry,
    asset_id = COALESCE(s.asset_id, t.asset_id), amount = COALESCE(s.amount, t.amount)
FROM entry_links l JOIN transactions t ON t.id = l.entry
WHERE s.id = (SELECT r.id FROM source_records r
              WHERE r.user_id = l.user_id AND r.account_id = l.reported_for AND r.source_key = l.key AND r.event <> 'removed'
              ORDER BY r.outcome = 'booked' DESC, COALESCE(r.replay_seen_at, r.first_seen_at) DESC, r.id DESC LIMIT 1);

-- Entries from before originals were kept have only their ID, and nothing
-- says which connection it came from.
INSERT INTO source_records (user_id, account_id, provider_account_id, source, source_key, product, event, booked_date,
    digest, first_seen_at, last_seen_at, outcome, reason, transaction_id, cash_transaction_id, asset_id, amount, current)
SELECT l.user_id, l.account_id, COALESCE(a.plaid_account_id, ''), 'plaid', l.key,
       CASE WHEN a.account_type IN ('investment', 'crypto') THEN 'investment' ELSE 'bank' END, 'added', t.transaction_date::text,
       'no_original', t.created_at, t.created_at, 'booked', 'no_original', l.entry, l.cash_entry, t.asset_id, t.amount, TRUE
FROM entry_links l
JOIN accounts a ON a.id = l.account_id
JOIN transactions t ON t.id = l.entry
WHERE NOT EXISTS (SELECT 1 FROM source_records s
                  WHERE s.user_id = l.user_id AND s.account_id = l.reported_for AND s.source_key = l.key AND s.current);

-- What was decided about a bank record goes to that record. The record of a
-- decision that no longer applied added nothing to the original.
UPDATE source_records s SET
    current = TRUE, asset_id = e.asset_id, amount = e.amount, original = e.original, reference_digest = e.reference_digest,
    transaction_id = COALESCE(e.transaction_id, s.transaction_id),
    cash_transaction_id = COALESCE((SELECT t.transfer_pair_id FROM transactions t WHERE t.id = e.transaction_id AND t.kind = 'trade_leg'), s.cash_transaction_id),
    outcome = CASE e.decision WHEN 'created' THEN 'booked' WHEN 'linked' THEN 'linked' ELSE 'pending_review' END,
    reason = CASE e.decision WHEN 'created' THEN s.reason WHEN 'linked' THEN '' WHEN 'review' THEN 'possible_overlap' ELSE e.decision END
FROM activity_evidence e
WHERE e.source = 'plaid' AND e.withdrawn_at IS NULL
  AND s.id = (SELECT r.id FROM source_records r
              WHERE r.user_id = e.user_id AND r.account_id = e.account_id AND r.source = 'plaid' AND r.source_key = e.source_key AND r.event <> 'removed'
              ORDER BY r.current DESC, COALESCE(r.replay_seen_at, r.first_seen_at) DESC, r.id DESC LIMIT 1);

INSERT INTO source_records (user_id, account_id, source, source_key, digest, reference_digest, job_id, line, asset_id, amount,
    booked_date, original, first_seen_at, last_seen_at, current, transaction_id, cash_transaction_id, outcome, reason)
SELECT e.user_id, e.account_id, e.source, e.source_key, e.digest, e.reference_digest, e.job_id, e.line, e.asset_id, e.amount,
       e.posted::text, e.original, e.created_at, e.created_at, e.withdrawn_at IS NULL, e.transaction_id,
       CASE WHEN t.kind = 'trade_leg' THEN t.transfer_pair_id END,
       CASE e.decision WHEN 'created' THEN 'booked' WHEN 'linked' THEN 'linked' WHEN 'report' THEN 'report' ELSE 'pending_review' END,
       CASE e.decision WHEN 'review' THEN 'possible_overlap' WHEN 'conflict' THEN 'conflict' ELSE '' END
FROM activity_evidence e LEFT JOIN transactions t ON t.id = e.transaction_id
WHERE e.source <> 'plaid';

-- Files imported before their lines were kept.
INSERT INTO source_records (user_id, account_id, source, source_key, digest, job_id, asset_id, amount, booked_date, original,
    first_seen_at, last_seen_at, current, transaction_id, outcome, reason)
SELECT t.user_id, t.account_id, t.source, 'entry:' || t.id, 'no_original', t.import_job_id, t.asset_id, t.amount, t.transaction_date::text,
       json_build_object('line', 0, 'date', to_char(t.transaction_date, 'YYYY-MM-DD"T00:00:00Z"'), 'amount', t.amount::text,
                         'description', COALESCE(t.description, ''), 'confidence', 1)::text,
       t.created_at, t.created_at, TRUE, t.id, 'booked', 'no_original'
FROM transactions t
WHERE t.import_job_id IS NOT NULL AND t.source IN ('csv', 'pdf', 'photo') AND t.kind = 'flow' AND t.deleted_at IS NULL
  AND NOT EXISTS (SELECT 1 FROM source_records s WHERE s.transaction_id = t.id);

-- A connection that was replaced before it was set up reported entries that
-- another one brought in. They belong to the same entry: same account, day
-- and amount, one to one, equal names first.
CREATE TEMP TABLE loose_records ON COMMIT DROP AS
SELECT DISTINCT ON (s.user_id, s.account_id, s.provider_account_id, s.source_key) s.id, s.account_id, s.provider_account_id, s.amount, s.asset_id, s.booked_date,
       lower(btrim(s.payload::jsonb ->> 'name')) AS name
FROM source_records s
WHERE s.source = 'plaid' AND s.product = 'bank' AND s.event <> 'removed' AND s.outcome = 'pending_review' AND NOT s.current
  AND s.reason = 'account_or_history_review' AND s.transaction_id IS NULL AND s.amount IS NOT NULL AND s.booked_date <> ''
ORDER BY s.user_id, s.account_id, s.provider_account_id, s.source_key, s.last_seen_at DESC, s.id DESC;

CREATE TEMP TABLE linked_records ON COMMIT DROP AS
WITH pairs AS (
    SELECT l.id, l.provider_account_id, t.id AS entry
    FROM (SELECT *, row_number() OVER (PARTITION BY account_id, provider_account_id, asset_id, amount, booked_date, name ORDER BY id) AS n FROM loose_records) l
    JOIN (SELECT *, lower(btrim(description)) AS name, row_number() OVER (PARTITION BY account_id, asset_id, amount, transaction_date, lower(btrim(description)) ORDER BY id) AS n
          FROM transactions WHERE deleted_at IS NULL AND kind = 'flow' AND source <> 'manual') t
      ON t.account_id = l.account_id AND t.asset_id = l.asset_id AND t.amount = l.amount AND t.transaction_date::text = l.booked_date
     AND t.name = l.name AND t.n = l.n
)
SELECT * FROM pairs;

INSERT INTO linked_records
SELECT l.id, l.provider_account_id, t.id
FROM (SELECT *, row_number() OVER (PARTITION BY account_id, provider_account_id, asset_id, amount, booked_date ORDER BY id) AS n
      FROM loose_records WHERE id NOT IN (SELECT id FROM linked_records)) l
JOIN LATERAL (
    SELECT id FROM transactions t
    WHERE t.account_id = l.account_id AND t.asset_id = l.asset_id AND t.amount = l.amount AND t.transaction_date::text = l.booked_date
      AND t.deleted_at IS NULL AND t.kind = 'flow' AND t.source <> 'manual'
      AND NOT EXISTS (SELECT 1 FROM linked_records r WHERE r.entry = t.id AND r.provider_account_id = l.provider_account_id)
    ORDER BY t.id OFFSET l.n - 1 LIMIT 1
) t ON TRUE;

UPDATE source_records s SET transaction_id = l.entry, outcome = 'linked', reason = 'other_connection'
FROM linked_records l WHERE s.id = l.id;

DROP TABLE activity_evidence;

ALTER TABLE transactions DROP COLUMN plaid_transaction_id, DROP COLUMN external_id;

-- How the next sync, or the same file again, finds the entry of a record.
CREATE UNIQUE INDEX source_records_current ON source_records (user_id, account_id, source, source_key) WHERE current;
CREATE INDEX source_records_reference ON source_records (user_id, account_id, reference_digest) WHERE current AND reference_digest IS NOT NULL;
CREATE INDEX source_records_job ON source_records (job_id) WHERE job_id IS NOT NULL;
