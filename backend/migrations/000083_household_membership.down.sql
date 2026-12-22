ALTER TABLE households
    ADD COLUMN grace_period_days INTEGER NOT NULL DEFAULT 30 CHECK (grace_period_days >= 0);

DROP INDEX ix_account_shares_household;
DROP INDEX uq_account_shares;
ALTER TABLE account_shares ADD COLUMN deleted_at TIMESTAMPTZ;
CREATE UNIQUE INDEX uq_account_shares ON account_shares (account_id, household_id) WHERE deleted_at IS NULL;
CREATE INDEX ix_account_shares_household ON account_shares (household_id) WHERE deleted_at IS NULL;

DROP INDEX ix_household_members_household;
DROP INDEX uq_household_single_owner;
DROP INDEX uq_household_members_user;
ALTER TABLE household_members ADD COLUMN left_at TIMESTAMPTZ, ADD COLUMN purged_at TIMESTAMPTZ;
CREATE UNIQUE INDEX uq_household_members_active ON household_members (household_id, user_id) WHERE purged_at IS NULL;
CREATE INDEX ix_household_members_user_id ON household_members (user_id) WHERE purged_at IS NULL;
CREATE UNIQUE INDEX uq_household_single_owner ON household_members (household_id) WHERE role = 'owner' AND purged_at IS NULL;
