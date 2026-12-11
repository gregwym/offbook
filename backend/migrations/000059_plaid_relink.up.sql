ALTER TABLE accounts ADD COLUMN plaid_persistent_id TEXT;

CREATE INDEX ix_accounts_plaid_persistent
    ON accounts (user_id, institution_slug, plaid_persistent_id)
    WHERE deleted_at IS NULL AND plaid_persistent_id IS NOT NULL;

CREATE TABLE plaid_account_links (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    plaid_item_id BIGINT NOT NULL REFERENCES plaid_items(id) ON DELETE CASCADE,
    external_id TEXT NOT NULL,
    account_id BIGINT REFERENCES accounts(id) ON DELETE CASCADE,
    institution TEXT NOT NULL,
    name TEXT NOT NULL,
    mask TEXT,
    account_type TEXT NOT NULL,
    currency TEXT NOT NULL,
    confirmed_new BOOLEAN NOT NULL DEFAULT FALSE,
    retired BOOLEAN NOT NULL DEFAULT FALSE,
    relinked_at TIMESTAMPTZ,
    history_verified BOOLEAN NOT NULL DEFAULT FALSE,
    UNIQUE (plaid_item_id, external_id)
);

CREATE INDEX ix_plaid_account_links_account ON plaid_account_links (account_id);

CREATE TABLE plaid_transaction_links (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    account_link_id BIGINT NOT NULL REFERENCES plaid_account_links(id) ON DELETE CASCADE,
    external_id TEXT NOT NULL,
    transaction_id BIGINT REFERENCES transactions(id) ON DELETE CASCADE,
    canonical_id TEXT,
    confirmed_new BOOLEAN NOT NULL DEFAULT FALSE,
    date DATE NOT NULL,
    description TEXT NOT NULL,
    amount NUMERIC(30,18) NOT NULL,
    UNIQUE (account_link_id, external_id),
    UNIQUE (account_link_id, transaction_id)
);
