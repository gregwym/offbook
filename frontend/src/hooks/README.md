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

## Last views and answers

See [ADR 0068](../../../docs/ADR/0068-last-view-and-answers.md).

- `useAnswer(key, read)` shows the last answer to a request at once and reads it again when the page opens, after any
  change and when the user comes back to the tab. The key starts with the book and names everything the request
  depends on. Show a loading state only while `data` is undefined, and put a `StaleNote` on the page for reads that fail.
- `outdated(answer)` is true for figures from before a change made here. Dim them or say that the page is updating.
- `useKeptView(scope, page)` is `useSearchParams` for a page that opens the way it was left. List what is remembered
  of a page in `lib/keptViews.ts`.
- `useOnReturn(reload)` is for a list that has a store of its own.
- `useLastAnswer(key)` is for a page whose list a store reads through the cache, so it can show a `StaleNote` too.
- Answers are also kept on the device for the next visit. An answer must survive a structured clone: plain data, `Map`,
  `Set` and dates, no functions. `keepStore` in `lib/deviceCopy.ts` keeps a store that every page needs.

## Insights: one period

`lib/period.ts` turns the choice in the address (`?period=`, or `from` and `to`) into two ranges of
days: the ones shown and the ones they are compared with. `usePeriodReport` reads net worth, cash
flow, categories, merchants and the month's budgets for them in one go, so the cards never show
different days. Reports has the same period. Everything else on the page is about today and stands under that heading.
