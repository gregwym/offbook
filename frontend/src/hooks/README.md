# Hooks

## `useScopedX()`: one page, two books

Budgets, goals and Insights render the same component for the user's own books (`/budgets`) and
for the household's shared one (`/h/budgets`). The scope only decides which book is read.

- `useBook()` says which book is active (`scope`), whether it can be read yet (`ready`), whether
  the user has no household (`householdMissing`), and whether this member may change it
  (`canMutate`). The backend decides; `canMutate` only hides controls that would be refused.
- Every report, budget and goal request takes the scope as its first argument
  (`api/scope.ts`). The routes, fields and rules are the same for both books.
- A `useScopedX()` hook loads one page's data for the active book and returns writes that already
  know it.

`useScopedInsights` reads its account list from two places: an owner sees how each account is
connected, a household member only sees its balance.

## Insights: one period

`lib/period.ts` turns the choice in the address (`?period=`, or `from` and `to`) into two ranges of
days: the ones shown and the ones they are compared with. `usePeriodReport` reads net worth, cash
flow, categories, merchants and the month's budgets for them in one go, so the cards never show
different days. Everything else on the page is about today and stands under that heading.
