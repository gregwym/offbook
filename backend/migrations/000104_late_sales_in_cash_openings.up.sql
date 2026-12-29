-- The bank can send a sale after its first report of an account. The cash
-- opening worked out from that report holds the money of the sale already, so a
-- sync takes it out again. It did not when the security was gone by then and had
-- no report of its own, and the cash stayed too high by that money. This lowers
-- those openings the way a sync does now. It touches only an opening that nobody
-- confirmed or changed, and only when these entries are the whole difference to
-- the report behind it. updated_at stays, because undoing an import compares it.
WITH late AS (
    SELECT o.id AS opening_id, o.user_id, o.account_id, o.asset_id, o.amount AS opened, r.id AS report_id,
           r.observed_quantity AS reported, (r.as_of AT TIME ZONE 'UTC')::date AS report_day, t.id, t.amount, t.transaction_date
    FROM transactions o
    JOIN account_balance_observations r ON r.id = o.caused_by_observation_id AND r.source = 'plaid' AND r.import_job_id IS NULL
    JOIN transactions t ON t.user_id = o.user_id AND t.account_id = o.account_id AND t.asset_id = o.asset_id AND t.id > o.id
     AND t.kind = 'trade_leg' AND t.source = 'plaid' AND NOT t.pending AND t.deleted_at IS NULL AND t.caused_by_observation_id IS NULL
     AND t.transaction_date < (r.as_of AT TIME ZONE 'UTC')::date
    JOIN transactions p ON p.id = t.transfer_pair_id AND p.kind = 'trade_leg' AND p.deleted_at IS NULL AND p.asset_id <> t.asset_id
    WHERE o.kind = 'opening_balance' AND o.source = 'system' AND o.deleted_at IS NULL AND o.acknowledged_at IS NULL AND o.import_job_id IS NULL
      -- The opening of the security was worked out from the sale itself.
      AND EXISTS (SELECT FROM transactions s WHERE s.account_id = p.account_id AND s.asset_id = p.asset_id
                  AND s.kind = 'opening_balance' AND s.source = 'system' AND s.deleted_at IS NULL AND s.id > p.id)
      AND NOT EXISTS (SELECT FROM transactions x WHERE x.account_id = o.account_id AND x.asset_id = o.asset_id
                      AND x.kind IN ('opening_balance', 'adjustment') AND x.id <> o.id)
      AND NOT EXISTS (SELECT FROM ingestion_jobs j, jsonb_array_elements(COALESCE(j.reconciliation->'changes', '[]'::jsonb)) AS change
                      WHERE j.account_id = o.account_id AND j.undone_at IS NULL
                        AND change->>'proof' IS NOT NULL AND change->>'id' = o.id::text)
), due AS (
    SELECT opening_id, account_id, asset_id, report_id, SUM(amount) AS amount, MIN(transaction_date) AS first_day
    FROM late l
    GROUP BY opening_id, user_id, account_id, asset_id, report_id, opened, reported, report_day
    HAVING opened + (SELECT SUM(e.amount) FROM transactions e
                     WHERE e.user_id = l.user_id AND e.account_id = l.account_id AND e.asset_id = l.asset_id AND e.deleted_at IS NULL
                       AND e.kind NOT IN ('opening_balance', 'adjustment') AND e.transaction_date <= l.report_day)
         - reported = SUM(amount)
), openings AS (
    UPDATE transactions o SET amount = o.amount - d.amount, transaction_date = LEAST(o.transaction_date, d.first_day)
    FROM due d WHERE o.id = d.opening_id
), entries AS (
    UPDATE transactions t SET caused_by_observation_id = l.report_id
    FROM late l JOIN due d USING (opening_id) WHERE t.id = l.id
)
UPDATE positions p SET quantity = p.quantity - d.amount
FROM due d WHERE p.account_id = d.account_id AND p.asset_id = d.asset_id AND p.deleted_at IS NULL;
