-- A loan is either part of a fixed asset (a home, a car) or plain debt (#1243).
-- FALSE means it stands behind an asset, added to Offbook or not.
ALTER TABLE accounts ADD COLUMN unsecured BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE accounts SET unsecured = TRUE
WHERE account_type = 'loan'
  AND lower(name || ' ' || institution_slug) ~ 'student|tuition|education loan|personal loan'
  AND lower(name || ' ' || institution_slug) !~ 'mortgage|home|heloc|housing|real estate';
