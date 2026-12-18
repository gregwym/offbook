-- #977: commit-driven automatic classification. Work items are persisted in the
-- same transaction as changed ledger rows, so a lost wake-up or process
-- restart can resume from storage without rescanning the whole ledger. The
-- daily call budget is stored per UTC day so restarts do not reset it.
CREATE TABLE classification_work_items (
    id                    BIGSERIAL PRIMARY KEY,
    user_id               BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    account_id            BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    transaction_id        BIGINT NOT NULL REFERENCES transactions(id) ON DELETE CASCADE,
    transaction_updated_at TIMESTAMPTZ NOT NULL,
    state                 TEXT NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending', 'processing')),
    available_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    locked_until          TIMESTAMPTZ NULL,
    attempts              INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    guidance              TEXT NULL,
    guidance_digest       TEXT NULL,
    last_error            TEXT NULL,
    created_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (user_id, transaction_id)
);

CREATE INDEX classification_work_items_account_due_idx
    ON classification_work_items (user_id, account_id, state, available_at, id);

CREATE INDEX classification_work_items_transaction_idx
    ON classification_work_items (transaction_id);

CREATE TABLE classification_budget_days (
    day        DATE PRIMARY KEY,
    calls      INTEGER NOT NULL DEFAULT 0 CHECK (calls >= 0),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- One row per user records completion of the one-time legacy handoff. It
-- prevents restarts or later enable/model changes from rescanning old ledger
-- rows as if they were new automatic work.
CREATE TABLE classification_legacy_handoffs (
    user_id      BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
