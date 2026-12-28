-- ADR 0055: the day a split took effect in the market, from the source of the
-- daily closes. Prices change on that day, whatever day a broker booked the
-- units on. It holds public market data only, and every refresh of the closes
-- reads it again.
CREATE TABLE stock_splits (
    asset_id     BIGINT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    effective_on DATE NOT NULL,
    PRIMARY KEY (asset_id, effective_on)
);
