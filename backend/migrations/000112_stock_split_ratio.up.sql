-- ADR 0055: how many units one unit became, such as 8 for 1. The source of the
-- daily closes names it. It is null until the next refresh reads the split again.
ALTER TABLE stock_splits
    ADD COLUMN units_after NUMERIC(20,8) CHECK (units_after > 0),
    ADD COLUMN units_before NUMERIC(20,8) CHECK (units_before > 0);
