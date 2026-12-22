-- ADR 0043: automatic and manual classification share one flow. A run is one
-- pass over transactions without an answer; an answer is one saved suggestion,
-- found again by what was asked. Which transactions still need work follows
-- from the ledger, so there is no work queue. Old suggestions are not carried
-- over: they were advice only, and asking again is cheap.
DROP TABLE classification_work_items;
DROP TABLE classification_analysis_verdicts;
DROP TABLE classification_analysis_jobs;
DROP TABLE classification_budget_days;
DROP TABLE ai_categorization_verdicts;

CREATE TABLE classification_runs (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    -- owner: started from Organize, one per user until discarded.
    -- auto: started by new transactions, one per pass that asked the model.
    trigger TEXT NOT NULL CHECK (trigger IN ('owner', 'auto')),
    state TEXT NOT NULL DEFAULT 'running'
        CHECK (state IN ('running', 'paused', 'failed', 'done')),
    -- Set when the owner asked again about every transaction: only answers
    -- from this moment on count.
    since TIMESTAMPTZ,
    prompt TEXT NOT NULL DEFAULT '',
    total INTEGER NOT NULL DEFAULT 0,
    remaining INTEGER NOT NULL DEFAULT 0,
    failed INTEGER NOT NULL DEFAULT 0,
    calls INTEGER NOT NULL DEFAULT 0,
    error_code TEXT NOT NULL DEFAULT '',
    -- Suggested changes to existing categories; NULL until asked.
    suggestions JSONB,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX uq_classification_runs_owner ON classification_runs (user_id)
    WHERE trigger = 'owner';
CREATE INDEX idx_classification_runs_auto ON classification_runs (user_id, id DESC)
    WHERE trigger = 'auto';

CREATE TABLE classification_answers (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    run_id BIGINT NOT NULL REFERENCES classification_runs (id) ON DELETE CASCADE,
    -- Digest of the question: provider, model, prompt and transaction group.
    question TEXT NOT NULL,
    -- An existing category, or the name of a missing one, or neither.
    category_id BIGINT REFERENCES categories (id) ON DELETE CASCADE,
    new_name TEXT NOT NULL DEFAULT '',
    new_parent TEXT NOT NULL DEFAULT '',
    confidence DOUBLE PRECISION NOT NULL DEFAULT 0 CHECK (confidence BETWEEN 0 AND 1),
    reason TEXT NOT NULL DEFAULT '',
    -- The model replied but not in a usable form. Automatic runs do not ask
    -- again; an owner's run does.
    unusable BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, question)
);
CREATE INDEX idx_classification_answers_run ON classification_answers (run_id);
