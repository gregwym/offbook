-- Restores the old tables empty; their contents need a backup.
DROP TABLE classification_answers;
DROP TABLE classification_runs;


CREATE TABLE ai_categorization_verdicts (
    id bigint NOT NULL,
    user_id bigint NOT NULL,
    merchant_key text NOT NULL,
    category_id bigint,
    confidence numeric(5,4) NOT NULL,
    provider text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    pattern jsonb,
    CONSTRAINT ai_categorization_verdicts_confidence_check CHECK (((confidence >= (0)::numeric) AND (confidence <= (1)::numeric)))
);

CREATE SEQUENCE ai_categorization_verdicts_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE ai_categorization_verdicts_id_seq OWNED BY ai_categorization_verdicts.id;

CREATE TABLE classification_analysis_jobs (
    id bigint NOT NULL,
    user_id bigint NOT NULL,
    state text DEFAULT 'running'::text NOT NULL,
    reanalyze boolean DEFAULT false NOT NULL,
    since timestamp with time zone,
    classification_prompt text DEFAULT ''::text NOT NULL,
    analysis_key text NOT NULL,
    total_tasks integer DEFAULT 0 NOT NULL,
    completed_tasks integer DEFAULT 0 NOT NULL,
    remaining_tasks integer DEFAULT 0 NOT NULL,
    failed_tasks integer DEFAULT 0 NOT NULL,
    batches integer DEFAULT 0 NOT NULL,
    last_error text,
    locked_until timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    summary_state text DEFAULT ''::text NOT NULL,
    summary_result jsonb,
    summary_error text,
    discarded_at timestamp with time zone,
    discard_note text,
    round_tracked boolean DEFAULT false NOT NULL,
    CONSTRAINT classification_analysis_jobs_batches_check CHECK ((batches >= 0)),
    CONSTRAINT classification_analysis_jobs_completed_tasks_check CHECK ((completed_tasks >= 0)),
    CONSTRAINT classification_analysis_jobs_failed_tasks_check CHECK ((failed_tasks >= 0)),
    CONSTRAINT classification_analysis_jobs_remaining_tasks_check CHECK ((remaining_tasks >= 0)),
    CONSTRAINT classification_analysis_jobs_state_check CHECK ((state = ANY (ARRAY['running'::text, 'paused'::text, 'completed'::text, 'failed'::text, 'discarded'::text]))),
    CONSTRAINT classification_analysis_jobs_summary_state_check CHECK ((summary_state = ANY (ARRAY[''::text, 'pending'::text, 'running'::text, 'completed'::text, 'failed'::text]))),
    CONSTRAINT classification_analysis_jobs_total_tasks_check CHECK ((total_tasks >= 0))
);

CREATE SEQUENCE classification_analysis_jobs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE classification_analysis_jobs_id_seq OWNED BY classification_analysis_jobs.id;

CREATE TABLE classification_analysis_verdicts (
    id bigint NOT NULL,
    job_id bigint NOT NULL,
    user_id bigint NOT NULL,
    merchant_key text NOT NULL,
    pattern jsonb NOT NULL,
    category_id bigint,
    confidence numeric(5,4) NOT NULL,
    provider text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT classification_analysis_verdicts_confidence_check CHECK (((confidence >= (0)::numeric) AND (confidence <= (1)::numeric)))
);

CREATE SEQUENCE classification_analysis_verdicts_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE classification_analysis_verdicts_id_seq OWNED BY classification_analysis_verdicts.id;

CREATE TABLE classification_budget_days (
    day date NOT NULL,
    calls integer DEFAULT 0 NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT classification_budget_days_calls_check CHECK ((calls >= 0))
);

CREATE TABLE classification_work_items (
    id bigint NOT NULL,
    user_id bigint NOT NULL,
    account_id bigint NOT NULL,
    transaction_id bigint NOT NULL,
    transaction_updated_at timestamp with time zone NOT NULL,
    state text DEFAULT 'pending'::text NOT NULL,
    available_at timestamp with time zone DEFAULT now() NOT NULL,
    locked_until timestamp with time zone,
    attempts integer DEFAULT 0 NOT NULL,
    guidance text,
    guidance_digest text,
    last_error text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    kind text DEFAULT 'auto'::text NOT NULL,
    job_id bigint,
    task_id text,
    CONSTRAINT classification_work_items_attempts_check CHECK ((attempts >= 0)),
    CONSTRAINT classification_work_items_kind_check CHECK ((kind = ANY (ARRAY['auto'::text, 'manual'::text]))),
    CONSTRAINT classification_work_items_manual_shape CHECK ((((kind = 'auto'::text) AND (job_id IS NULL) AND (task_id IS NULL)) OR ((kind = 'manual'::text) AND (job_id IS NOT NULL) AND (task_id IS NOT NULL) AND (task_id <> ''::text)))),
    CONSTRAINT classification_work_items_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'processing'::text])))
);

CREATE SEQUENCE classification_work_items_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE classification_work_items_id_seq OWNED BY classification_work_items.id;

ALTER TABLE ONLY ai_categorization_verdicts ALTER COLUMN id SET DEFAULT nextval('ai_categorization_verdicts_id_seq'::regclass);

ALTER TABLE ONLY classification_analysis_jobs ALTER COLUMN id SET DEFAULT nextval('classification_analysis_jobs_id_seq'::regclass);

ALTER TABLE ONLY classification_analysis_verdicts ALTER COLUMN id SET DEFAULT nextval('classification_analysis_verdicts_id_seq'::regclass);

ALTER TABLE ONLY classification_work_items ALTER COLUMN id SET DEFAULT nextval('classification_work_items_id_seq'::regclass);

ALTER TABLE ONLY ai_categorization_verdicts
    ADD CONSTRAINT ai_categorization_verdicts_pkey PRIMARY KEY (id);

ALTER TABLE ONLY classification_analysis_jobs
    ADD CONSTRAINT classification_analysis_jobs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY classification_analysis_verdicts
    ADD CONSTRAINT classification_analysis_verdicts_job_key UNIQUE (job_id, merchant_key);

ALTER TABLE ONLY classification_analysis_verdicts
    ADD CONSTRAINT classification_analysis_verdicts_pkey PRIMARY KEY (id);

ALTER TABLE ONLY classification_budget_days
    ADD CONSTRAINT classification_budget_days_pkey PRIMARY KEY (day);

ALTER TABLE ONLY classification_work_items
    ADD CONSTRAINT classification_work_items_pkey PRIMARY KEY (id);

CREATE UNIQUE INDEX classification_analysis_jobs_active_user_idx ON classification_analysis_jobs USING btree (user_id) WHERE (state = ANY (ARRAY['running'::text, 'paused'::text]));

CREATE INDEX classification_analysis_jobs_due_idx ON classification_analysis_jobs USING btree (state, locked_until, updated_at, id);

CREATE INDEX classification_analysis_verdicts_user_key_idx ON classification_analysis_verdicts USING btree (user_id, merchant_key, updated_at DESC, id DESC);

CREATE INDEX classification_work_items_account_due_idx ON classification_work_items USING btree (user_id, account_id, state, available_at, id);

CREATE UNIQUE INDEX classification_work_items_auto_unique ON classification_work_items USING btree (user_id, transaction_id) WHERE (kind = 'auto'::text);

CREATE INDEX classification_work_items_manual_job_idx ON classification_work_items USING btree (job_id, state, id) WHERE (kind = 'manual'::text);

CREATE UNIQUE INDEX classification_work_items_manual_unique ON classification_work_items USING btree (job_id, task_id) WHERE (kind = 'manual'::text);

CREATE INDEX classification_work_items_transaction_idx ON classification_work_items USING btree (transaction_id);

CREATE UNIQUE INDEX uq_ai_categorization_verdicts_user_merchant ON ai_categorization_verdicts USING btree (user_id, merchant_key);

ALTER TABLE ONLY ai_categorization_verdicts
    ADD CONSTRAINT ai_categorization_verdicts_category_id_fkey FOREIGN KEY (category_id) REFERENCES categories(id);

ALTER TABLE ONLY ai_categorization_verdicts
    ADD CONSTRAINT ai_categorization_verdicts_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id);

ALTER TABLE ONLY classification_analysis_jobs
    ADD CONSTRAINT classification_analysis_jobs_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY classification_analysis_verdicts
    ADD CONSTRAINT classification_analysis_verdicts_category_id_fkey FOREIGN KEY (category_id) REFERENCES categories(id) ON DELETE SET NULL;

ALTER TABLE ONLY classification_analysis_verdicts
    ADD CONSTRAINT classification_analysis_verdicts_job_id_fkey FOREIGN KEY (job_id) REFERENCES classification_analysis_jobs(id) ON DELETE CASCADE;

ALTER TABLE ONLY classification_analysis_verdicts
    ADD CONSTRAINT classification_analysis_verdicts_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

ALTER TABLE ONLY classification_work_items
    ADD CONSTRAINT classification_work_items_account_id_fkey FOREIGN KEY (account_id) REFERENCES accounts(id) ON DELETE CASCADE;

ALTER TABLE ONLY classification_work_items
    ADD CONSTRAINT classification_work_items_job_id_fkey FOREIGN KEY (job_id) REFERENCES classification_analysis_jobs(id) ON DELETE CASCADE;

ALTER TABLE ONLY classification_work_items
    ADD CONSTRAINT classification_work_items_transaction_id_fkey FOREIGN KEY (transaction_id) REFERENCES transactions(id) ON DELETE CASCADE;

ALTER TABLE ONLY classification_work_items
    ADD CONSTRAINT classification_work_items_user_id_fkey FOREIGN KEY (user_id) REFERENCES users(id) ON DELETE CASCADE;

