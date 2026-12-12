# Plaid production access

Each self-hosted instance needs its own approved Plaid account, products and registered redirect. Check your application status in your own dashboard. The original [setup tracker](https://github.com/gregwym/offbook/issues/362) is historical. Never post credentials or live account details there.

Use Sandbox in development, QA and CI. See `backend/internal/config/config_test.go` for production configuration validation and `.env.prod.example` for the source deployment template.

## OAuth redirect URI strategy for Tailscale-private hosts

Plaid's OAuth-based institutions (most large US banks in **production** —
sandbox mostly doesn't require this) send the user back to a `redirect_uri`
that must be:

1. Registered in the Plaid dashboard ahead of time (allowlisted, exact match).
2. Reachable by the user's browser at the moment Plaid redirects back.

**Decision: use the instance's own Tailscale MagicDNS URL, not a third-party
redirect page.** Each Offbook instance already has a stable, HTTPS, per-instance
hostname from [ADR-0016](../ADR/0016-tailscale-per-instance-deployment.md) —
`https://<hostname>.<tailnet>.ts.net` — reachable by any device on the owner's
tailnet, including mobile. That satisfies both constraints without opening any
public ingress (which the "no webhooks" decision in the M14 sync ADR rules out
for the same reason).

Concretely: `redirect_uri` = `${FRONTEND_URL}/plaid/oauth-return` (a fixed SPA
route). Implemented in #502:

- **Backend rule** (`config.Config.PlaidRedirectURI`): an explicit
  `PLAID_REDIRECT_URI` always wins. Otherwise `PLAID_ENV=production` derives
  `${FRONTEND_URL}/plaid/oauth-return` (trailing slash trimmed); `sandbox` and
  `development` leave it **unset**, because Plaid rejects a `redirect_uri`
  that isn't registered in the dashboard and dev/QA/CI never register one.
  The URI goes on every link token — new links *and* update-mode re-auth
  (#364), since an OAuth bank needs the redirect for both.
- **Frontend**: before opening Link, Add account and the Settings
  "Reconnect" button stash the link token (plus mode, expiration and, for
  re-auth, the item id) in `sessionStorage` (`src/lib/plaidOAuth.ts`). The
  bank's sign-in redirects the whole tab back to `/plaid/oauth-return`, which
  re-initializes Link with that token and
  `receivedRedirectUri = window.location.href`, then finishes the same chain
  as the originating page. New links exchange the public token first.
  Reauthorization keeps the existing item. Both call `syncItem` in
  `frontend/src/api/plaid.ts` to refresh the enabled products. On success
  the user returns to Accounts or Settings respectively. When a relink
  needs review, the user goes to Linked Institutions. The saved item ID
  lets the return page resume an unfinished import after reload.
- **Failure states** on the return page — no stored session (different tab,
  storage cleared), expired token (locally, or Plaid's `INVALID_LINK_TOKEN`),
  user cancelled, exchange/sync failed — each show a message and a way back
  (Add account or Settings; "Retry import" when the bank already linked).

Constraints this implies:

- `FRONTEND_URL` must be the tailnet MagicDNS URL (`https://…ts.net`), not
  `localhost` — already the case in `.env.prod.example`. Plaid requires
  HTTPS for production redirect URIs.
- The sign-in session cookie is `SameSite=Lax`, so it survives the
  top-level redirect back from the bank.
- Self-hosters running their own instance register their **own** MagicDNS
  hostname as their own redirect URI under their own Plaid production
  application (see below) — there's nothing shared or hardcoded to Offbook's
  upstream repo.

### Owner steps to enable OAuth banks

1. In the Plaid dashboard → **Developers → API → Allowed redirect URIs**, add
   exactly `https://<hostname>.<tailnet>.ts.net/plaid/oauth-return` (the
   value of `FRONTEND_URL` in `.env.prod` plus `/plaid/oauth-return`; no
   trailing slash, exact match).
2. Make sure `.env.prod` has `PLAID_CLIENT_ID`, `PLAID_SECRET`,
   `PLAID_ENV=production`, `PLAID_TOKEN_KEY` and `FRONTEND_URL` set as below.
   `PLAID_REDIRECT_URI` is not needed unless the URI differs from the
   derived one.
3. Complete any per-institution OAuth registration the Plaid dashboard
   lists for your account (some banks, e.g. Chase, require it before they
   appear in production Link).
4. Redeploy (`command make deploy FLAVOR=prod`), then Add account → Connect
   an institution → pick the OAuth bank. After the bank sign-in you should land on
   `/plaid/oauth-return` briefly, then on Accounts with the new accounts.

## Bringing your own Plaid production keys (self-hosters)

Offbook never ships or proxies Plaid credentials — every self-hosted instance
uses its own Plaid account, same as Tailscale requires its own auth key
([ADR-0016](../ADR/0016-tailscale-per-instance-deployment.md)) and the same
`.env.prod`-is-secrets-only convention.

1. Create a Plaid account at https://dashboard.plaid.com if you don't have
   one, and apply for production access from the dashboard. This is a real
   review process with lead time — plan for weeks, not days.
2. Once approved, generate a production `client_id` and `secret` from the
   dashboard.
3. Generate a token-encryption key: `openssl rand -hex 32` (this is
   `PLAID_TOKEN_KEY`, unrelated to anything Plaid issues — see
   [ADR-0010](../ADR/0010-plaid-token-encryption.md)).
4. Set in `.env.prod` (never in `.env`, `.env.qa`, or any committed file):
   ```
   PLAID_CLIENT_ID=<your production client id>
   PLAID_SECRET=<your production secret>
   PLAID_ENV=production
   PLAID_TOKEN_KEY=<output of openssl rand -hex 32>
   ```
5. Register your instance's redirect URI (`https://<your-hostname>.<your-tailnet>.ts.net/plaid/oauth-return`)
   in the Plaid dashboard, per "Owner steps to enable OAuth banks" above.
6. `command make deploy FLAVOR=prod` picks these up automatically — no code
   changes required. (`docker-compose.prod.yml` binds each `PLAID_*` key
   explicitly, because the prod overlay drops the base `env_file`; before
   #502 the keys never reached the backend and Plaid stayed disabled in prod.) Dev, QA, and CI are unaffected; they never read
   `.env.prod`.

For local development use `PLAID_ENV=sandbox` and [isolated credentials](../../AGENTS.md#money-and-privacy).

### Historical investment correction (#805)

The temporary owner-session repair only accepts the pre-authorized ledger and
archived originals. It never polls the institution. Save the private preview
before applying it. Compare the original units, single cash opening, report
references, closing quantities and equal-price month ends. Stop on any drift.

Transactions shows the Reconciliation default on legacy system openings and
adjustments with an empty category. The repair uses that display value only
to match the approval. It requires the stored category to stay empty, even
when an explicit choice would look identical. It never writes a category.
After an update, use a fresh preview with all current reports.

A failed transaction rolls back. After commit the preview holds the previous
units, dates, position rows and affected report IDs for recovery. Rolling back
the image alone cannot undo the entries. Remove the repair route after verification.

This exception leaves [owner-confirmed reconciliation](../ADR/0023-confirm-reconciliation-differences.md)
and normal import rules unchanged. A derived opening gives no proof of a deposit.
