CREATE TABLE correction_receipts (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    operation_hash BYTEA NOT NULL CHECK (octet_length(operation_hash) = 32),
    request_digest BYTEA NOT NULL CHECK (octet_length(request_digest) = 32),
    undo_of BIGINT,
    changes JSONB NOT NULL CHECK (jsonb_typeof(changes) = 'array' AND jsonb_array_length(changes) > 0),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (user_id, operation_hash),
    UNIQUE (user_id, id),
    UNIQUE (user_id, undo_of),
    FOREIGN KEY (user_id, undo_of) REFERENCES correction_receipts (user_id, id),
    CHECK (id IS DISTINCT FROM undo_of)
);
