# ADR 0038: Instance-wide shared category catalog

## Status
Accepted for [#977](https://github.com/gregwym/offbook/issues/977) batch 11 (approved 2026-12-19 12:06 PST: 「整套共用，批准开发上线」).

## Context
Categories were a small system seed plus per-user custom rows scoped by `user_id`. Household budgets could only use system rows, personal custom categories disappeared from another member's picker, and maintenance was not covered by an instance administrator check. The approved scope replaces this with one shared editable catalog while keeping every ledger, budget, rule and AI visibility rule unchanged.

## Decision
* All live `categories` rows are shared. Reads ignore `user_id`; legacy `user_id` remains only as creator provenance for rollback compatibility. Migration `000078_shared_categories` preserves IDs and references, makes live slugs globally unique (reserving the `income`, `transfer` and `reconciliation` role slugs), disambiguates duplicate sibling names while leaving same-name categories under different parents distinct, and restores the prior per-owner slug index on down.
* Only the current persisted `users.is_admin` value authorizes category maintenance through `CategoryService.Create`, `Update` and `Delete`, including the HTTP handlers, Organize category creation and MCP `records` edits. `CategoryService.Usage` is an administrator-only global count for merge/delete impact; `UserUsage` remains owner-scoped for per-user diagnostics. `/me` returns `is_admin`, and the frontend hides maintenance controls for ordinary members while every account can select existing shared categories.
* Default and custom categories are edited the same way. Rename changes the display name only; the stable slug keeps accounting roles. Income, Transfer, Reconciliation and the [investment categories](0047-investment-categories.md) can be renamed but cannot be deleted or moved; deleting or merging another category into one of them is allowed.
* Moving a category validates a live top-level parent, rejects cycles and third levels, and renames/moves atomically. Name uniqueness is enforced per sibling parent in the service.
* Merge/delete reassigns all references across the instance in one transaction: live and soft-deleted transactions, splits, rules, undo changes, run `created_categories`, personal and household budgets and their limit-history rows, Plaid PFC mappings, AI verdict/analysis caches, round-owned verdicts and persisted global suggestions. Amounts, balances and budget history are never changed. The Plaid `CategoryMapper` reloads when the catalog generation changes so a new sync/import uses the replacement or stops using a deleted category.
* Shared taxonomy never widens ledger, example, amount, rule, budget, AI-result or external-write visibility. Existing transaction, split, rule, budget, import, household and MCP scopes stay owner/household scoped.

## Verification and rollback
`TestCategoryScopeLifecycle`, `TestCategoryRenameReporting`, `TestMigration000078_SharedCategoriesCompatibility`, `SettingsPage.test.tsx` and `BudgetsPage.categoryPicker.test.tsx` cover shared visibility across households, leave/rejoin, admin-only maintenance and forged requests, personal and household budget/history follow-through, rules, reports, imports/new sync, undo, AI cache refresh, stale-suggestion invalidation and migration up/down/up. Rollback reverts the application and applies `000078_shared_categories.down.sql`; legacy IDs and references remain, while later category merges/deletes/renames are data operations that are not undone by the schema rollback.
