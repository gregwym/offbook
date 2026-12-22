# Scheduled Jobs

Offbook runs periodic maintenance in-app via a single job runner
(`internal/service/jobs`, [ADR-0020](../ADR/0020-in-app-job-runner.md)).

## Jobs that run in-app

| Job | Interval | What it does |
|---|---|---|
| `household-purge` | daily | Seals in-grace member rows whose grace window elapsed and removes their `account_shares` (privacy promise, ADR-0007). Idempotent. |
| `price-refresh` | daily | Refreshes prices/FX for users who opted in via Settings (ADR-0014 §3). |
| `ingestion-jobs-purge` | daily | Reclaims abandoned AI-import staging payloads: an `ingestion_jobs` row left at `status='extracted'` past the retention window (7 days) has its staged `extraction` JSONB nulled and moves to a terminal `failed` state. The audit row survives (append-only). |
| `plaid-transaction-sync` | hourly, starting 3 minutes after boot | Checks active connections for accounts, bank transactions, holdings and investment transactions under the [existing product rules](plaid-production.md#connecting-an-institution). Skips busy connections and those awaiting reauthorization. Retries temporary failures on the next pass. See [ADR 0033](../ADR/0033-hourly-plaid-sync.md). |
| `database-backup` | daily, with `BACKUP_DIR` set | Writes a dump and keeps the newest 14. See [backup and restore](backup-restore.md). |
| `disk-space-check` | every 6h | Alerts when free disk space on `DISK_CHECK_PATH` (default `/`) drops below `LOW_DISK_THRESHOLD_PCT` (default 10%). |

Automatic classification has no schedule. A worker looks for new transactions after each sync, import or edit and at startup, and keeps its progress in `classification_runs`. `AI_CATEGORIZE_DAILY_BUDGET` limits its requests per UTC day. See [ADR 0043](../ADR/0043-one-classification-flow.md).

When Plaid is configured, look for `[job] plaid-transaction-sync: registered interval=1h0m0s initial_delay=3m0s` at startup. This confirms the schedule. The outcome below is logged separately after each run.

## How to see when a job last ran

Every run logs one line with a `[job]` prefix — outcome and duration on success,
`FAILED` with the error on failure:

```
[job] household-purge: ok in 12ms — purged 2 members, removed 3 account_shares
[job] household-purge: ok in 8ms — nothing to purge
[job] price-refresh: ok in 1.4s — refresh pass complete
[job] household-purge: FAILED after 40ms: purge: <error>
```

A failure also emits a distinct alert line and, when a notifier is configured
(#360, see `docs/ops/monitoring.md`), a real push notification via ntfy and/or
a generic webhook:

```
[job][ALERT] offbook job failed: household-purge: purge: <error>
```

Set `NOTIFY_NTFY_URL` and/or `NOTIFY_WEBHOOK_URL` to enable real delivery;
neither set means alerts are logged only. Alerts are throttled per-subject
(`NOTIFY_THROTTLE_MINUTES`, default 360) so a repeatedly failing job pages once
per window, not every run.

### Reading the logs

```sh
docker compose -p offbook-prod logs backend | grep '\[job\]'
```

With `make dev` the same lines go to `/tmp/offbook-server.log` (`command make logs`).

## Running a job manually

Two jobs also have standalone CLIs for an out-of-band run (the in-app jobs don't
replace them):

```sh
cd backend && go run ./cmd/household-purge

# AI-staging purge — dry-run by default; --apply to execute:
cd backend && go run ./cmd/ingestion-jobs-purge                     # dry run
cd backend && go run ./cmd/ingestion-jobs-purge --apply             # purge
cd backend && go run ./cmd/ingestion-jobs-purge --retention-days 14 # custom window
```

## Failure handling

A failure or panic in one run is logged and sent as an [alert](monitoring.md). It stops neither the server nor the other jobs, and the next run tries again.
