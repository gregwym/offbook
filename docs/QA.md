# Testing Offbook

Check a change against the [product contract](product/PRODUCT-CONTRACT.md): the action it is about, one neighboring case and, for a visible change, desktop and mobile with their error states. Reproduce a bug before fixing it. Use synthetic data and Plaid Sandbox only.

[CI](../.github/workflows/ci.yml) runs the backend, frontend, migration and schema checks, every acceptance journey on desktop and mobile, and a backup restore drill. The journeys are divided over four machines, each with its own stack, so a spec must not depend on another file; `command make qa-journeys QA_SHARD=1/4` runs one part. `command make verify` runs the same backend and frontend checks locally.

## Acceptance journeys

They run against their own containers, ports and database (`APP_ENV=qa`), so they never touch a development or production book.

```sh
cp .env.qa.example .env.qa     # then set SESSION_SECRET (openssl rand -hex 32)
docker compose -p offbook-qa -f docker-compose.yml -f docker-compose.qa.yml up -d --build
command make qa-setup          # browser and personas
command make qa-journeys       # or qa-smoke, or qa-suite QA_SUITE=plaid
docker compose -p offbook-qa -f docker-compose.yml -f docker-compose.qa.yml down -v
```

The frontend is at `http://localhost:15173` and the API at `http://localhost:18000`. Plaid specs need Sandbox keys in `.env.qa.local` and skip without them. See the [suite guide](../acceptance/README.md) for personas, fixtures and first-boot tests.
