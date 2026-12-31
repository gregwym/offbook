-- What one single-sided inflow of units cost in total, in the owner's primary
-- currency (#1261). Null means the cost comes from the cash leg, the market
-- close, or is unknown.
ALTER TABLE transactions
    ADD COLUMN total_cost NUMERIC(30, 18) NULL
        CHECK (total_cost IS NULL OR total_cost >= 0);
