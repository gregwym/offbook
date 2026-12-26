# Plaid production access

Each self-hosted instance needs its own approved Plaid account, products and registered redirect. Check your application status in your own dashboard. The original [setup tracker](https://github.com/gregwym/offbook/issues/362) is historical. Never post credentials or live account details there.

Use Sandbox in development, QA and CI. See `backend/internal/config/config_test.go` for production configuration validation and `.env.prod.example` for the source deployment template.

## Connecting an institution

Accounts → Add account → Connect an institution opens Plaid directly. Select the institution there. Closing a new connection, including after a bank redirect, takes you to manual entry. If the institution only supports investments, choose **Retry with investments only** after closing Link or after a connection error. This requests Investments alone. A failed import after linking retries the existing item.

For ordinary new connections, Offbook requests Transactions (730 days), keeps Identity optional and requests [advance consent](https://plaid.com/docs/link/initializing-products/) for Investments and Liabilities. Liabilities covers credit and loans. Consent alone does not fetch a card summary or subscribe to Liabilities. A summary requires both explicit consent and an existing subscription. No Statements PDFs, real-time balance checks or new identity fields are requested.

Every Link session and institution lookup asks for US and Canadian institutions. In Production, Plaid only shows countries enabled for the account, and every requested product must be enabled in each listed country ([country_codes](https://plaid.com/docs/api/link/)). When Plaid rejects a Link request as invalid input, Offbook sends the same request for the US alone. If that succeeds, only Canada was missing something: Link opens for US banks with the full scope and the page says Canadian banks aren’t available yet. To add Canada, file a product access Support ticket in the Plaid Dashboard. If the US request fails too, the gap is shared, and the steps below keep both countries. Each rejected request is logged on the backend as `plaid link token: rejected` with its countries, products, whether it was a reauthorization, the checked Plaid `error_type`, `error_code` and `request_id`, and a fixed reason for known codes. Plaid's free-text `error_message` is never logged, because it can carry account names. Search the backend log for that line to see why Plaid refused, for example an `INVALID_LINK_CUSTOMIZATION` that applies to both countries, then look up the request ID in the Plaid Dashboard log for Plaid's full message.

On INVALID_PRODUCT from Plaid, ordinary new connections retry without Identity, then with each extra consent separately (Investments first), then Transactions alone, each step first with both countries and then the US alone. The page reports reduced scope, also after Link closes. Reauthorization and investment-only requests only use the US-only check. Check [billing](https://plaid.com/docs/account/billing/) for your plan. Transactions can incur subscription fees on linking. For portfolios with permission, the initial sync can start separate holdings and investment transaction charges. Consent alone on a bank or card does not trigger investment sync. Items with Investments already added retain their holdings checks, including when a portfolio is no longer present locally. Explicitly missing consent still prevents the request.

## When access expires

Some banks, mostly in Europe and a few in the US, end access on a date. Every sync stores the Item's [`consent_expiration_time`](https://plaid.com/docs/api/items/#itemget) from `/accounts/get`, or clears it when Plaid gives none, so no extra request or permission is needed. Reauthorizing an Item in update mode moves the date. After that date Plaid answers `ITEM_LOGIN_REQUIRED`, and the usual reconnect applies.

## Disconnecting an institution

**Settings → Linked institutions → Disconnect** calls [`/item/remove`](https://plaid.com/docs/api/items/#itemremove), which also ends subscription billing for the Item. Only after Plaid confirms does Offbook drop the encrypted access token and stop listing the connection. Accounts, transactions, balances and holdings stay. `ITEM_NOT_FOUND` counts as confirmed, because Plaid no longer has the Item. Any other answer, or none within 20 seconds, leaves the connection as it was, and the dialog shows Plaid's error code and request ID so the owner can try again. This needs the same Plaid keys, environment and `PLAID_TOKEN_KEY` the connection was made with.

Before this, Disconnect only stopped syncing in Offbook. Those connections are listed again as disconnected in Offbook while Plaid still has access, and disconnecting them once more ends them. Offbook never does this by itself, because it cannot be undone.

Some banks keep showing the authorization in their own list of connected apps. Remove it there.

## OAuth redirect

Most large US banks send the browser back to a `redirect_uri` after sign-in. In production it must be HTTPS, registered in the Plaid dashboard and reachable from the browser. It does not have to be reachable from the internet, so a private address such as a Tailscale name works.

`redirect_uri` = `${FRONTEND_URL}/plaid/oauth-return`:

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
  and exchange or sync failures show a way back. Cancellation during
  reauthorization keeps the existing item and offers a return to Settings.
  Settings offers a consent prompt from what the last sync stored, without
  calling Plaid. A stored transactions cursor means Plaid already accepted
  transactions for the Item. With no cursor, the prompt appears only after a
  completed sync (`ok` or `ok_with_errors`): that sync runs
  `/transactions/sync` for linked bank accounts unless Plaid reported known
  grants without transactions. Before the first sync, during one, or after a
  failed one, consent is unknown and no consent sentence is shown. A login
  failure (`reauth_required`) without a cursor offers only the ordinary
  reconnect.
  The investments flag is refreshed from Plaid's grants on each sync. An
  authorized connection whose first transaction batch is still loading (an
  empty stored cursor) says it is waiting for the bank's first transactions
  rather than asking for consent again. Known limitation: if Plaid does not
  offer transactions on the Item at all, the prompt can still appear and
  update-mode Link requests nothing. New links require transactions, so only
  an Item made through the investment-only retry can reach that state.

### Owner steps to enable OAuth banks

1. In the Plaid dashboard → **Developers → API → Allowed redirect URIs**, add
   exactly `https://<your address>/plaid/oauth-return` (the
   value of `FRONTEND_URL` in `.env.prod` plus `/plaid/oauth-return`; no
   trailing slash, exact match).
2. Make sure `.env.prod` has `PLAID_CLIENT_ID`, `PLAID_SECRET`,
   `PLAID_ENV=production`, `PLAID_TOKEN_KEY` and `FRONTEND_URL` set as below.
   `PLAID_REDIRECT_URI` is not needed unless the URI differs from the
   derived one.
3. Complete any per-institution OAuth registration the Plaid dashboard
   lists for your account (some banks, e.g. Chase, require it before they
   appear in production Link).
4. Redeploy (`command make deploy`), then Add account → Connect
   an institution → pick the OAuth bank. After the bank sign-in you should land on
   `/plaid/oauth-return` briefly, then on Accounts with the new accounts.

## Bringing your own Plaid production keys (self-hosters)

Offbook never ships or proxies Plaid credentials — every self-hosted instance
uses its own Plaid account.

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
5. Register your instance's redirect URI (`https://<your address>/plaid/oauth-return`)
   in the Plaid dashboard, per "Owner steps to enable OAuth banks" above.
6. `command make deploy` picks these up. Dev, QA and CI never read
   `.env.prod`.

For local development use `PLAID_ENV=sandbox` and [isolated credentials](../../AGENTS.md#money-and-privacy).
