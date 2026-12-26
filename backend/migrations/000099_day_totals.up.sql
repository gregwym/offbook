-- A record can be the total of several entries of a day. transaction_id names
-- the first; this lists all of them. NULL for a record of one entry.
ALTER TABLE source_records ADD COLUMN total_of JSONB;
