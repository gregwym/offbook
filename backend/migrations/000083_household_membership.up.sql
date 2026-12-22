-- ADR 0044: a person is in a household or not. Leaving ends sharing at once,
-- so there is no grace period, rejoin or later purge.

DELETE FROM household_members m
 USING households h
 WHERE h.id = m.household_id
   AND (m.left_at IS NOT NULL OR m.purged_at IS NOT NULL OR h.deleted_at IS NOT NULL);

DELETE FROM account_shares s
 WHERE s.deleted_at IS NOT NULL
    OR NOT EXISTS (
       SELECT 1 FROM accounts a
         JOIN household_members m ON m.user_id = a.user_id
        WHERE a.id = s.account_id AND m.household_id = s.household_id);

DROP INDEX uq_household_members_active;
DROP INDEX ix_household_members_user_id;
DROP INDEX uq_household_single_owner;
ALTER TABLE household_members DROP COLUMN left_at, DROP COLUMN purged_at;
CREATE UNIQUE INDEX uq_household_members_user ON household_members (user_id);
CREATE UNIQUE INDEX uq_household_single_owner ON household_members (household_id) WHERE role = 'owner';
CREATE INDEX ix_household_members_household ON household_members (household_id);

DROP INDEX uq_account_shares;
DROP INDEX ix_account_shares_household;
ALTER TABLE account_shares DROP COLUMN deleted_at;
CREATE UNIQUE INDEX uq_account_shares ON account_shares (account_id, household_id);
CREATE INDEX ix_account_shares_household ON account_shares (household_id);

ALTER TABLE households DROP COLUMN grace_period_days;
