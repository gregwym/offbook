# Offbook architecture

Offbook is one family's own books: accounts, transactions, holdings, balances and budgets, kept on one instance that the family runs. This page explains how the parts fit together and where a new one goes. Why each choice was made is in the [decision records](ADR/). The tables and their columns are in the generated [schema](db/schema.md).

## What everything else rests on

1. **The books are the transactions.** The quantity of an asset in an account is the sum of its transactions. `positions` is a stored copy of that sum and can be rebuilt at any time ([ADR 0017](ADR/0017-event-sourced-quantity.md)). A reported balance is evidence to compare with the books. Only the balance of a statement changes them by itself, through the opening and one adjustment per period ([ADR 0051](ADR/0051-statements-settle-balances.md)). Reported vesting is separate evidence by the day it was learned; valuation counts only the vested units and never rewrites the reported total ([ADR 0056](ADR/0056-vesting-evidence.md)).
2. **Amounts are exact.** PostgreSQL `NUMERIC(30,18)`, `shopspring/decimal` in Go and strings in JSON. No floats and no integer cents. The backend does the arithmetic. The frontend turns a string into a number only to show or compare it, in a chart or a budget bar.
3. **What came in is kept as it came in.** Every bank record and every line of a file is a row in `source_records`, with the entry it stands behind. One entry can have several ([ADR 0049](ADR/0049-source-records.md)). What Offbook made of them can change, for example when an import is withdrawn. Reading the same thing twice changes nothing.
4. **The owner's decision is final.** Offbook may use what it worked out as a default, a hint, or something it fills in by itself. It never uses it to refuse, change or undo what the owner entered. Only what cannot be written is refused.
5. **Large changes can be undone.** Bulk edits, rule and Organize runs and everything an assistant changes record what each row was before, and one undo serves them all. An import has its own undo, which also restores balance reports ([ADR 0050](ADR/0050-one-undo.md)). A single edit in the web app is simply edited again.
6. **Deleting hides.** Rows a person owns carry `deleted_at`. Audit rows and history stay.

## The parts

```mermaid
flowchart LR
    web[Web app] --> handler[handler]
    assistant[Assistant] --> mcp[mcpserver · mcptools]
    mcp --> records[records]
    handler --> service[domain services]
    records --> service
    mcp --> service
    bank[Plaid] --> plaid[service/plaid]
    file[Statement] --> ingestion[service/ingestion]
    plaid --> repo[repository]
    ingestion --> service
    service --> repo
    organize[service/organize] --> repo
    organize --> model[service/ai]
    repo --> db[(PostgreSQL)]
```

A call goes one way: **handler → service → repository → database**.

| Package | Does |
|---|---|
| `handler` | Reads a request, calls one service, writes the response. No business rules. |
| `mcpserver`, `mcptools` | The same for an assistant: four tools over views and changes. |
| `service` | Accounts, transactions, trades, imports, reconciliation, budgets, goals and reports. |
| `service/plaid` | Bank connections and sync. |
| `service/organize` | Decides the category of transactions. |
| `service/categorization` | Evaluates the owner's rules, and describes a question to a model. |
| `service/ai` | Speaks to a model: classify, read a statement, list models. |
| `service/ingestion` | Reads files into statement lines. |
| `service/records` | Changes records for an assistant, and undoes any action that left a receipt. |
| `service/household` | Membership, and what a household may see. |
| `service/valuation`, `service/prices` | What holdings are worth, and where prices come from. |
| `service/jobs`, `service/notify`, `backup` | Scheduled work, alerts and database dumps. |
| `repository` | All queries. |
| `router` | Builds every service and registers every route. |

In the frontend, `pages/` put a screen together, `components/<page>/` hold its parts, `hooks/` load and change its data, `store/` keeps what several pages share, `lib/` holds plain functions, and `api/` and `types/` mirror the backend.

## How money gets in

**From a bank.** `service/plaid` reads each connection hourly, or when asked. The files follow the order of the work: `connections.go`, `accounts.go` (which account is this?), `bank_sync.go` and `bank_import.go`, then the `investment_*.go` files. One connection holds an account and a newer one takes over from an older one ([ADR 0045](ADR/0045-one-connection-per-account.md)). A failed row is set aside and the rest is saved ([ADR 0011](ADR/0011-plaid-sync-partial-success.md)).

**From a file.** Every file takes the same way: the upload saves it, the import runner reads it in the background, the owner sees a preview, and confirming saves what was read ([ADR 0019](ADR/0019-ai-assisted-statement-import.md#10-one-pipeline-for-every-file-december-2026)). Offbook parses the original CSV on the server. If it cannot identify the columns, a file with units names no activity, security or money column that it knows, or a file prints another currency without saying whether its money is in it, and the owner opts in, the statement model receives the headings and up to eight redacted rows that show what the file has. It suggests a mapping. Offbook checks that mapping against the file and leaves uncertain fields for the owner. If lines stay open after that, with an activity, an asset type or a security below zero, the model reads every column of every line once, except identifiers, and says what the words mean; code takes each number from the file and checks it ([ADR 0032](ADR/0032-activity-evidence.md)). Saving reuses these answers without calling the model again. A PDF or photo is read once by the model chosen for statements, after the owner agrees; a long one takes several requests ([ADR 0019](ADR/0019-ai-assisted-statement-import.md)). The model also names the lines that two parts of a long statement both listed, and code confirms and leaves them out. Ordinary code then checks for each asset and the cash that the opening plus every row is the closing ([ADR 0057](ADR/0057-stock-plan-statements.md)). Both produce the same statement lines and the same preview. The preview compares each line with the books, whatever source they came from, so a payment seen twice is booked once ([ADR 0032](ADR/0032-activity-evidence.md)). Confirming writes the entries, their evidence and the receipt together.

**Statements settle the balance.** In a bank, card or loan account, the printed opening or the closing balance of a file sets the opening and at most one adjustment between two statements, whatever order they arrive in; a deposit statement's printed opening pins the day before its period, with the account opening derived from earlier entries and any disagreement shown in the preview and reconciliation ([ADR 0051](ADR/0051-statements-settle-balances.md)). A card or deposit statement also shows which entries it does not list, so a purchase the bank sent twice counts once and a checking or savings statement's missing entries are listed ([ADR 0052](ADR/0052-card-statements-find-repeats.md)).

**By hand.** Transactions, trades and balances. Setting a balance adds an adjustment for the difference, so rule 1 still holds.

## How a transaction gets its category

The first source with an answer wins: the category it has, a rule, a bank transfer, how the owner filed the merchant before, a bank category the bank is sure of, a model. Bank sync and imports file what they can as rows arrive, with the same code (`service/filing.go`); Organize goes through it when the owner asks and shows the result for confirmation. A model is only asked what is left, and its answer is kept. See [ADR 0043](ADR/0043-one-classification-flow.md). Once a week Organize also [suggests improvements](ADR/0054-periodic-improvements.md) to the categories, tags and rules.

A transfer is a category and reports leave that category out ([ADR 0036](ADR/0036-transfers-by-category.md)). Categories are shared by the whole instance and administrators edit them ([ADR 0038](ADR/0038-shared-category-catalog.md)).

## Reports for a person and for the household

```
request + ?scope → handler.Books → repository.Book → dashboard, budgets, goals, MCP
```

A `Book` names the accounts whose balances count and those whose transactions may be read, the reporting currency, and whose budgets and goals apply. A report takes a book and does not ask whose it is. A household's book holds only what its members share, so a report cannot show more than that ([ADR 0044](ADR/0044-one-book.md)). An account its owner hid is in neither. `ShownAccounts` is what a person or the AI may read, and `AccountsWithHidden` what syncing and other writes need ([ADR 0059](ADR/0059-hidden-accounts.md)).

The Investments page has one report. It replays the entries of the investment and crypto accounts and splits the change in value into net deposits and gain ([ADR 0055](ADR/0055-portfolio-report.md)).

One instance has many users, and a user is in at most one household. Each account is private, shared for reports, or shared with its transactions. Private is the default. Every row a user owns carries `user_id`.

## An assistant

`read`, `change`, `undo` and `refresh`, with any number of named keys per user, each revocable on its own ([ADR 0060](ADR/0060-named-assistant-keys.md)). Changes go through the same services as the web app, inside one database transaction. A trigger records every row that moved, which gives preview, retry and undo without code for each kind of change. See [ADR 0042](ADR/0042-one-change-path.md).

## Models

Each use (classification, statement reading) names a connection and a model in Settings. A connection speaks one of three protocols: OpenAI-compatible, Claude or Ollama ([ADR 0037](ADR/0037-global-ai-use-cases.md)). Requests are built from named fields. Ordinary code checks each answer before anything is saved.

## Private details and secrets

- Holder name, full account number, routing number and address are in `account_identities`. One screen reads them ([ADR 0046](ADR/0046-private-fields-with-their-rows.md)).
- Bank tokens and AI keys are encrypted ([ADR 0010](ADR/0010-plaid-token-encryption.md)). Passwords, session tokens and assistant keys are stored as hashes.
- SQL logs hold placeholders instead of values. Alerts name a bank and a job, not a person or a record.
- Data leaves the instance only for Plaid, the price sources, the chosen model and the alert address, each of them optional.

## Running it

One backend image, one frontend image and PostgreSQL ([ADR 0041](ADR/0041-one-instance.md)). The backend migrates the database when it starts and, with `BACKUP_DIR` set, dumps it first and every night. Everything on a schedule runs in the backend and is listed in [scheduled jobs](ops/scheduled-jobs.md). See also [backup and restore](ops/backup-restore.md) and [deploy and rollback](ops/deploy-rollback.md).

## Conventions

**HTTP.** Routes are under `/api/v1`. A list is `{"data": [...], "total": n}`, one item is `{"data": {...}}`, and an error is `{"error": "for people", "code": "FOR_CODE"}`. Lists take `limit` (50, at most 200) and `offset`. A day is `2024-01-15` and a moment is RFC 3339. `routes.golden` lists every route, and CI checks that each call in `frontend/src/api` has one.

**Database.** The schema changes only through a numbered file in `backend/migrations`, and only forward ([ADR 0048](ADR/0048-forward-migrations.md)). CI applies all of them to an empty database. A unique rule on a table with `deleted_at` is a partial index that leaves deleted rows out. GORM runs without implicit transactions, so work that writes more than one row opens one.

**Go.** Constructors take what they need. An error the owner can act on is made with `inputError` and shown as it is; anything else is logged and answered in general terms.

**Tests.** Go tests run against a real PostgreSQL, one database per package. The browser journeys in `acceptance/` run against the whole app on a desktop and a phone screen.

## Adding something

| To add | Do this | You get |
|---|---|---|
| A report | Take a `repository.Book` and summarize its `Balances` accounts; list single transactions only from `Listed`. | Personal, household and assistant versions, with sharing respected |
| A reason for a category | Add a step to `Filer.Decide` in `service/filing.go`. | Bank sync, imports, automatic and manual runs |
| A file format | Implement the extractor in `service/ingestion` and register it. | Preview, matching, receipt and undo |
| An AI provider | Add a connection in Settings. A new protocol goes in `service/ai`. | Classification and statement reading |
| A price source | Implement `prices.Provider` and add it to `prices.Providers`; for daily closes, `prices.History` and `prices.Histories`. | Refresh, history and valuation |
| Something an assistant can read | Add a view to `mcptools`. | Its input type is its description |
| Something an assistant can change | Add the table to `records/tables.go` and its trigger to a migration. | Preview, retry and undo |
| Scheduled work | Register a `jobs.Job` in `cmd/server`. | Logs, alerts and no overlapping runs |

## Settings from the environment

| Variable | Needed | Meaning |
|---|---|---|
| `DATABASE_URL` | in production | PostgreSQL address. Elsewhere `APP_ENV` picks a local database. |
| `SESSION_SECRET` | yes | Signs sessions and derives the key for stored AI keys. Changing it signs everyone out and makes stored AI keys unreadable. |
| `FRONTEND_URL` | in production | The address people open. |
| `APP_ENV` | no | `dev` (default), `qa`, `test` or `prod`. |
| `PORT`, `MIGRATIONS_PATH` | no | `8000`, `migrations`. |
| `BACKUP_DIR` | no | Where database dumps go. Empty turns them off. |
| `PLAID_CLIENT_ID`, `PLAID_SECRET`, `PLAID_TOKEN_KEY`, `PLAID_ENV`, `PLAID_REDIRECT_URI` | for banks | See [Plaid in production](ops/plaid-production.md). |
| `ALPHA_VANTAGE_API_KEY` | no | Fills in stock, ETF and fund prices Yahoo did not return: a free key, 25 symbols a day. |
| `AI_CATEGORIZE_BATCH_SIZE`, `AI_CATEGORIZE_CONFIDENCE_THRESHOLD`, `AI_CATEGORIZE_DAILY_BUDGET` | no | Automatic classification: 20 questions a request, saved from 0.6 up, 200 requests a day. |
| `NOTIFY_NTFY_URL`, `NOTIFY_WEBHOOK_URL`, `NOTIFY_THROTTLE_MINUTES`, `LOW_DISK_THRESHOLD_PCT`, `DISK_CHECK_PATH` | no | See [monitoring](ops/monitoring.md). |
| `RECONCILIATION_FLAG_PERCENT_THRESHOLD` | no | How large an unexplained difference must be before an account asks for attention. `0.01` is 1%. |
