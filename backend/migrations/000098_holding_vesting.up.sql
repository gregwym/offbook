-- Vesting evidence from reported holdings. These tables are additive: existing
-- positions, observations and transactions keep their reported totals.
CREATE TABLE holding_vesting_accounts (
    account_id BIGINT PRIMARY KEY REFERENCES accounts (id) ON DELETE CASCADE,
    user_id    BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    stock_plan BOOLEAN NOT NULL DEFAULT false,
    source     TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE holding_vesting_evidence (
    id                 BIGSERIAL PRIMARY KEY,
    user_id            BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    account_id         BIGINT NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    asset_id           BIGINT NOT NULL REFERENCES assets (id),
    as_of              TIMESTAMPTZ NOT NULL,
    source             TEXT NOT NULL,
    quantity           NUMERIC(30, 18),
    vested_quantity    NUMERIC(30, 18),
    unvested_quantity  NUMERIC(30, 18),
    unknown_quantity   NUMERIC(30, 18),
    vested_value       NUMERIC(30, 18),
    currency           TEXT NOT NULL DEFAULT '',
    state              TEXT NOT NULL CHECK (state IN ('complete', 'partial', 'unknown')),
    reason             TEXT NOT NULL DEFAULT '',
    stock_plan         BOOLEAN NOT NULL DEFAULT false,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (account_id, asset_id, source, as_of)
);

CREATE INDEX holding_vesting_evidence_lookup
    ON holding_vesting_evidence (user_id, account_id, asset_id, as_of DESC, id DESC);

ALTER TABLE plaid_holding_links
    ADD COLUMN vested_quantity NUMERIC(30, 18),
    ADD COLUMN unvested_quantity NUMERIC(30, 18),
    ADD COLUMN unknown_quantity NUMERIC(30, 18),
    ADD COLUMN vested_value NUMERIC(30, 18),
    ADD COLUMN vesting_state TEXT NOT NULL DEFAULT '',
    ADD COLUMN vesting_reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN stock_plan BOOLEAN NOT NULL DEFAULT false,
    -- The last complete split this source reported, kept while it omits one.
    ADD COLUMN confirmed_quantity NUMERIC(30, 18),
    ADD COLUMN confirmed_vested_quantity NUMERIC(30, 18),
    ADD COLUMN confirmed_as_of TIMESTAMPTZ;
