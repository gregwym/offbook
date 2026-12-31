# ADR 0044: One book for a person and a household

## Status

Accepted. Supersedes ADRs [0007](0007-member-lifecycle.md) and [0008](0008-household-aggregation-layer.md). The hierarchy of instance, users and households is still [ADR 0006](0006-multi-tenant-model.md), and one table for personal and shared plans is still [ADR 0018](0018-unified-scoped-plans.md).

## Context

Every report existed twice. Personal totals, spending, trends and budgets had their own service, routes, response types and pages' loading code, and the household had an aggregator with its own copy of each. The two drifted: recurring charges, past months and budgets on subcategories worked in one and not the other, and each correction had to be made twice.

Membership followed a commercial model. Someone who left stayed in a grace period, could rejoin and get old shares back, and was purged by a daily job. One family uses this instance.

## Decision

**A book is what a report or plan covers** (`repository.Book`). It holds the accounts whose value counts, the accounts whose transactions may be read, the reporting currency and the owner of the budgets and goals. There are two ways to get one:

- `PersonalBook(userID)` covers everything a person owns, except accounts they hid ([ADR 0059](0059-hidden-accounts.md)).
- `household.Service.Book` covers the accounts members share. Every share counts in the numbers (`Balances`); only a `full_read` share is also in `Flows`, whose merchants, holdings and line detail may be named. `reports_only` adds to the numbers alone. Private accounts are in neither. See [ADR 0065](0065-household-sharing-levels.md).

Reports, budgets, goals and MCP take a book and never ask whose it is. A query cannot read an account the book does not name, so a new report respects sharing without a rule of its own.

**One set of routes.** `?scope=household` on `/dashboard/*`, `/budgets*` and `/savings-goals*` asks for the shared book. Without it the caller gets their own. The pages pass their scope to the same functions.

**A person is in a household or not.** Leaving, or being removed, ends membership and sharing at once. Coming back takes a new invite and a new choice of what to share. An owner transfers ownership before leaving, or deletes the household. There is no grace period, purge or daily job.

**What a household never sees**: private accounts, conversations that were not shared, and anything named by or stored in a `reports_only` account — its transactions, merchants, recurring charges, holdings and investment activity. Those accounts still count in the totals. A missing price counts as partial even when its name may not be shown.

## Alternatives

- *Keep both and share helpers.* The queries were already similar. The duplication was in the services, types and pages around them.
- *Make a household another kind of user.* Rejected in ADR 0018 and still wrong: a household owns plans, not accounts.
- *Keep the grace period without the job.* It still needs a third state in every query.

## Consequences

A new report is written once. Whoever adds one takes a `Book` and uses its account sets in the query.

Both books follow the personal rules where they differed. A household budget covers its subcategories, may be weekly or annual, and shows past months. Shared accounts can show recurring charges.

Migration 83 ends memberships that were in a grace period, together with their shares, and drops the columns. Accounts, transactions, budgets, goals and active memberships are untouched.

See `TestHouseholdReportsShowOnlyWhatIsShared`, `TestMissingPriceStaysPrivate`, `TestSharingEndsWithMembership`, `TestHouseholdPlans`, `useScopedInsights.test.ts` and `BookRoutes.test.tsx`.
