# Offbook

Self-host your personal finances with Go, PostgreSQL and React. Connect institutions through Plaid, review transactions, track budgets and goals, and check holdings and net worth. Share selected account balances or activity with your household.

Offbook [checks active Plaid connections hourly](docs/ops/scheduled-jobs.md). If your bank has no new transactions ready, Offbook checks again on the next pass. You can still sync manually. The schedule does not force a bank update.

Your database runs on infrastructure you control. Optional bank connections, pricing and cloud AI can send requests outside your instance. Review [where private details live](docs/ADR/0046-private-fields-with-their-rows.md) and [statement extraction and consent](docs/ADR/0019-ai-assisted-statement-import.md) before enabling integrations.

[What Offbook is for](docs/ROADMAP.md) · [Issues](https://github.com/gregwym/offbook/issues) · [Milestones](https://github.com/gregwym/offbook/milestones)

## Quick start

For a fresh local checkout with Docker Compose, copy the example once. Set `SESSION_SECRET` in `.env` to a fresh value generated with `openssl rand -hex 32`. Keep it private and stable. Leave optional providers unset to start manually.

```sh
cp -n .env.example .env
# Set SESSION_SECRET before starting.
docker compose up --build
```

Open [Offbook](http://localhost:5173) to set up the first administrator. Check [backend health](http://localhost:8000/api/v1/health). The default Compose stack publishes ports on the host. Use it on a trusted development network.

## Install on a phone

Open your Offbook address in the phone's browser, then add it to the home screen. On an iPhone, use Safari: **Share**, then **Add to Home Screen**, and leave **Open as Web App** on if it is shown. On Android, use Chrome: **Add to Home screen** in the menu, which needs an HTTPS address. Offbook then opens full screen with its own icon. You may have to sign in there once, even if the browser is signed in. It still needs a connection to your server.

## Import bank and credit card transactions

In **Accounts**, open **Import** for the account on the statement. Choose a CSV. **Preview** first tries to match the columns and transaction activities on the Offbook server. If that is not enough and the screen lists an AI provider, Preview lets Offbook send that provider the column headings and every line with a date. A line goes with all of its columns, because any of them can say what happened. Columns with account numbers, card numbers or contact details are left out, and long numbers and email addresses in the others are removed. The AI tells what the columns and activities mean, which column or code gives the currency, whether a new symbol is a stock or a fund, and which two symbols are one security that was renamed. Every date, amount and unit still comes from the file. Choose **Map columns locally** to skip AI.

When the meaning of a line is unclear (for example the same `Dividend` label covers a reinvested purchase on one line and cash on another), the preview keeps the original line visible and offers an **Activity** choice right in the preview. Choosing it re-checks the file's original dates, amounts and units and updates the preview without another AI call. In an investment account, money whose activity nobody can read keeps the file's own word. You can change it or import it as it is. **Import** saves only the checked result and never asks AI again.

If a column is unclear, compare the first two rows next to the headings. Match the date, description and signed amount, or choose separate debit and credit columns. For a trade, use the cash that changed hands after fees. The preview starts with the result: how many entries are new, how many are in your ledger already, whether today's balances change and what is left for you to decide. When it says **Nothing to decide**, you do not have to compare it with the file. If a column was read wrong, open **Something read wrong?** below the table and use **Edit columns**.

A new symbol needs an asset type. Offbook uses the type printed in the file, one existing holding with that symbol, or what the AI read, which is marked and can be changed. Without any of them it asks once in the preview, and **Import** waits until you choose.

When a company changes its ticker, a file can show a purchase under the old symbol and the sale under the new one. If the AI recognizes the two, and one of them would end below zero alone, the preview says **OLD is now NEW** and saves them as one asset. **Keep apart** undoes that. A security that the file sells below zero for any other reason is listed as a question, which does not hold back the import.

A line that moves neither money nor units, such as a notice or a tax of 0.00, is a note. It is folded and not imported. When your bank lists an order in parts and the file as one line, or the other way round, Offbook compares the trades of the day as a total. Amounts that differ only by rounding to the cent are the same.

Offbook reads UTF-8 CSVs with or without a byte-order mark. A report can start with a short title or account summary above the column headings and end with notes. A cell that shows only a dash or `N/A` counts as empty. Cells can be separated with commas, semicolons or tabs, and numbers can have a decimal comma if none in the file has a decimal point. A date can have a time of day after it, and an amount can have a currency code. If a file shows another currency than the account's and neither a known heading nor the AI says which one its amounts are in, Offbook asks before it shows a preview. A line that trades an option or another contract is shown with that reason and is not imported. The preview lists each line it cannot read as skipped, with the reason, and the other lines can still be imported. If it starts with a recognizable transaction, the mapping form numbers the columns from left to right and keeps the first payment. Numbered columns work with both signed amounts and split debit and credit amounts.

## Connect an AI assistant

Offbook has an MCP endpoint, so an assistant can read your book and, with a full key, correct it. In **Settings → AI assistant access (MCP)**, create a key, name it after the assistant, and copy it into that client's `Authorization` header as `Bearer <key>`. The endpoint is `/api/v1/mcp` (Streamable HTTP). Never paste the key into a chat. It is shown only once.

A key starts as **Limited**: read-only, and only for the Mine or Household books and data categories you check (Totals, Accounts, Spending, Transactions, Investments, Budgets, Source records). **Full access** works as before and can read, change, undo and refresh everything. Each key's scope summary is shown in the list and can be edited in place; existing keys stay Full access. Each assistant can have its own key; the list shows when each was created and last used. Revoking one stops that key immediately and leaves the others working. See [ADR 0064](docs/ADR/0064-mcp-key-scopes.md).

A client with the key can do everything below without asking again. Offbook has no confirmation step of its own.

| Tool | What it does |
| --- | --- |
| `read` | Reads one view: accounts, entries, reports, household totals, bank originals, import history and more. Without a view it lists them all with their inputs. |
| `change` | Creates, updates or deletes accounts, entries, trades, balance reports, categories, rules, budgets, savings goals and more. A list of edits succeeds or fails together. |
| `undo` | Returns everything one change touched to what it was. Undoing the undo brings the change back. |
| `refresh` | Syncs one bank connection, fetches prices, or fills in originals missing from an account's bank history. |

The `records` view describes every editable table and its fields. This corrects one entry and adds a budget:

```json
{
  "operation_id": "fix-lunch",
  "edits": [
    {"table": "transactions", "action": "update", "id": 41, "fields": {"amount": "-12.50", "category_id": 7}},
    {"table": "budgets", "action": "create", "fields": {"category_id": 7, "period": "monthly", "amount": "400"}}
  ]
}
```

Add `"preview": true` to see the result without keeping it. The answer is a receipt with every row before and after, including balances that followed. If the response is lost, send the same request with the same `operation_id`: it returns the first receipt.

Undo stops when a value has changed again since, and says which one. Account holder names, full account numbers, routing numbers and addresses stay in the web app. How this works and how to extend it is in [ADR 0042](docs/ADR/0042-one-change-path.md).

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
and your existing settings, and turn on [backups](docs/ops/backup-restore.md). After an update, check the commit at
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
- [Deployment and rollback](docs/ops/deploy-rollback.md) and [backups and restore](docs/ops/backup-restore.md)
