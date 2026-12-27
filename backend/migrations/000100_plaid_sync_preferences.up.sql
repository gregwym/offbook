-- Per-connection automatic sync pause, reauthorization reminder delay, the
-- last successful complete sync used for that delay, and the time the reminder
-- for the current reauth episode was sent.
ALTER TABLE plaid_items
    ADD COLUMN sync_paused BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN reauth_reminder_days BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN last_complete_sync_at TIMESTAMPTZ,
    ADD COLUMN reauth_notified_at TIMESTAMPTZ,
    ADD CONSTRAINT plaid_items_reauth_reminder_days_check CHECK (reauth_reminder_days >= 0);

-- Existing connections have no better record of their last complete sync than
-- the old last_synced_at. Keep that meaning for the reminder delay.
UPDATE plaid_items SET last_complete_sync_at = last_synced_at;

-- Connections already waiting for a new sign-in were notified when they
-- stopped. Mark that historical reminder so the upgrade does not send it again.
UPDATE plaid_items
SET reauth_notified_at = updated_at
WHERE last_sync_status = 'reauth_required' AND reauth_notified_at IS NULL;
