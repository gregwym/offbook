DELETE FROM pii_store WHERE entity_type = 'plaid_source_row';
DROP TABLE plaid_source_rows;
DROP FUNCTION delete_plaid_source_payload();
