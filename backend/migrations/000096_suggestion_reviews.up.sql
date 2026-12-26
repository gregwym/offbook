-- ADR 0054: once a week Offbook looks for categories, tags and rules worth
-- improving. What it finds follows from the ledger, so only the owner's
-- answers and what the last look offered are kept.
CREATE TABLE suggestion_reviews (
    user_id BIGINT PRIMARY KEY REFERENCES users (id) ON DELETE CASCADE,
    -- When the last weekly look was. NULL means never.
    checked_at TIMESTAMPTZ,
    -- Keys of the suggestions it offers.
    offered JSONB NOT NULL DEFAULT '[]',
    -- Key of each dismissed suggestion and how much spoke for it then.
    dismissed JSONB NOT NULL DEFAULT '{}',
    -- Overlapping categories the model named, and a digest of the category
    -- list it was asked about. It is asked again only about another list.
    reviewed JSONB NOT NULL DEFAULT '[]',
    catalog TEXT NOT NULL DEFAULT ''
);
