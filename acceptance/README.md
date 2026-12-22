# Acceptance tests

Playwright specs in headless Chromium, on desktop and mobile. [Testing Offbook](../docs/QA.md) shows how to start the stack and run them.

- `fixtures/` creates the personas and holds shared helpers. Every other directory is a suite.
- `reports/` receives the HTML report, screenshots and traces. It is ignored by git.
- The helpers refuse to run without `OFFBOOK_ROLE=qa`, which the `make qa-*` targets set. They read `.env.qa`, then `.env.qa.local`.

```sh
OFFBOOK_ROLE=qa pnpm --dir acceptance exec playwright test smoke/baseline.spec.ts:19
```

## Personas

`fixtures/bootstrap.mjs` inserts four shared users: `qa-admin`, `qa-contributor`, `qa-viewer` and `qa-solo`, all `@offbook.local`. Their passwords derive from `QA_SECRET`. Specs that write use `createThrowawayUser({ suite })` from `fixtures/state.mjs` and remove it with `deleteThrowawayUsers(suite)`, so the shared users stay as they were. `bootstrap.mjs --reset` rebuilds them.

The personas skip signup. First-boot setup and invitations have their own specs, which wipe the QA database:

```sh
OFFBOOK_ROLE=qa QA_COLD_START=1 pnpm --dir acceptance exec playwright test auth/setup.cold-start.spec.ts
```

Plaid specs do not drive the Link window. `plaid/helper.mjs` creates a Sandbox token and exchanges it through the API.
