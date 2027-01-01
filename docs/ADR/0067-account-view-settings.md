# ADR 0067: Tab order and saved reports follow the account

## Status

Accepted 2027-01-01. Extends [ADR 0044](0044-one-book.md) and [ADR 0065](0065-household-sharing-levels.md).

## Context

The sidebar and phone bar order and the named Reports views lived only in each browser's `localStorage`, keyed by user and book (`offbook.nav.order` and `offbook.reports.saved`). Signing in on another device showed defaults, and clearing site data lost them. They are view settings of one person in one book, never shared with household members.

## Decision

**Tab order lives in `user_settings`**, as nullable JSONB columns `nav_order_personal` and `nav_order_household`. `GET /me/settings` returns a column only when the account has saved that book's order, and `PATCH /me/settings` accepts a list to save it or `null` to clear that book only. Unknown keys are normalized by the existing `normalizeNavOrder`, and Settings stays last.

**Saved reports live in `saved_reports`**, one row per report with `user_id`, `scope`, `name`, `query`, and timestamps. `GET/POST /me/saved-reports` and `PATCH/DELETE /me/saved-reports/:id` act on one row at a time, always filtered by the signed-in owner. Creating a row identical in owner, book, name and query returns the existing row; the same name with different content is a second row. Deleting a user cascades to their rows. Household scope is still personal to each member; nothing is shared.

**Opening the app reads both in one request.** `GET /me/settings` includes the owner's `saved_reports` alongside the two orders, so the app adds one small request and a fixed two queries regardless of report count. The shell waits for that answer before drawing navigation, so the default order never flashes before the account's order.

**Pre-upgrade browser data is brought up once.** On load, an account order wins and the stale browser key is cleared. A browser order is uploaded only when the account has none for that book, including both books in one `PATCH` when needed. Old saved reports are merged: entries already in the account with the same book, name and query are skipped, the same name with different content stays as its own row, and malformed entries are skipped. A browser key is cleared only after its entries are uploaded; a failed upload keeps it for the next open. An old page writing `localStorage` before a refresh is picked up the same way. `offbook.reports.recent` is not migrated and stays in the browser.

**Migration 000114 is additive.** Up adds the two columns and the table. Down drops the table and columns: after rollback everyone sees the default tab order and has no saved reports; existing user settings are untouched.

## Alternatives

- *Keep one JSON array of saved reports on `user_settings`.* Two devices adding a view at the same time would overwrite one another.
- *Only upload reports when the account is empty.* A second old device's reports would be lost.
- *Realtime push between open devices.* Out of scope; a fresh open or reload sees the account state.

## Consequences

- A person signed in on two devices sees the same order and saved reports after reopening or refreshing.
- Another member cannot read or change the rows, and switching accounts on the same device starts from an empty store before the new user's data loads.
- The frontend keeps only the legacy read/clear helpers; new writes go only to the account API.
- A failed order save or report change shows the existing `note note-error` alert and leaves the account and list unchanged.

See `backend/migrations/000114_account_views.up.sql`, `frontend/src/store/accountViewsStore.ts`, `TestMigration000114_AccountViews`, `TestUserSettingsNavOrderPerBook`, `TestSavedReportsPerUserAndBook`, `accountViewsStore.test.tsx`, `TabOrderSection.test.tsx`, `AppShell.order.test.tsx` and `ReportsPage.test.tsx`.
