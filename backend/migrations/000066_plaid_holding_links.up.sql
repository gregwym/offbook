CREATE TABLE plaid_holding_links (
    id BIGSERIAL PRIMARY KEY,
    account_id BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    plaid_item_id BIGINT NOT NULL REFERENCES plaid_items(id) ON DELETE CASCADE,
    security_id TEXT NOT NULL,
    symbol TEXT NOT NULL,
    security_name TEXT NOT NULL,
    source_asset_id BIGINT NOT NULL REFERENCES assets(id),
    ambiguous BOOLEAN NOT NULL,
    chosen_asset_id BIGINT REFERENCES assets(id),
    as_of TIMESTAMPTZ NOT NULL,
    present BOOLEAN NOT NULL,
    quantity NUMERIC(30,18),
    parts JSONB NOT NULL,
    UNIQUE (account_id, security_id)
);
