---
paths:
  - "frontend/**/*.tsx"
  - "frontend/**/*.ts"
---

# Frontend Rules
- State: Zustand stores. No prop drilling beyond 2 levels.
- API calls: always go through src/api/ client layer. Never raw fetch in components.
- Money display: always format via shared AmountDisplay component.
- Types: mirror backend schemas in src/types/. Keep in sync.
- Pages vs Components: pages are route-level only. Reusable UI in components/.
- Scopes: two scopes — personal (`👤`) and household (`🏠`). The sidebar and phone bar render one fixed list in the personal order (Insights, Accounts, Investments, Reports, Transactions, Budgets, Goals, Settings); household pages live under `/h/*` for every page but Settings, which keeps its one address for both books; personal links such as `/accounts` and `/transactions` stay personal. The active book lives in a zustand `scopeStore`, server-synced via `GET/PATCH /me/scope`; the shared `ScopeSwitch` in page headers changes it at once and replaces the URL without remounting the page. Household pages only render when the user is a household member. Requests for either book use the same functions with the scope as first argument (`src/hooks/README.md`).
- **Design:** follow the existing pages and shared components. Behavior comes from `docs/product/PRODUCT-CONTRACT.md`.
  - Colors, radii, shadows and shared classes live in `src/index.css`. Use the tokens, which also cover dark mode, and never Tailwind's own palette. The two breakpoints are `md` (icon rail) and `lg` (full rail); below `md` the navigation is a bottom bar.
  - One way in for each scope: the arrow in a card's top right corner (`CardHeader`'s `detail`) opens the whole card, and the `›` at the end of a row (`RowLink`) opens that row. No text links to details.
  - Charts only read. Hover, tap, drag or arrow keys show a value in place (`charts/useReading`) and never navigate.
  - Points in time get coarser as the range grows. Show the points that exist and never fill in a value between them.
  - Facts and actions of one item go in a drawer (`ModalShell`, `DetailLine`, `ActionRow`). Anything that can't be undone asks in a `ConfirmDialog`.
- **Unit tests:** `vitest` + React Testing Library + MSW (`pnpm test` from `frontend/`; wired into CI's `Frontend lint, test & build` job). Config: `vitest.config.ts` (separate from `vite.config.ts` — tests don't need the Tailwind plugin or dev proxy), setup file `src/test/setup.ts`.
  - `src/test/handlers.ts` + `src/test/fixtures.ts` hold the default "happy path" MSW handlers/data for every endpoint a page or hook hits on mount. Override just the route under test with `server.use(...)` for error/partial-failure cases — don't duplicate the whole handler set.
  - Zustand stores are module-level singletons; `src/test/testUtils.tsx`'s `resetStores()` restores their data fields before each test (`beforeEach`). `renderPage()` wraps a page in `MemoryRouter` (several pages use `<Link>`/`useNavigate`). `setHouseholdScope(id)` flips `scopeStore` into household scope for `/h/*` page tests.
  - Page smoke tests (one per page, colocated as `PageName.test.tsx`) assert `expectHealthySmoke()`: no stuck "Loading…" text and no element with the shared `.note-error` error-banner class. This is a real regression class (#266): one failing fan-out call must degrade its own band, not blank the whole page — see `useScopedInsights.test.ts`.
