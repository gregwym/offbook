-- Pairs are not restored: the category still says which rows are transfers.
ALTER TABLE transactions ADD COLUMN is_transfer BOOLEAN NOT NULL DEFAULT FALSE;

CREATE TABLE transfer_match_dismissals (
    id                  BIGSERIAL PRIMARY KEY,
    user_id             BIGINT NOT NULL REFERENCES users(id),
    transaction_low_id  BIGINT NOT NULL REFERENCES transactions(id) ON DELETE CASCADE,
    transaction_high_id BIGINT NOT NULL REFERENCES transactions(id) ON DELETE CASCADE,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    deleted_at          TIMESTAMPTZ,
    CONSTRAINT transfer_match_dismissals_ordered CHECK (transaction_low_id < transaction_high_id)
);
CREATE UNIQUE INDEX uq_transfer_match_dismissals_pair
    ON transfer_match_dismissals (user_id, transaction_low_id, transaction_high_id)
    WHERE deleted_at IS NULL;
CREATE INDEX ix_transfer_match_dismissals_high
    ON transfer_match_dismissals (transaction_high_id)
    WHERE deleted_at IS NULL;

-- Entries keep the IDs of the connection they follow; the older version finds
-- them directly. A connection an account no longer follows is retired again.
ALTER TABLE plaid_account_links
    ADD COLUMN retired BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN history_verified BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE plaid_account_links l SET
    retired = NOT (a.plaid_item_id IS NOT DISTINCT FROM i.plaid_item_id AND a.plaid_account_id IS NOT DISTINCT FROM l.external_id),
    history_verified = l.relinked_at IS NOT NULL
FROM accounts a, plaid_items i
WHERE a.id = l.account_id AND i.id = l.plaid_item_id;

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
