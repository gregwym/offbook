-- When the bank stops sharing data unless the owner authorizes it again, as
-- Plaid last reported it. Most banks give no date.
ALTER TABLE plaid_items ADD COLUMN consent_expires_at TIMESTAMPTZ;
