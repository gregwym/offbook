# Backup and restore

With `BACKUP_DIR` set, the backend writes a compressed `pg_dump` archive of its database there:

- every night, as the `database-backup` job
- before it applies new migrations; if that dump fails, the upgrade stops and the data stays as it was
- on request: `command make backup`, or `docker exec <backend container> /app/server backup`

It keeps the newest 14. A failed backup alerts like any other [job](scheduled-jobs.md). `docker-compose.prod.yml` stores them in the `backups` volume, apart from the database volume. On a NAS, mount a host directory at `/backups`, make it writable for uid 10001, set `BACKUP_DIR=/backups` and include it in the NAS's own off-site backup.

## Restore

This replaces the current database. Everything entered since the dump is lost.

```sh
command make backup-list
docker compose -p offbook-prod cp backend:/backups/<name>.dump .
command make restore BACKUP=<name>.dump
command make deploy       # restarts the backend, which applies any newer migrations
```

After losing the database volume, run `command make deploy` first to create an empty one. Keep `.env.prod` somewhere safe as well: a new `SESSION_SECRET` cannot read stored AI keys, and a new `PLAID_TOKEN_KEY` cannot read bank connections.

For an instance managed another way, stop its backend and run the same three commands as [`restore.sh`](../../infra/backup/restore.sh) in the Postgres container.

`command make backup-drill` rehearses this on a throwaway stack: it creates a synthetic book, backs it up, deletes the volume, restores it and requires an identical ledger. CI runs it on every PR.
