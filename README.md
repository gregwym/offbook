# Offbook

Self-host your personal finances with Go, PostgreSQL and React. Connect institutions through Plaid, review transactions, track budgets and goals, and check holdings and net worth. Share selected account balances or activity with your household.

Offbook [checks active Plaid connections hourly](docs/ops/scheduled-jobs.md). If your bank has no new transactions ready, Offbook checks again on the next pass. You can still sync manually. The schedule does not force a bank update.

Your database runs on infrastructure you control. Optional bank connections, pricing and cloud AI can send requests outside your instance. Review [PII isolation](docs/ADR/0003-pii-isolation-table.md) and [statement extraction and consent](docs/ADR/0019-ai-assisted-statement-import.md) before enabling integrations.

[Vision and near-term plan](docs/ROADMAP.md) · [Issues](https://github.com/gregwym/offbook/issues) · [Milestones](https://github.com/gregwym/offbook/milestones)

## Quick start

For a fresh local checkout with Docker Compose, copy the example once. Set `SESSION_SECRET` in `.env` to a fresh value generated with `openssl rand -hex 32`. Keep it private and stable. Leave optional providers unset to start manually.

```sh
cp -n .env.example .env
# Set SESSION_SECRET before starting.
docker compose up --build
```

Open [Offbook](http://localhost:5173) to set up the first administrator. Check [backend health](http://localhost:8000/api/v1/health). The default Compose stack publishes ports on the host. Use it on a trusted development network.

## Import bank and credit card transactions

In **Accounts**, open **Import** for the account on the statement. Choose a CSV and preview it. Match the date, description and signed amount, or choose separate debit and credit columns. Check a purchase and a refund against the original file before saving.

Offbook reads UTF-8 CSVs with or without a byte-order mark. A report can start with a short title or account summary above the column headings. If it starts with a recognizable transaction, the mapping form numbers the columns from left to right and keeps the first payment. Numbered columns work with both signed amounts and split debit and credit amounts.

## Connect an MCP client to Offbook

During iteration, connect OpenBot directly to the Streamable HTTP endpoint at `/api/v1/mcp`. Check the assistants assigned to the connection first. Every assigned assistant can use **all current and future unified tools**, including deletion and ledger writes, without a gateway prompt. Leave shared read-only connections unchanged. In **Settings → MCP access**, create a unified key and copy it once into the intended connection’s private `Authorization` header as `Bearer <key>`. Never paste a key into chat.

Refresh the client’s tool list when upgrading. Unified now publishes four tools. Use each previous name as an `action` and put its arguments in `input`. A client that calls the old name directly gets an error. The separate report and debug keys keep their original names and read-only permissions.

| Tool | Actions | Access |
| --- | --- | --- |
| `records` | Accounts, transactions, categories, planning, preferences, advisor and multi-record changes | Read and write |
| `reports` | Personal and household reports, dashboard, dated balances, prices and positions | Read |
| `sources` | Saved and current Plaid data, sync diagnostics and uploaded statement batches | Read |
| `ledger` | Reconciliation, transfer links, corrections, receipts, reversals and filling missing bank originals | Read and write |

For example, call `sources` with the following arguments to inspect a statement batch. Replace the sample account ID with one from `records` using `{"action":"read_accounts"}`. Upload statements through the web app. Use `read_plaid_originals` for saved bank records. Two actions contact Plaid directly. Use `read_plaid_source` in `sources` for a live read and `refill_plaid_originals` in `ledger` to preview or fill missing originals.

```json
{"action":"read_imports","input":{"view":"jobs","account_id":42}}
```

Each tool lists its actions in the schema. Send `{"action":"read_imports","describe":true}` to see the action’s input schema without running it. Check the action’s own annotations. A grant to a mixed tool includes every write in that tool. Confirm each change with the owner before writing. Require separate approval for deletions. The direct endpoint has no confirmation screen.

### Editing a group of records

Call `records` with `{"action":"read_records","input":{"table":"savings_goals"}}` to discover writable fields. Add an `id` to read the selected row. The [field inventory](docs/ADR/0029-unified-record-actions.md) covers the available tables and exclusions. The following read-only example previews a target change.

```json
{"action":"read_record_preview","input":{"edits":[{"table":"savings_goals","action":"update","id":17,"fields":{"target_amount":"500.00"}}]}}
```

Use strings for every field value, including amounts, dates, booleans and referenced IDs. Omit the row ID on create. Supply the ID and omit fields on delete. After approval, pass the same edits, the returned `digest` and a unique `operation_id` to `records` with action `apply_records`. Domain checks can still reject a batch during application. Check `ledger` with `read_correction_receipt` before retrying a lost response. Reuse the operation ID only for an identical retry.

For a record receipt, call `ledger` with `read_record_undo` and `undo_of` set to the receipt ID. After separate approval send `undo_records` with that ID, the new digest and a fresh operation ID. Later changes can prevent reversal. Bank recovery uses the dedicated actions below so posting and matching commit together.

### Account and ledger actions

The action names below are passed inside the corresponding tool.

Account writes are `create_account`, `update_account`, `report_balance`, `confirm_difference` and `delete_account`. Use a display label and at most the four-digit suffix. Keep the account holder, full account number, routing number and address in the web app. Deletion hides the account. It does not disconnect a bank.

Enter signed amounts as decimal strings. A nonzero opening balance on a new account or the first manual report can establish the opening. Use `report_balance` only for manual accounts. Later reports leave the ledger unchanged. Read `read_reconciliation`, resolve missing or duplicate entries first, then copy the latest eligible checkpoint's `asset_id`, `observation_id`, `current` and `difference` with the account ID to `confirm_difference`. A newer report requires a fresh review. These five actions have no correction receipt. If a response is lost, read the account or reconciliation history before requesting another write.

Use `create_transaction` for a manual cash flow in the account currency. Pass a signed decimal string and a `transaction_date` in YYYY-MM-DD format. For an unpaired flow, use `edit_transaction` for labels, visibility and notes, `revise_transaction` for amounts or dates, and `delete_transaction` for a separately confirmed soft deletion. Bank sync may replace bank values or bring a deleted row back. Check `read_transactions` before retrying any of these actions. They have no correction receipt.

Use `split_transaction` to replace an unpaired flow’s category allocations. Send same-sign amounts totaling the parent exactly, or an empty array to clear. Use `review_transactions` to set or clear review marks. With `bulk_edit_transactions`, select one category or visibility change. Category changes skip split parents. Keep the returned `undo` list and pass it unchanged to `undo_bulk_edit`. Undo skips rows edited since the batch, including rows whose splits you added, replaced or cleared. See `TestMCPUnified_EntryActions`.

Check `read_history` with `view: "transfer_candidates"`. Pass `transaction_id_a` and `transaction_id_b` to `confirm_transfer` to link the two flows or `dismiss_transfer` to stop suggesting that pair. Dismissing a suggestion leaves existing links alone. To remove a link, check the partner with `read_transactions` and pass either flow’s `transaction_id` to `unlink_transfer`. If a response is lost, check the links or `transfer_dismissals` before retrying. See `TestMCPUnified_TransferActions`.

For a spending breakdown call `read_transactions` with `spending: true`. The decimal string `spend_total` covers all matching pages. Filter by merchant, category and its subcategories, or request uncategorized entries. For investment activity use `group_trades: true` outside spending and single-asset views. A matched trade counts once toward the page size and returns both legs. On the personal dashboard and household insights, `view: "top_merchants"` accepts a positive `limit` (default 10, capped at 50).

For an existing checking, savings or credit card account, preview a history read by calling `ledger` with `{"action":"refill_plaid_originals","input":{"account_id":42}}`. Replace 42 with your account ID. It uses an active connection with an existing Transactions subscription. Direct connections use the account’s Plaid ID and quote currency. If there is a relink record, the account and any recorded currency must agree, and relinked history must be verified. Check the counts and repeat with the same account and the returned `preview` value in `input` to apply an approved refill. If the matches or originals changed, preview again. After a lost response, preview before retrying. The operation uses its own pagination cursor. It leaves normal sync progress and ledger entries alone.

In **Transactions → Plaid sources**, expand an entry to see the original payload. A bank description retrieved later appears separately with its receipt time on the same record. Older entries without an archive can receive their first original when a single provider record matches. Some banks omit descriptions or no longer return older activity. MCP returns counts for the refill and omits the original description from live and saved records.

To check a discrepancy without changing the ledger, call `read_plaid_preview`. Supply an Offbook account ID and inclusive `from` and `to` dates in YYYY-MM-DD format. Set `archived_history: true` to preview eligible retired bank history. Both modes use saved records only. Bank sync, preview and archived recovery read the original decimal amount. If a bank amount is missing or cannot fit the ledger exactly (12 integer places and 18 decimal places), sync records a row error and continues with the other transactions. Preview excludes that record and archived recovery skips it.

Call `read_correction_preview` to check a proposed correction without writing. Pass `items` such as `[{"action":"offset","transaction_id":41},{"action":"withdraw_adjustment","transaction_id":42}]`. Use your own transaction IDs. An offset keeps the posted flow and projects an opposite adjustment on the same day in the same asset. A withdrawal projects removal of a system adjustment. Select unpaired rows in active accounts. A Plaid flow must still match its saved source. One invalid selection stops the whole preview.

To check a missing bank entry, find its saved ID with `read_plaid_originals` and `unbooked_only: true`. Pass `items: [{"action":"recover_source","source_id":73}]` to `read_correction_preview`, using your own source ID. This previews a settled bank record awaiting review from the verified current account or its uniquely matched retired replacement. It can project a movement on an already covered day even if the matching draft is gone. It never changes the opening or the automatic history cutoff. Check the signed delta and any category, hidden or reviewed flags. The source timestamp in `updated_at` is when Offbook first saw that version.

Pending replacements, superseded or cancelled originals, resolved matches and possible duplicates block the preview. This includes a flow of the same signed amount on the same day in that account, even after deletion. The preview explains the first blocking check for an owned original, such as an earlier decision to treat it as new or a match to a ledger entry. Preview each original separately to check a rejected group. A pending review label alone does not establish that an entry is missing. Neither posting offsets nor withdrawing adjustments can insert a bank entry.

To post selected originals, preview only `recover_source` items. Review the accounts, dates, signed amounts and rule effects. Send `recover_bank_entries` the exact `digest` and `lines` plus a unique `operation_id`. Check `read_correction_receipt` with that operation ID if the response is lost. Retrying the same request returns the same receipt. A new operation ID cannot post a booked source again.

To undo the entire recovery, preview its receipt ID with `undo_of` alone. Submit that ID, the new digest and lines and a fresh operation ID to `undo_correction` after separate confirmation. An edit, split, pairing, active offset or changed source can block the whole group. If the receipt shows `needs_review`, check the current ledger and bank evidence. Reversal keeps the originals and marks the entries as undone. Bank sync and error retry skip the same ID and any replacement the bank has linked to it. If the bank changes the ID without ever linking it, check the new entry separately. Verify the selection before undoing it because the deleted entries still block a new recovery.

Check the signed changes, posted quantities and quantities including pending activity per account and asset. These are ledger sums. Compare with the separately dated report when available. A missing report is `null` and a reported zero is `"0"`. The net worth change holds the current unit price fixed in your primary currency. A missing or stale price leaves the value change unknown. The digest identifies this preview, including its evidence and prices. A fresh balance report can change it even at the same quantity. Previewing grants no approval.

To correct an existing bank or card opening, first reconcile any missing or disputed activity with the original records. Check every line of the first statement and independently confirm its dates and signed totals. For example, a card balance of −12 followed by a charge of −19 closes at −31. Send this example shape to `read_correction_preview` with your own transaction ID and amounts.

```json
{"items":[{"action":"revise_opening","transaction_id":51,"statement":{"from":"2026-09-01","through":"2026-09-15","opening_amount":"-12","closing_amount":"-31"}}]}
```

Use plain decimal strings in the account currency. The opening precedes activity on `from`. The closing includes posted activity through `through`. Offbook checks the arithmetic against the ledger. It cannot verify the statement or detect missing transactions that cancel each other out. The period must include the earliest activity, begin no later than the first observation and contain at least one posted flow. Resolve pending activity and adjustments within the period first. Compare later reports separately.

Submit the exact lines and digest with a unique `operation_id` to `revise_opening` to move the existing opening to `from` and set its amount. For a confirmed zero, preview the `withdraw_opening` action with `opening_amount` set to `"0"` and use the separate `withdraw_opening` deletion tool. Missing evidence cannot authorize deletion. Review the affected historical balances before approving. Both operations preserve observations. Check `read_correction_receipt` after a lost response. To reverse the whole group, preview `undo_of` and submit that ID with the new lines, digest and a fresh operation ID to `undo_correction`. A receipt marked `needs_review` requires checking the opening and its evidence again.

To post offsets, preview only `offset` items. Send `apply_correction` a unique `operation_id` and the returned `digest` and `lines` unchanged. Compare the accounts, dates, assets, signed amounts and sources with the preview before approving. The entire selection must still match. An offset preserves the original entry and changes balances and net worth from its date. It does not remove a purchase from spending.

To reverse all offsets in a receipt, call `read_correction_preview` with just `undo_of` set to its receipt ID. Check the new totals. Send `undo_correction` that `undo_of`, the new digest and lines and a new operation ID. This removes only the unchanged offsets on that receipt. If an entry or its source changed, check `read_reconciliation`. Its optional `adjustments_to_review` lists affected offset transaction IDs for the account, asset and offset dates, even when the checkpoint page is empty.

To remove a mistaken adjustment, inspect its current details and original evidence, then preview only `withdraw_adjustment` items. Submit the exact lines, digest and a unique operation ID to `withdraw_adjustments`. This separate deletion permission covers posted, unpaired system adjustments outside import jobs. It can remove a stale offset after you verify an institution correction or cancellation. A mixed preview is for comparison only.

The original offset receipt shows `withdrawn_by` on the selected change. To restore the same rows including their notes, preview the withdrawal receipt with `undo_of` and approve `undo_correction` with the new lines and digest. A replacement adjustment for the same observation or changed supporting evidence blocks restoration. Check the remaining discrepancy before approving. Restoring a stale offset can bring back the review warning.

Use `read_correction_receipt` with either an `operation_id` (to check a lost response) or a `receipt_id`. It returns your recorded changes and any reversal link. A missing receipt can mean work is still in progress. Check again before retrying. Retry an identical request with its original operation ID. If `needs_review` is true, recheck both entries and current source evidence. Corrections never follow a changed or cancelled source automatically. See [offsets and reversal](docs/ADR/0027-ledger-offsets.md).

Under **Manage read-only report and debug keys**, existing clients keep their original tools. Replace or revoke each key independently. To disconnect, revoke the unified key in Settings and remove it from the client. Removing gateway permissions alone leaves direct keys active. See [MCP credential boundaries](docs/ADR/0025-unified-mcp.md).

## Development options

### Dev Docker with live reload

The backend runs under [Air](https://github.com/air-verse/air) and the frontend runs the Vite dev server. Both containers mount the source and reload edits automatically.

```bash
docker compose -f docker-compose.yml -f docker-compose.dev.yml up
```

**Prerequisite (Colima/Podman/Docker Desktop):** the VM needs ≥4 GiB or the backend's first cold compile will be OOM-killed. For Colima:

```bash
colima stop
colima start --memory 4 --save-config
```

See [Colima setup](docs/dev/colima.md) for details. On Docker Desktop or Podman Desktop, adjust the VM memory in the app.

### Native development

For faster Go rebuilds, run the backend and frontend on the host and keep Postgres in Docker.

```bash
docker compose up -d postgres                  # Postgres only
(cd backend && make dev)                       # Go server on :8000
(cd frontend && pnpm install && pnpm dev)      # Vite on :5173
```

In `backend`, run `make smoke` to start the server and wait for `/api/v1/health`. Use `make stop` to stop it by port. See [AGENTS.md](AGENTS.md) for test commands.

### Accessing from another device on your LAN (phone, tablet)

On a trusted LAN, find the host address first. Both Docker options bind to all interfaces by default.

```bash
ipconfig getifaddr en0    # macOS: prints e.g. 192.168.x.x
```

Then open `http://<that-ip>:5173`. The first connection may trigger a macOS firewall allow prompt.

For native development, run `pnpm dev --host 0.0.0.0` in `frontend`.

## Prebuilt images for an x86-64 NAS

Production hotfixes and batch releases publish both Linux/amd64 images.
Ordinary changes on `main` can be ahead of the released images. Wait for
**Publish latest image pair** to verify both tags in the release run before pulling.

```sh
docker pull ghcr.io/gregwym/offbook-backend:latest
docker pull ghcr.io/gregwym/offbook-frontend:latest
```

Use these image names in the matching Compose services. The frontend forwards
`/api/` to `backend:8000`. Keep that service name, PostgreSQL, its data volume,
and your existing production settings. After an update, check the commit at
`/api/v1/health` against the successful [CI run](https://github.com/gregwym/offbook/actions/workflows/ci.yml).

The registry updates the two tags sequentially. Pull after the release job
has verified both. With the default Compose pull policy, `docker compose up`
can also pull a newer `latest` image. To pin or restore a release, choose the two
`sha-<full-commit>` tags from the same successful run, or use the corresponding
`image@sha256:…` references from its summary.

## Project guides

- [Development](AGENTS.md), [browser tests](docs/QA.md) and [release checks](docs/dev/agent-communication-protocol.md)
- [Architecture](docs/ARCHITECTURE.md), [decisions](docs/ADR/) and [database schema](docs/db/schema.md)
- [Plaid setup](docs/ops/plaid-production.md), [scheduled jobs](docs/ops/scheduled-jobs.md) and [monitoring](docs/ops/monitoring.md)
- [Deployment and rollback](docs/ops/deploy-rollback.md), [backups and restore](docs/ops/backup-restore.md) and [Tailscale](infra/tailscale/README.md)
