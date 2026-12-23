# ADR 0048: Migrations only go forward

## Status

Accepted for [#939](https://github.com/gregwym/offbook/issues/939). Replaces what earlier ADRs say about down migrations.

## Context

Every migration came with a second script that reversed it, and CI ran all of them up, down and up again. Nobody could use one: the release images have no command for it, and the way back is an earlier pair of images or the backup taken before the upgrade ([deploy and roll back](../ops/deploy-rollback.md)). A script that reverses a schema change cannot bring back data either. Writing and testing them was work without a use.

## Decision

A migration is one `NNNNNN_slug.up.sql` file. A released one never changes: a mistake is corrected by the next one. CI applies all of them to an empty database, checks the schema report, and tests the ones that change existing data against rows from before.

## Alternatives

- *Keep reversal scripts for development.* Dropping the development database and migrating again is quicker and always right.

## Consequences

Going back over a migration needs the backup. `make migrate-roundtrip`, `migrate down` and `migrate down-all` are gone.

See `TestMigrations_FromEmpty` and `TestRunMigrationsBacksUpOnlyBeforeAnUpgrade`.
