-- ADR 0055: readable names for imported CSV transactions. A cache beside
-- the ledger, so original descriptions, matching keys and classification
-- stay untouched. Recomputable from each row's description and direction.
CREATE TABLE csv_display_names (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    transaction_id BIGINT NOT NULL,
    input_key TEXT NOT NULL,
    display_name TEXT NOT NULL DEFAULT '',
    ai_name TEXT,
    attempts INT NOT NULL DEFAULT 0,
    retry_after TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, transaction_id)
);

CREATE INDEX csv_display_names_lookup ON csv_display_names (user_id, input_key);
CREATE INDEX csv_display_names_name ON csv_display_names (user_id, lower(display_name));

-- One row per model request, so CSV names share the classification daily
-- budget without mixing into classification runs.
CREATE TABLE csv_display_name_calls (
    id BIGSERIAL PRIMARY KEY,
    called_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX csv_display_name_calls_day ON csv_display_name_calls (called_at);
