// Package plaid wraps the Plaid Go SDK behind a small interface so the
// service layer can be tested without an SDK dependency and so future
// alternate clients (e.g. for replay) drop in cleanly.
//
// The bearer access_token is stored encrypted at rest (ADR-0010). Nothing
// in this package should ever return it to a caller other than the service
// that immediately encrypts and persists it.
package plaid

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/plaid/plaid-go/v40/plaid"
)

// Client is the minimum Plaid surface this project depends on. New methods
// land here as new milestones come online (accounts, transactions sync).
type Client interface {
	FetchInstitutionName(ctx context.Context, institutionID string) (string, error)

	// CreateLinkToken returns a short-lived link_token for the frontend to
	// hand to Plaid Link. userID is opaque to Plaid but Plaid requires *some*
	// stable per-user identifier for fraud signal.
	CreateLinkToken(ctx context.Context, userID int64, product LinkProduct) (LinkToken, error)

	// CreateUpdateLinkToken returns a link_token that launches Plaid Link in
	// "update mode" against an existing Item's accessToken — used by the
	// #364 re-auth flow to resolve a reauth_required item. Plaid's update-
	// mode contract omits `products`.
	CreateUpdateLinkToken(ctx context.Context, userID int64, accessToken string, additional []LinkProduct) (LinkToken, error)

	FetchItemProducts(ctx context.Context, accessToken string) (ItemProducts, error)

	// ExchangePublicToken trades the public_token Plaid Link returns to the
	// frontend for the durable access_token + item_id that future API calls
	// use. The access_token is bearer-equivalent — never log it.
	ExchangePublicToken(ctx context.Context, publicToken string) (Item, error)

	// RemoveItem ends a connection at Plaid through /item/remove, after which
	// its access token no longer works. A connection Plaid no longer has
	// counts as removed.
	RemoveItem(ctx context.Context, accessToken string) error

	// FetchAccounts pulls /accounts/get and best-effort /identity/get for
	// the linked item. Identity is optional: if Plaid returns an error
	// (typically PRODUCTS_NOT_SUPPORTED on sandbox banks without identity),
	// HolderNames are empty on every account but the call still succeeds.
	FetchAccounts(ctx context.Context, accessToken string) (AccountsResult, error)

	// SyncTransactions wraps one /transactions/sync call. An empty cursor
	// triggers the historical pull; a non-empty cursor delivers only what
	// changed since that cursor. Callers paginate by re-calling with
	// page.NextCursor while page.HasMore is true.
	SyncTransactions(ctx context.Context, accessToken, cursor string, daysRequested int) (SyncTransactionsPage, error)

	// FetchInvestmentTransactions wraps /investments/transactions/get for
	// the [from, to] date window. Plaid's API is not cursor-based here —
	// it accepts a date range and returns the matching rows. Callers
	// page by passing the response's TotalCount + Offset on subsequent
	// calls; this client method fans out the pagination and returns the
	// flattened result.
	FetchInvestmentTransactions(ctx context.Context, accessToken string, accountIDs []string, from, to time.Time) (InvestmentTransactionsResult, error)

	// FetchHoldings wraps /investments/holdings/get. The response is a
	// point-in-time snapshot — the reconciliation layer compares it to
	// our derived positions and adjusts on mismatch (never synthesizes
	// transactions to bridge a gap; see ADR-0013 §3).
	FetchHoldings(ctx context.Context, accessToken string) (HoldingsResult, error)

	// ResetSandboxItemLogin forces a sandbox-environment Item into
	// ITEM_LOGIN_REQUIRED via Plaid's sandbox-only /sandbox/item/reset_login,
	// so acceptance tests can exercise the #364 re-auth flow without a real
	// bank forcing it. Plaid rejects this call outside the sandbox
	// environment; callers must additionally gate it on PLAID_ENV=sandbox.
	ResetSandboxItemLogin(ctx context.Context, accessToken string) error
}

// SDKClient is the production implementation. Wraps a configured plaid.APIClient.
type SDKClient struct {
	api         *plaid.APIClient
	countryCode []plaid.CountryCode
	clientName  string
	language    string
	redirectURI string
	// removeTimeout keeps the owner from waiting on a Plaid that never answers.
	removeTimeout time.Duration
}

// Config is the minimum input needed to construct an SDKClient.
type Config struct {
	ClientID string
	Secret   string
	// Env is one of "sandbox", "development", "production". Anything else is
	// treated as a literal URL override (useful for httptest in unit tests).
	Env string
	// RedirectURI is the OAuth redirect_uri set on every link token (new and
	// update mode). Empty leaves it off — required in production for OAuth
	// institutions, and must exactly match a URI registered in the Plaid
	// dashboard (#502). See config.Config.PlaidRedirectURI.
	RedirectURI string
}

// NewSDKClient builds an SDKClient for US and Canadian institutions, in English.
func NewSDKClient(cfg Config) (*SDKClient, error) {
	if cfg.ClientID == "" {
		return nil, fmt.Errorf("plaid: ClientID is required")
	}
	if cfg.Secret == "" {
		return nil, fmt.Errorf("plaid: Secret is required")
	}
	apiCfg := plaid.NewConfiguration()
	apiCfg.AddDefaultHeader("PLAID-CLIENT-ID", cfg.ClientID)
	apiCfg.AddDefaultHeader("PLAID-SECRET", cfg.Secret)
	apiCfg.UseEnvironment(resolveEnv(cfg.Env))

	return &SDKClient{
		api:           plaid.NewAPIClient(apiCfg),
		countryCode:   []plaid.CountryCode{plaid.COUNTRYCODE_US, plaid.COUNTRYCODE_CA},
		clientName:    "Offbook",
		language:      "en",
		redirectURI:   cfg.RedirectURI,
		removeTimeout: 20 * time.Second,
	}, nil
}

// resolveEnv maps our friendly env names to Plaid SDK environments. An
// unknown value falls through as a URL override so tests can point the SDK
// at an httptest.Server.
func resolveEnv(env string) plaid.Environment {
	switch env {
	case "sandbox", "":
		return plaid.Sandbox
	case "production":
		return plaid.Production
	default:
		return plaid.Environment(env) // URL override (httptest, custom hosts)
	}
}

func (c *SDKClient) FetchItemProducts(ctx context.Context, accessToken string) (ItemProducts, error) {
	req := plaid.NewItemGetRequest(accessToken)
	resp, _, err := c.api.PlaidApi.ItemGet(ctx).ItemGetRequest(*req).Execute()
	if err != nil {
		details, _ := plaid.ToPlaidError(err)
		if reauthErrorCodes[details.ErrorCode] {
			// Plaid may require renewal before it can report additional scopes.
			return ItemProducts{}, nil
		}
		return ItemProducts{}, safePlaidDiagnostic("Plaid couldn’t check the connection’s permissions. Try again.", details)
	}
	item := resp.GetItem()
	return readItemProducts(&item), nil
}

func (c *SDKClient) FetchAccounts(ctx context.Context, accessToken string) (AccountsResult, error) {
	accReq := plaid.NewAccountsGetRequest(accessToken)
	accResp, _, err := c.api.PlaidApi.AccountsGet(ctx).AccountsGetRequest(*accReq).Execute()
	if err != nil {
		return AccountsResult{}, fmt.Errorf("plaid: accounts/get: %w", err)
	}

	item := accResp.GetItem()
	access := readItemProducts(&item)
	hasIdentity := slices.Contains(access.Products, LinkProduct(plaid.PRODUCTS_IDENTITY))
	out := AccountsResult{
		Accounts:     make([]DiscoveredAccount, 0, len(accResp.GetAccounts())),
		ItemProducts: access,
	}
	holderNamesByAcct := map[string][]string{}
	if hasIdentity {
		idReq := plaid.NewIdentityGetRequest(accessToken)
		if idResp, _, idErr := c.api.PlaidApi.IdentityGet(ctx).IdentityGetRequest(*idReq).Execute(); idErr == nil {
			for _, account := range idResp.GetAccounts() {
				for _, owner := range account.GetOwners() {
					id := account.GetAccountId()
					holderNamesByAcct[id] = append(holderNamesByAcct[id], owner.GetNames()...)
				}
			}
		}
	}

	if id, ok := item.GetInstitutionIdOk(); ok && id != nil && *id != "" {
		v := *id
		out.InstitutionID = &v
	}
	if name, ok := item.GetInstitutionNameOk(); ok && name != nil && *name != "" {
		v := *name
		out.InstitutionName = &v
	}

	if at, ok := item.GetConsentExpirationTimeOk(); ok && at != nil {
		out.ConsentExpiresAt = at
	}

	for _, a := range accResp.GetAccounts() {
		name := a.GetOfficialName()
		if name == "" {
			name = a.GetName()
		}
		var mask *string
		if m, ok := a.GetMaskOk(); ok && m != nil && *m != "" {
			v := *m
			mask = &v
		}
		bal := a.GetBalances()
		currency := bal.GetIsoCurrencyCode()
		if currency == "" {
			currency = "USD"
		}
		out.Accounts = append(out.Accounts, DiscoveredAccount{
			PersistentID:   a.GetPersistentAccountId(),
			PlaidAccountID: a.GetAccountId(),
			Name:           name,
			Mask:           mask,
			Type:           string(a.GetType()),
			Subtype:        string(a.GetSubtype()),
			Currency:       currency,
			Balances:       readBalances(bal),
			HolderNames:    holderNamesByAcct[a.GetAccountId()],
		})
	}
	return out, nil
}

func (c *SDKClient) ResetSandboxItemLogin(ctx context.Context, accessToken string) error {
	req := plaid.NewSandboxItemResetLoginRequest(accessToken)
	_, _, err := c.api.PlaidApi.SandboxItemResetLogin(ctx).SandboxItemResetLoginRequest(*req).Execute()
	if err != nil {
		return fmt.Errorf("plaid: sandbox/item/reset_login: %w", err)
	}
	return nil
}
