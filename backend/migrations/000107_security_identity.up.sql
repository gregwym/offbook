-- A bank can change a security's ticker, currency or type without changing its
-- security ID. The old resolver matched by ticker and created a second asset
-- with its own automatic opening and Plaid observations. This merges only the
-- mis-created duplicates back into the original asset. The asset row stays.
--
-- A link counts only when:
--   * booked, live Plaid investment originals for its security ID all point
--     to one other asset than the link's source asset;
--   * the source asset has exactly one transaction in the account: an
--     unconfirmed system opening caused by a Plaid observation, not imported;
--   * every balance observation of it in the account comes from Plaid;
--   * it has no stock split, no vesting evidence in the account and no owner
--     choice pointing at it;
--   * no other security ID in the account maps to it;
--   * its opening quantity equals the original asset's current ledger quantity.
WITH candidates AS MATERIALIZED (
    SELECT l.id AS link_id,
           l.account_id,
           l.source_asset_id AS wrong_asset_id,
           m.original_asset_id,
           o.id AS opening_id
    FROM plaid_holding_links l
    JOIN LATERAL (
        SELECT MIN(t.asset_id) AS original_asset_id
        FROM source_records s
        JOIN transactions t ON t.id = s.transaction_id
            AND t.account_id = l.account_id
            AND t.source = 'plaid'
            AND t.deleted_at IS NULL
            AND t.asset_id <> l.source_asset_id
        JOIN assets held ON held.id = t.asset_id AND held.kind <> 'fiat'
        WHERE s.account_id = l.account_id
          AND s.source = 'plaid'
          AND s.product = 'investment'
          AND s.outcome = 'booked'
          AND s.current
          AND NULLIF(s.security, '')::jsonb ->> 'security_id' = l.security_id
        HAVING COUNT(DISTINCT t.asset_id) = 1
    ) m ON m.original_asset_id IS NOT NULL
    JOIN transactions o ON o.account_id = l.account_id
        AND o.asset_id = l.source_asset_id
        AND o.kind = 'opening_balance'
        AND o.source = 'system'
        AND o.deleted_at IS NULL
        AND o.acknowledged_at IS NULL
        AND o.import_job_id IS NULL
    JOIN account_balance_observations cobs ON cobs.id = o.caused_by_observation_id
        AND cobs.account_id = o.account_id
        AND cobs.asset_id = o.asset_id
        AND cobs.source = 'plaid'
        AND cobs.import_job_id IS NULL
    WHERE (SELECT count(*) FROM transactions x
           WHERE x.account_id = l.account_id AND x.asset_id = l.source_asset_id) = 1
      AND NOT EXISTS (SELECT 1 FROM account_balance_observations ob
          WHERE ob.account_id = l.account_id AND ob.asset_id = l.source_asset_id
            AND (ob.source <> 'plaid' OR ob.import_job_id IS NOT NULL))
      AND NOT EXISTS (SELECT 1 FROM stock_splits sp WHERE sp.asset_id = l.source_asset_id)
      AND NOT EXISTS (SELECT 1 FROM holding_vesting_evidence hv
          WHERE hv.account_id = l.account_id AND hv.asset_id = l.source_asset_id)
      AND NOT EXISTS (SELECT 1 FROM plaid_holding_links x
          WHERE x.account_id = l.account_id AND x.chosen_asset_id = l.source_asset_id)
      AND NOT EXISTS (SELECT 1 FROM activity_asset_choices ac
          WHERE ac.account_id = l.account_id AND ac.chosen_asset_id = l.source_asset_id)
      AND NOT EXISTS (SELECT 1 FROM plaid_holding_links x
          WHERE x.account_id = l.account_id AND x.id <> l.id AND x.source_asset_id = l.source_asset_id)
      AND o.amount = (SELECT COALESCE(SUM(tx.amount), 0) FROM transactions tx
          WHERE tx.account_id = l.account_id AND tx.asset_id = m.original_asset_id AND tx.deleted_at IS NULL)
),
fixed AS (
    UPDATE plaid_holding_links l
    SET source_asset_id = c.original_asset_id
    FROM candidates c
    WHERE l.id = c.link_id
    RETURNING l.id
),
deleted_entries AS (
    DELETE FROM transactions t
    USING candidates c
    WHERE t.id = c.opening_id
),
deleted_positions AS (
    DELETE FROM positions p
    USING candidates c
    WHERE p.account_id = c.account_id AND p.asset_id = c.wrong_asset_id
),
deleted_observations AS (
    DELETE FROM account_balance_observations o
    USING candidates c
    WHERE o.account_id = c.account_id AND o.asset_id = c.wrong_asset_id
)
SELECT count(*) FROM fixed;
