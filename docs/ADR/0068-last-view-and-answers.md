# ADR 0068: Each page keeps its last view and its last answers

- Status: accepted
- Date: 2027-01-01
- Related: issue #1336, [ADR 0044](0044-one-book.md), [ADR 0065](0065-household-sharing-levels.md), [ADR 0067](0067-account-view-settings.md)

## Context

Every page read everything again each time it opened, showed Loading until then, and forgot its time and filters.
Insights and Reports answer the same questions, yet each had a time of its own, and Insights had its own detail
pages for what Reports shows.

## Decision

- One place remembers how each page was last looked at (`lib/keptViews.ts`). A view is the page's address
  parameters, per user, book and browser. Insights and Reports share one time. A choice such as "this month" is
  kept as a choice, so its days move on by themselves. A link that names conditions decides the whole view.
- One cache keeps the last answer to each request (`lib/readCache.ts`). A page shows it at once and reads it again
  in the background. Every page reads through it instead of keeping a loading state of its own. Everyone who asks
  for the same thing at the same time shares one request.
- After any change made here, every earlier answer counts as outdated. A page dims or labels such figures until the
  new ones are in. When the user comes back to the tab, the page on screen is read again, for changes from elsewhere.
- Answers belong to one user and one book. They go when the user signs out, when the session ends and when another
  user signs in. Household answers also go when the list of shared accounts, or how much of one is shared, is no
  longer the same. Every household page checks that list as it opens and when the user comes back.
- Insights cards open Reports at the same time and view. The cash flow and spending detail pages are gone.

## Consequences

- The cache lives in memory and is empty after a reload.
- While the sharing check is on its way, a household page can show its last figures for that moment.
- The remembered view does not follow the user to another device. Saved reports and the order of the tabs do (ADR 0067).
