# Deploy and roll back

Releases are a [pair of images](../../README.md#prebuilt-images-for-an-x86-64-nas) from one commit. Note the running pair, turn on [backups](backup-restore.md), start the new pair, then check that `/api/v1/health` reports the new commit.

To build from a checkout instead, run `command make deploy`. It creates `.env.prod` on first use, builds both images, starts them as project `offbook-prod` and waits for them to be healthy.

If the backend does not become healthy, read its log. A failed migration or a missing setting is reported before it starts listening.

## Roll back

A backend refuses to start on a database that is newer than its own migrations. So first compare the database with the older image:

```sh
docker exec <postgres container> psql -U offbook -d <database> -Atc 'SELECT version, dirty FROM schema_migrations'
docker run --rm --entrypoint sh <older backend image> -c 'ls /app/migrations/*.up.sql | tail -1'
```

- **Same version and not dirty**: start the older pair. The data stays as it is.
- **Database is newer**: restore the dump taken just before the upgrade, then start the older pair. Activity since the upgrade is lost, except what the banks send again.
- **Dirty**: a migration stopped halfway. Restore that same dump.

Do not edit `schema_migrations` or point `MIGRATIONS_PATH` elsewhere to get past the check.
