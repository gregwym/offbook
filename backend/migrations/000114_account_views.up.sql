-- Tab order and saved reports belong to the account, so another device signed
-- in as the same person sees them. The browser keys stay readable only so a
-- first sign-in can bring them up once and then clear them.
ALTER TABLE user_settings
    ADD COLUMN nav_order_personal JSONB NULL,
    ADD COLUMN nav_order_household JSONB NULL;

CREATE TABLE saved_reports (
    id         BIGSERIAL PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    scope      TEXT NOT NULL CHECK (scope IN ('personal', 'household')),
    name       TEXT NOT NULL,
    query      TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX ix_saved_reports_user ON saved_reports (user_id, id DESC);
