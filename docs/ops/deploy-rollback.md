# Deploy and rollback

For the managed NAS, operations deploys a [verified image pair](../../README.md#prebuilt-images-for-an-x86-64-nas) through the existing deployment service. Record both running digests before updating. Check health and the release commit afterwards. Restore the previous pair only after checking it against the database as described in [Check migration compatibility before rolling back](#check-migration-compatibility-before-rolling-back): program version alone is not enough, because the older backend image brings its own migration files and checks them against `schema_migrations` at startup.

## Source-based deployments

The following commands apply to a self-hosted source checkout with the Tailscale overlay. See the [optional update timer](../../infra/auto-deploy/README.md) and [backup and restore](backup-restore.md). Following main can include unreleased work.

## What a normal deploy does

```sh
command make deploy               # dev instance
command make deploy FLAVOR=prod   # prod instance
```

In order:

1. **`ensure-env`** — creates the instance's env file from its `.example` on
   first boot; generates `SESSION_SECRET` if missing (never rotates an
   existing one).
2. **`pre-deploy-backup`** — if Postgres is already running (i.e. this isn't
   first boot), takes a backup *before* touching anything (migration safety,
   [AGENTS.md § Migration Safety](../../AGENTS.md#migration-safety)). A backup failure aborts
   the deploy — don't migrate what you can't restore.
3. **Build + bring up** — `docker compose up -d --build`, stamping the image
   with `GIT_SHA=$(git rev-parse --short HEAD)` (surfaced at `GET /api/v1/health` and
   Settings → About, #310). If the Tailscale sidecar is already up this only
   recreates `backend`+`frontend` (`--no-deps`); first boot brings up the full
   stack and needs `TS_AUTHKEY`/`TS_HOSTNAME` once.
4. **Prune** dangling images (keeps the disk from filling on repeated deploys).
5. **Post-deploy smoke** (#361) — polls `/api/v1/health` *inside* the backend
   container (a container exec, so it works even when no host ports are
   published, i.e. prod) up to 10 times, 3s apart. Passes only when the
   response is `{"data":{"status":"ok","version":"<the SHA just deployed>"}}`.
   On failure: prints what it saw, fires a notifier event via
   `infra/notify/notify.sh` (the #360 ntfy/webhook seam — a no-op if neither
   is configured), and **`make deploy` exits non-zero**.

A deploy that only brings the containers up but never passes the smoke check
is not considered successful — the command fails loudly instead of leaving a
crash-looping or stale backend running silently.

## Triage: a deploy failed

**`make deploy` itself failed (non-zero exit).** Read the last thing it
printed — the recipe stops at the first failing step, so the message tells you
which stage failed:

- *Backup step failed* — Postgres came up but `pg_dump` errored. Check disk
  space (`df -h`) and `docker compose ... logs postgres`. The deploy did not
  proceed; nothing changed.
- *Build/compose step failed* — a Docker build error or a container that
  exited immediately. `docker compose -p <project> logs backend` /
  `... logs frontend` for the stack trace. Nothing was pruned or smoke-tested;
  the previous containers are still whatever they were before this attempt
  (compose leaves the prior container running until the new one is healthy
  enough to replace it, but an outright build failure means no new container
  was even created).
- *Post-deploy smoke failed* — containers came up but `/api/v1/health` never reported
  the new SHA within ~30s. Most common causes: a migration panicked on boot
  (`docker compose ... logs backend` — look for a migration error before the
  HTTP server starts), the backend is crash-looping, or a config value is
  missing/wrong for this environment. This is the case to roll back from (see
  below) if triage doesn't turn up a quick fix.

**Auto-deploy timer fired and failed.** It notifies
(`infra/notify/notify.sh`) with the same detail and leaves the previous
build running — the timer is self-healing by design (see
[`infra/auto-deploy/README.md`](../../infra/auto-deploy/README.md) § Notes):
a failed build doesn't advance "what's deployed," so the next tick just
retries the same commit. If a bad commit landed on `main`, retrying won't
help; fix forward on `main` or roll back the *instance* to the last good SHA
(below) while `main` is fixed.

## Rollback: pin to a known-good commit

Before rolling back, check that the older backend can start against the current
database (see [Check migration compatibility before rolling back](#check-migration-compatibility-before-rolling-back)).
That applies to a NAS image pair as well as to a source checkout.

Compose builds from the working tree, so "run an older build" is "check out an
older commit, then deploy" — `command make deploy` supports this directly via
`GIT_REF`:

```sh
command make deploy GIT_REF=<sha-or-tag> [FLAVOR=prod]
```

This:

- Fetches `origin` and verifies `GIT_REF` resolves to a known commit (fails
  loudly if it's an unfetched remote-only ref — run `git fetch origin` by hand
  if needed).
- Refuses if the deploy checkout has uncommitted changes (a rollback should
  never silently fold in local edits).
- Prints a reminder to pause the auto-deploy timer, then checks out `GIT_REF`
  and runs the normal deploy sequence above (backup → build → smoke) against
  that commit.

**Pause auto-deploy first if it's installed for this flavor**, or the timer's
next tick will see `origin/main` has moved past `GIT_REF` and fast-forward
right back:

```sh
systemctl --user disable --now offbook-deploy@<flavor>.timer   # dev or prod
```

Re-enable it once `main` is fixed and you're ready to track it again:

```sh
systemctl --user enable --now offbook-deploy@<flavor>.timer
```

**Returning to latest** after the incident is resolved: check out `main` again
and deploy normally.

```sh
git checkout main && git pull --ff-only && command make deploy [FLAVOR=prod]
```

### Check migration compatibility before rolling back

The backend runs database migrations on every startup, before it serves HTTP
(`backend/cmd/server/main.go` calls `db.RunMigrations` when `MIGRATIONS_PATH` is
set). Compose sets `MIGRATIONS_PATH=/app/migrations`, and the
`backend/Dockerfile` copies that build's `backend/migrations` directory there.
`RunMigrations` (`backend/internal/db/migrate.go`) hands the directory to
golang-migrate's `Up()`. That fails if the database is already past the last
migration file in the directory, and the process exits instead of becoming
healthy.

For example, in an isolated PostgreSQL 16 check, `330f853` carries migrations
through 70 and `6a7c012` through 71. With the database at version 71, the
`330f853` server started with its own migrations exits with
`migrations: migrate up: no migration found for version 71`. The same server
started with `6a7c012`'s complete migrations directory starts and answers
`GET /api/v1/health` with HTTP 200. The database stays at version 71, not
dirty, and its data is unchanged. This works only because migration 71 is
additive and the older code still reads and writes that schema.

Do these read-only checks first:

1. **Read the applied migration state.** For a Compose-managed instance (dev
   uses project `offbook`, database `offbook_dev`; prod uses `offbook-prod`,
   `offbook_prod`):

   ```sh
   docker compose -p offbook-prod exec -T postgres \
     psql -U offbook -d offbook_prod -Atc 'SELECT version, dirty FROM schema_migrations;'
   ```

   It prints one row such as `71|f`. Note the version and confirm `dirty` is
   false. A dirty or missing state is not a rollback starting point.

2. **Read the target backend's full migration set.** Do not assume it from the
   program version or image tag. For an image chosen to restore:

   ```sh
   docker run --rm --entrypoint sh <backend-image-ref> -c \
     'ls /app/migrations/*.up.sql | sort | tail -1'
   ```

   For a source commit, inspect that commit's own `backend/migrations`
   directory, for example with
   `git ls-tree --name-only <commit> backend/migrations/`, and take its highest
   `NNNNNN_*.up.sql` filename prefix.

3. **Match the two and check the data contract.** The target backend can start
   directly against the database only when:

   - `dirty` is false and its complete migrations directory's highest version
     equals the database's `schema_migrations` version, so startup `Up()` finds
     the current version and has nothing to apply; and
   - the older program is compatible with the existing tables and data (it
     does not expect a dropped or renamed column, or a changed format).

   If the target directory has a **higher** version than the database, its
   startup would apply those pending migrations. Do not assume an unapplied
   update belongs with a rollback; stop and treat that as a different change
   that needs its own verification. If it is **lower**, the old backend cannot
   start against the database as shipped.

4. **When the old backend's own directory is too old but the old code is still
   schema-compatible**, the candidate is a recovery build: the old server paired
   with the complete, already-applied migration set from the current build.
   Before using it on the live database, verify it in an isolated PostgreSQL 16
   database: bring a fresh database to the current version with the current
   migrations and synthetic data, run the old server against it with
   `MIGRATIONS_PATH` pointing at that complete current migrations directory and
   nothing newer, and require HTTP 200 from `/api/v1/health`. Afterwards
   `SELECT version, dirty FROM schema_migrations;` must still show the same
   version and `f` (false), and the synthetic data must be unchanged. Only a
   build that passes that check may be used for the real rollback.

5. **Never bypass the check.** `hasMigrationFiles` in `migrate.go` returns
   false when the directory has no `*.up.sql` files or does not exist, and
   `RunMigrations` then returns without checking anything. Pointing
   `MIGRATIONS_PATH` at an empty or missing directory lets an incompatible old
   binary start and fail later on real queries; it is never a rollback method.

After a direct rollback or an isolated-verified recovery build, check the
backend's `/api/v1/health` and re-read `schema_migrations`. For a
Compose-managed instance:

```sh
docker compose -p offbook-prod exec -T backend \
  wget -qO- http://localhost:8000/api/v1/health
```

On the NAS, `curl -fsS http://<nas-instance-address>/api/v1/health` using the
address you normally open (for example its Tailscale name) checks the same
endpoint. Expect HTTP 200 with the rolled-back version, the same migration
version and `f` (not dirty) in the database, and the sample data readable as
before. If startup logs a migration error or health stays unreachable, stop:
the old backend is not running.

### Rollback vs. restore

Rolling back (`GIT_REF=`) changes **which code** is running; the rollback
command itself does not restore or edit the database. But the rolled-back
backend still runs its startup migration check, so a migration can block an
older server even when no data was destroyed. That's exactly what you want when
the code is broken but the schema is fine (the common case: a bad handler, a
broken build, a bug in business logic), subject to the compatibility check
above.

Use the appropriate path:

- **Direct rollback without restore** — the check above passes: the target
  backend's complete migration set already includes the applied version (no
  newer pending migration), the old code works with the current schema and
  data, or a recovery build passed the isolated-database verification. Roll back
  the code or restore the verified image pair, keep the database untouched, and
  check health.
- **Stop and restore** — the target program cannot work with the current
  schema or data (for example a later migration dropped or renamed something
  the old code reads or changed data in a way it cannot tolerate), the database
  is dirty or its migration state is unknown, no complete matching migration
  set is available, or the isolated recovery-build verification fails. Do not
  start the old server against live data, do not edit or delete
  `schema_migrations` rows, and do not drop data to make it fit. Stop and
  restore the pre-migration backup using
  [`docs/ops/backup-restore.md`](backup-restore.md) § Restoring — every deploy
  takes one automatically right before migrating (step 2 above) — then deploy
  the matching older build and check health.

This is the same expand→migrate→contract discipline from
[AGENTS.md § Migration Safety](../../AGENTS.md#migration-safety): a migration is designed to be
safe for the *currently deployed* code, so a same-stage rollback (code only,
no schema change in flight) should never need a restore. Reach for restore
only when a contract-stage migration already dropped something the rolled-back
code still reads, or the data cannot be made compatible without changing it.
Never fall back to skipping migrations or editing migration bookkeeping to get
past the startup check.

## Manual smoke check

To re-run just the post-deploy check (e.g. after fixing something by hand
without a full redeploy):

```sh
OFFBOOK_COMPOSE="docker compose --env-file .env -p offbook -f docker-compose.yml -f docker-compose.tailscale.yml" \
  OFFBOOK_PROJECT=offbook \
  infra/deploy/post-deploy-smoke.sh "$(git rev-parse --short HEAD)"
```

(Match `OFFBOOK_COMPOSE`/`OFFBOOK_PROJECT` to the flavor — swap in the prod
compose files/project for a prod check. Easiest in practice: just rerun
`command make deploy [FLAVOR=prod]`, which is idempotent.)
