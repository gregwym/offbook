BEGIN;
DROP TABLE activity_asset_choices;
ALTER TABLE account_balance_observations DROP COLUMN report_kind;
ALTER TABLE ingestion_jobs DROP COLUMN reconciliation;
DELETE FROM pii_store WHERE entity_type='activity_evidence';
DROP TABLE activity_evidence;
DROP FUNCTION delete_activity_payload();
COMMIT;
