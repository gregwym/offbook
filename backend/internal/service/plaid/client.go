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
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/plaid/plaid-go/v40/plaid"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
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

// InvestmentTransactionsResult is the flattened output of one
// /investments/transactions/get drain. Securities and Accounts are
// returned alongside transactions because each row references them by
// plaid id; the service-side mapper resolves the joins.
type InvestmentTransactionsResult struct {
	Transactions []PlaidInvestmentTransaction
	Securities   []PlaidSecurity
}

// HoldingsResult is one /investments/holdings/get snapshot. Securities
// is the same shape as in InvestmentTransactionsResult so the same
// resolver works for both surfaces.
type HoldingsResult struct {
	PortfolioBalances map[string]ReportedBalances
	Holdings          []PlaidHolding
	Securities        []PlaidSecurity
}

// PlaidInvestmentTransaction is the slim view of one investment
// transaction. Sign convention matches Plaid's: positive Amount =
// money LEAVING the account (buy outflow); positive Quantity = shares
// flowing IN (buy inflow). The mapper flips signs for project storage.
type PlaidInvestmentTransaction struct {
	PlaidTransactionID  string
	CancelTransactionID *string // when Type == "cancel", names the row being cancelled
	PlaidAccountID      string
	PlaidSecurityID     *string // nil for cash-only legs (some dividends, fees)
	Date                string  // "YYYY-MM-DD"
	Name                string
	Quantity            decimal.Decimal
	Amount              decimal.Decimal // in IsoCurrencyCode
	Price               decimal.Decimal
	Fees                decimal.Decimal
	Type                string // "buy" | "sell" | "cancel" | "cash" | "fee" | "transfer"
	Subtype             string // "dividend", "interest", "buy", etc.
	IsoCurrencyCode     string
	MissingAmount       bool
	MissingQuantity     bool
	MissingFees         bool
	source              *sourceCapture
}

// PlaidSecurity is the slim view of one security. Used to resolve a
// transaction or holding's SecurityID to (symbol, kind) for the asset
// table. TickerSymbol is preferred; we fall back to ISIN/CUSIP/name
// when blank.
type PlaidSecurity struct {
	ISIN             string
	CUSIP            string
	PlaidSecurityID  string
	TickerSymbol     string
	Name             string
	Type             string // 'equity', 'mutual fund', 'etf', 'fixed income', 'cash', 'cryptocurrency', …
	IsoCurrencyCode  string
	IsCashEquivalent bool
	ClosePrice       decimal.Decimal
}

// PlaidHolding is the slim view of one position snapshot.
type PlaidHolding struct {
	PlaidAccountID   string
	PlaidSecurityID  string
	Quantity         decimal.Decimal
	InstitutionPrice decimal.Decimal
	InstitutionValue decimal.Decimal
	CostBasis        decimal.Decimal // 0 when Plaid returns null
	IsoCurrencyCode  string
	MissingQuantity  bool
	MissingValue     bool
	MissingCost      bool
	details          string // In-memory SDK fields (e.g. tax lots) distinguish otherwise identical rows.
}

// SyncTransactionsPage is one page of /transactions/sync output. The cursor
// is opaque — never inspect it, just persist and feed back on the next call.
type SyncTransactionsPage struct {
	Added      []PlaidTransaction
	Modified   []PlaidTransaction
	Removed    []RemovedPlaidTransaction
	NextCursor string
	HasMore    bool

	UpdateStatus     plaid.TransactionsUpdateStatus
	creditAccountIDs []string
}

type RemovedPlaidTransaction struct {
	PlaidAccountID     string
	PlaidTransactionID string
	source             *sourceCapture
}

// PlaidTransaction is the slim view of one Plaid transaction. The
// amount-sign convention here matches Plaid's: positive = money OUT of
// the account. transaction_mapping.go flips this for project storage.
type PlaidTransaction struct {
	PlaidTransactionID string
	PlaidAccountID     string
	Amount             *decimal.Decimal // Plaid sign convention. Missing is distinct from zero.
	Currency           string
	Name               string  // Plaid `name` (raw description)
	MerchantName       *string // Plaid `merchant_name` (may be nil)
	Date               string  // "YYYY-MM-DD"
	AuthorizedDate     *string // optional "YYYY-MM-DD"
	Pending            bool
	// PendingTransactionID is set on a posted transaction that replaces a
	// pending one under a new ID (Plaid sends remove+add, not modified).
	PendingTransactionID string
	// Personal finance category — Plaid's hierarchical taxonomy.
	// Strings (not enums) so we never need a Go release to add a new PFC.
	// May be "" when Plaid hasn't classified a transaction (rare).
	PFCConfidence string
	PFCPrimary    string
	PFCDetailed   string
	source        *sourceCapture
}

// AccountsResult bundles the institution descriptor and the account list
// returned from /accounts/get + /identity/get.
type AccountsResult struct {
	InstitutionID   *string
	InstitutionName *string
	Accounts        []DiscoveredAccount
	ItemProducts
}

type ItemProducts struct {
	Products  []LinkProduct
	Available []LinkProduct
	Consented []LinkProduct
}

func (p ItemProducts) granted(product LinkProduct) bool {
	if p.Consented != nil {
		return slices.Contains(p.Consented, product)
	}
	// Items without Data Transparency Messaging omit consent metadata.
	return slices.Contains(p.Products, product)
}

func (p ItemProducts) unknown() bool {
	return p.Products == nil && p.Available == nil && p.Consented == nil
}

// AccountsGet and ItemGet return different SDK models with these same fields.
func readItemProducts(item interface {
	GetProducts() []plaid.Products
	GetBilledProducts() []plaid.Products
	GetAvailableProducts() []plaid.Products
	GetConsentedProducts() []plaid.Products
}) ItemProducts {
	products := item.GetProducts()
	if products == nil {
		products = item.GetBilledProducts()
	}
	return ItemProducts{
		Products:  toLinkProducts(products),
		Available: toLinkProducts(item.GetAvailableProducts()),
		Consented: toLinkProducts(item.GetConsentedProducts()),
	}
}

func toLinkProducts(products []plaid.Products) []LinkProduct {
	if products == nil {
		return nil
	}
	result := make([]LinkProduct, len(products))
	for i, product := range products {
		result[i] = LinkProduct(product)
	}
	return result
}

// DiscoveredAccount is the slim view of one Plaid account that the
// discovery flow needs. Holder names land here (from /identity/get) and
// are routed into pii_store — never persisted on the accounts row.
type DiscoveredAccount struct {
	PersistentID   string
	PlaidAccountID string
	Name           string  // official_name preferred, then name — never a holder
	Mask           *string // last 4 (Plaid `mask`)
	Type           string  // raw Plaid type ("depository", "credit", ...)
	Subtype        string  // raw Plaid subtype ("checking", "credit card", ...)
	Currency       string  // ISO; defaults to USD if Plaid omits it
	Balances       ReportedBalances
	HolderNames    []string // from /identity/get; empty when identity unavailable
}

// ReportedBalances keeps a missing account total distinct from an explicit zero.
// Available funds or margin can contradict an empty portfolio but cannot value it.
type ReportedBalances struct {
	Current         decimal.NullDecimal
	currency        string
	hasCashOrMargin bool
}

func readBalances(b plaid.AccountBalance) ReportedBalances {
	// The current Plaid SDK exposes margin loans as an additional response field.
	marginLoan, _ := b.AdditionalProperties["margin_loan_amount"].(float64)
	result := ReportedBalances{currency: b.GetIsoCurrencyCode(), hasCashOrMargin: b.GetAvailable() != 0 || marginLoan != 0}
	if current, _ := b.GetCurrentOk(); current != nil {
		result.Current = decimal.NewNullDecimal(decimal.NewFromFloat(*current))
	}
	return result
}

func (b ReportedBalances) confirmedEmpty() bool {
	return b.Current.Valid && b.Current.Decimal.IsZero() && !b.hasCashOrMargin
}

type LinkProduct string

const (
	LinkTransactions LinkProduct = "transactions"
	LinkInvestments  LinkProduct = "investments"
)

// LinkToken is the result of /link/token/create.
type LinkToken struct {
	Token      string    // pass to Plaid Link
	Expiration time.Time // ~4 hours from issue
	Notice     string
}

// Item is the result of /item/public_token/exchange.
type Item struct {
	AccessToken     string  // bearer — must be encrypted at rest
	ItemID          string  // durable Plaid Item identifier
	InstitutionID   *string // populated when the institution is known
	InstitutionName *string // resolved later via /institutions/get
}

// SDKClient is the production implementation. Wraps a configured plaid.APIClient.
type SDKClient struct {
	api         *plaid.APIClient
	countryCode []plaid.CountryCode
	clientName  string
	language    string
	redirectURI string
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
		api:         plaid.NewAPIClient(apiCfg),
		countryCode: []plaid.CountryCode{plaid.COUNTRYCODE_US, plaid.COUNTRYCODE_CA},
		clientName:  "Offbook",
		language:    "en",
		redirectURI: cfg.RedirectURI,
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

func (c *SDKClient) FetchInstitutionName(ctx context.Context, institutionID string) (string, error) {
	req := plaid.NewInstitutionsGetByIdRequest(institutionID, c.countryCode)
	result, _, err := c.api.PlaidApi.InstitutionsGetById(ctx).InstitutionsGetByIdRequest(*req).Execute()
	institution := result.GetInstitution()
	return institution.GetName(), err
}

func (c *SDKClient) CreateLinkToken(ctx context.Context, userID int64, product LinkProduct) (LinkToken, error) {
	req := plaid.NewLinkTokenCreateRequest(c.clientName, c.language, c.countryCode)
	req.SetUser(*plaid.NewLinkTokenCreateRequestUser(fmt.Sprintf("user-%d", userID)))
	req.SetProducts([]plaid.Products{plaid.Products(product)})
	if product == LinkTransactions {
		transactions := plaid.NewLinkTokenTransactions()
		transactions.SetDaysRequested(plaidMaxTransactionHistoryDays)
		req.SetTransactions(*transactions)
		req.SetOptionalProducts([]plaid.Products{plaid.PRODUCTS_IDENTITY})
		req.SetAdditionalConsentedProducts([]plaid.Products{plaid.PRODUCTS_INVESTMENTS, plaid.PRODUCTS_LIABILITIES})
	}
	return c.createLinkToken(ctx, req)
}

func (c *SDKClient) CreateUpdateLinkToken(ctx context.Context, userID int64, accessToken string, additional []LinkProduct) (LinkToken, error) {
	req := plaid.NewLinkTokenCreateRequest(c.clientName, c.language, c.countryCode)
	req.SetUser(*plaid.NewLinkTokenCreateRequestUser(fmt.Sprintf("user-%d", userID)))
	req.SetAccessToken(accessToken)
	if len(additional) > 0 {
		products := make([]plaid.Products, len(additional))
		for i, product := range additional {
			products[i] = plaid.Products(product)
		}
		req.SetAdditionalConsentedProducts(products)
	}
	// Update mode omits `products` per Plaid's Link update-mode contract.
	return c.createLinkToken(ctx, req)
}

func (c *SDKClient) createLinkToken(ctx context.Context, req *plaid.LinkTokenCreateRequest) (LinkToken, error) {
	if c.redirectURI != "" {
		req.SetRedirectUri(c.redirectURI)
	}

	call := c.api.PlaidApi.LinkTokenCreate(ctx)
	countries := req.CountryCodes
	var notice string
	for {
		req.SetCountryCodes(countries)
		resp, _, err := call.LinkTokenCreateRequest(*req).Execute()
		if err == nil {
			return LinkToken{Token: resp.GetLinkToken(), Expiration: resp.GetExpiration(), Notice: notice}, nil
		}
		details := logLinkTokenFailure(req, err)
		// Production only offers countries enabled for the Plaid account, and every
		// requested product must be enabled in each listed country. Ask for the US
		// alone with the same products: if that works, only Canada was missing
		// something; if not, the problem is shared and the product steps below apply
		// to both countries.
		if len(countries) > 1 && isInvalidInputError(details) {
			req.SetCountryCodes([]plaid.CountryCode{plaid.COUNTRYCODE_US})
			resp, _, err = call.LinkTokenCreateRequest(*req).Execute()
			if err == nil {
				return LinkToken{Token: resp.GetLinkToken(), Expiration: resp.GetExpiration(), Notice: strings.TrimSpace(canadaUnavailableNotice + " " + notice)}, nil
			}
			details = logLinkTokenFailure(req, err)
		}
		if details.GetErrorCode() != invalidProductCode || !slices.Contains(req.Products, plaid.PRODUCTS_TRANSACTIONS) {
			return LinkToken{}, safeLinkTokenError(details)
		}
		// INVALID_PRODUCT does not reliably identify the unavailable add-on.
		// Keep the required product and try each consent separately before giving up.
		switch {
		case len(req.OptionalProducts) > 0:
			req.OptionalProducts = nil
			notice = "Plaid could not request account holder names."
		case len(req.AdditionalConsentedProducts) == 2:
			req.SetAdditionalConsentedProducts([]plaid.Products{plaid.PRODUCTS_INVESTMENTS})
			notice = "This connection won’t request credit and loan details or holder names."
		case slices.Contains(req.AdditionalConsentedProducts, plaid.PRODUCTS_INVESTMENTS):
			req.SetAdditionalConsentedProducts([]plaid.Products{plaid.PRODUCTS_LIABILITIES})
			notice = "This connection won’t request investments or holder names."
		case len(req.AdditionalConsentedProducts) > 0:
			req.AdditionalConsentedProducts = nil
			notice = "Only bank and card transactions were requested."
		default:
			return LinkToken{}, safePlaidDiagnostic("Plaid rejected the connection request with only bank transactions. Share this message with your Offbook administrator.", details)
		}
	}
}

// Every rejected attempt is logged so the server log shows why Plaid refused
// Link and which countries and products that attempt asked for. Only checked
// diagnostics go in: Plaid's free text and unchecked fields can carry account
// names or tokens, so they stay out of the log as they stay out of the page.
func logLinkTokenFailure(req *plaid.LinkTokenCreateRequest, err error) plaid.PlaidError {
	details, parseErr := plaid.ToPlaidError(err)
	errorType, code, requestID, reason := "unstructured", "-", "-", "Plaid returned no structured error"
	if parseErr == nil {
		if details.ErrorType.IsValid() {
			errorType = string(details.ErrorType)
		}
		if c := details.GetErrorCode(); linkErrorCodePattern.MatchString(c) {
			code = c
		}
		if id := details.GetRequestId(); linkRequestIDPattern.MatchString(id) {
			requestID = id
		}
		reason = linkRejectionReasons[code]
		if reason == "" {
			reason = "see Plaid's error reference or the Dashboard log for this request ID"
		}
	}
	log.Printf("plaid link token: rejected countries=%v update=%t products=%v optional=%v consented=%v error_type=%s error_code=%s request_id=%s reason=%q",
		req.CountryCodes, req.GetAccessToken() != "", req.Products, req.OptionalProducts, req.AdditionalConsentedProducts,
		errorType, code, requestID, reason)
	return details
}

// Fixed explanations for the rejections Link setup has hit, from
// https://plaid.com/docs/errors/invalid-input/.
var linkRejectionReasons = map[string]string{
	invalidProductCode:           "a requested product is not enabled for every listed country",
	"INVALID_LINK_CUSTOMIZATION": "the Plaid Dashboard Link customization does not fit this request (countries, language or Data Transparency use case)",
}

func isInvalidInputError(details plaid.PlaidError) bool {
	switch details.GetErrorType() {
	case plaid.PLAIDERRORTYPE_INVALID_INPUT, plaid.PLAIDERRORTYPE_INVALID_REQUEST:
		return true
	}
	return false
}

const (
	canadaUnavailableNotice        = "Canadian banks aren’t available on this Plaid account yet."
	invalidProductCode             = "INVALID_PRODUCT"
	plaidMaxTransactionHistoryDays = 730
)

var (
	linkErrorCodePattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)
	linkRequestIDPattern = regexp.MustCompile(`^[A-Za-z0-9]{1,32}$`)
)

// Link errors are displayed in the connection picker. Keep only machine
// diagnostics from Plaid; the SDK error and free-text fields can carry secrets.
func safeLinkTokenError(details plaid.PlaidError) error {
	return safePlaidDiagnostic("Plaid couldn’t start the connection. Try again. If it still fails, share this message with your Offbook administrator.", details)
}

func safePlaidDiagnostic(message string, details plaid.PlaidError) error {
	code := details.GetErrorCode()
	if linkErrorCodePattern.MatchString(code) {
		message += "\nPlaid error: " + code
	} else if details.ErrorType.IsValid() {
		message += "\nPlaid error: " + string(details.ErrorType)
	}
	if id := details.GetRequestId(); linkRequestIDPattern.MatchString(id) {
		message += "\nPlaid request ID: " + id
	}
	return errors.New(message)
}

func (c *SDKClient) ExchangePublicToken(ctx context.Context, publicToken string) (Item, error) {
	req := plaid.NewItemPublicTokenExchangeRequest(publicToken)
	resp, _, err := c.api.PlaidApi.ItemPublicTokenExchange(ctx).ItemPublicTokenExchangeRequest(*req).Execute()
	if err != nil {
		return Item{}, fmt.Errorf("plaid: item/public_token/exchange: %w", err)
	}
	return Item{
		AccessToken: resp.GetAccessToken(),
		ItemID:      resp.GetItemId(),
		// /item/public_token/exchange does not return institution details;
		// they're populated on the first FetchAccounts call instead.
	}, nil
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

func (c *SDKClient) SyncTransactions(ctx context.Context, accessToken, cursor string, daysRequested int) (SyncTransactionsPage, error) {
	req := plaid.NewTransactionsSyncRequest(accessToken)
	if cursor != "" {
		req.SetCursor(cursor)
	}
	// Opt in to personal_finance_category on every row. Without this flag
	// Plaid omits PFC for new items, so MapPlaidCategory("","") returns
	// (0, false) and the row stays uncategorized — #181.
	opts := plaid.NewTransactionsSyncRequestOptions()
	opts.SetIncludePersonalFinanceCategory(true)
	opts.SetIncludeOriginalDescription(true)
	if cursor == "" && daysRequested > 0 {
		opts.SetDaysRequested(int32(daysRequested))
	}
	req.SetOptions(*opts)
	resp, httpResponse, err := c.api.PlaidApi.TransactionsSync(ctx).TransactionsSyncRequest(*req).Execute()
	if err != nil {
		return SyncTransactionsPage{}, fmt.Errorf("plaid: transactions/sync: %w", err)
	}
	var raw struct {
		Added    []json.RawMessage `json:"added"`
		Modified []json.RawMessage `json:"modified"`
		Removed  []json.RawMessage `json:"removed"`
	}
	err = json.NewDecoder(httpResponse.Body).Decode(&raw)
	_ = httpResponse.Body.Close()
	if err != nil || len(raw.Added) != len(resp.GetAdded()) || len(raw.Modified) != len(resp.GetModified()) ||
		len(raw.Removed) != len(resp.GetRemoved()) {
		return SyncTransactionsPage{}, errors.New("plaid: invalid transactions/sync source rows")
	}
	received := time.Now().UTC()

	page := SyncTransactionsPage{
		Added:      make([]PlaidTransaction, 0, len(resp.GetAdded())),
		Modified:   make([]PlaidTransaction, 0, len(resp.GetModified())),
		Removed:    make([]RemovedPlaidTransaction, 0, len(resp.GetRemoved())),
		NextCursor: resp.GetNextCursor(),
		HasMore:    resp.GetHasMore(),

		UpdateStatus: resp.GetTransactionsUpdateStatus(),
	}
	for _, account := range resp.GetAccounts() {
		if MapAccountType(string(account.GetType()), string(account.GetSubtype())) == "credit_card" {
			page.creditAccountIDs = append(page.creditAccountIDs, account.GetAccountId())
		}
	}
	for i, t := range resp.GetAdded() {
		row := convertPlaidTransaction(t, raw.Added[i])
		row.source = newSourceCapture("bank", "added", row.PlaidAccountID, row.PlaidTransactionID, row.Date, resp.GetRequestId(), received, raw.Added[i])
		page.Added = append(page.Added, row)
	}
	for i, t := range resp.GetModified() {
		row := convertPlaidTransaction(t, raw.Modified[i])
		row.source = newSourceCapture("bank", "modified", row.PlaidAccountID, row.PlaidTransactionID, row.Date, resp.GetRequestId(), received, raw.Modified[i])
		page.Modified = append(page.Modified, row)
	}
	for i, r := range resp.GetRemoved() {
		accountID, id := r.GetAccountId(), r.GetTransactionId()
		page.Removed = append(page.Removed, RemovedPlaidTransaction{
			PlaidAccountID: accountID, PlaidTransactionID: id,
			source: newSourceCapture("bank", "removed", accountID, id, "", resp.GetRequestId(), received, raw.Removed[i]),
		})
	}
	return page, nil
}

// FetchInvestmentTransactions pulls /investments/transactions/get for
// the date window and paginates until the response totals are
// exhausted. Plaid limits one response to 500 rows; we use 250 to stay
// well under and tolerate occasional slow pages. The transactions and
// securities slices come back flattened across all pages.
func (c *SDKClient) FetchInvestmentTransactions(ctx context.Context, accessToken string, accountIDs []string, from, to time.Time) (InvestmentTransactionsResult, error) {
	const pageSize = int32(250)
	startDate := from.UTC().Format("2006-01-02")
	endDate := to.UTC().Format("2006-01-02")

	var out InvestmentTransactionsResult
	seenSecurities := map[string]struct{}{}
	rawSecurities := map[string]json.RawMessage{}
	var offset, total int32
	for {
		req := plaid.NewInvestmentsTransactionsGetRequest(accessToken, startDate, endDate)
		opts := plaid.NewInvestmentsTransactionsGetRequestOptions()
		opts.SetCount(pageSize)
		opts.SetOffset(offset)
		opts.SetAccountIds(accountIDs)
		req.SetOptions(*opts)

		resp, httpResponse, err := c.api.PlaidApi.InvestmentsTransactionsGet(ctx).
			InvestmentsTransactionsGetRequest(*req).Execute()
		if err != nil {
			return InvestmentTransactionsResult{}, fmt.Errorf("plaid: investments/transactions/get: %w", err)
		}
		if offset == 0 {
			total = resp.GetTotalInvestmentTransactions()
		}
		page := resp.GetInvestmentTransactions()
		if total < 0 || resp.GetTotalInvestmentTransactions() != total ||
			int32(len(page)) != min(pageSize, total-offset) {
			return InvestmentTransactionsResult{}, errors.New("plaid: investment history changed during pagination")
		}
		// This SDK version decodes null money and quantities as zero. Check
		// the source fields to distinguish missing values and keep decimal precision.
		var raw struct {
			Rows       []json.RawMessage `json:"investment_transactions"`
			Securities []json.RawMessage `json:"securities"`
		}
		err = json.NewDecoder(httpResponse.Body).Decode(&raw)
		_ = httpResponse.Body.Close()
		if err != nil || len(raw.Rows) != len(page) || len(raw.Securities) != len(resp.GetSecurities()) {
			return InvestmentTransactionsResult{}, errors.New("plaid: invalid investment source rows")
		}
		received := time.Now().UTC()
		for i, it := range page {
			row := convertPlaidInvestmentTransaction(it)
			if err := readInvestmentAmounts(raw.Rows[i], &row); err != nil {
				return InvestmentTransactionsResult{}, errors.New("plaid: invalid investment amounts")
			}
			row.source = newSourceCapture("investment", "investment", row.PlaidAccountID, row.PlaidTransactionID, row.Date, resp.GetRequestId(), received, raw.Rows[i])
			out.Transactions = append(out.Transactions, row)
		}
		for i, s := range resp.GetSecurities() {
			id := s.GetSecurityId()
			if _, dup := seenSecurities[id]; dup {
				continue
			}
			seenSecurities[id] = struct{}{}
			rawSecurities[id] = raw.Securities[i]
			out.Securities = append(out.Securities, convertPlaidSecurity(s))
		}

		offset += int32(len(page))
		if offset >= total {
			break
		}
	}
	for _, row := range out.Transactions {
		if row.PlaidSecurityID != nil {
			row.source.security = rawSecurities[*row.PlaidSecurityID]
		}
	}
	return out, nil
}

func readInvestmentAmounts(raw json.RawMessage, row *PlaidInvestmentTransaction) error {
	var known struct {
		Amount   *decimal.Decimal `json:"amount"`
		Quantity *decimal.Decimal `json:"quantity"`
		Fees     *decimal.Decimal `json:"fees"`
	}
	if err := json.Unmarshal(raw, &known); err != nil {
		return err
	}
	row.MissingAmount = known.Amount == nil
	row.MissingQuantity = known.Quantity == nil
	row.MissingFees = known.Fees == nil
	if known.Fees != nil {
		row.Fees = *known.Fees
	}
	if known.Amount != nil {
		row.Amount = *known.Amount
	}
	if known.Quantity != nil {
		row.Quantity = *known.Quantity
	}
	return nil
}

// FetchHoldings wraps /investments/holdings/get. One call returns the
// full snapshot — no pagination.
func (c *SDKClient) FetchHoldings(ctx context.Context, accessToken string) (HoldingsResult, error) {
	req := plaid.NewInvestmentsHoldingsGetRequest(accessToken)
	resp, httpResponse, err := c.api.PlaidApi.InvestmentsHoldingsGet(ctx).
		InvestmentsHoldingsGetRequest(*req).Execute()
	if err != nil {
		return HoldingsResult{}, fmt.Errorf("plaid: investments/holdings/get: %w", err)
	}
	holdings := resp.GetHoldings()
	// Preserve null quantities and the exact reported total. The SDK uses
	// floating point for the total, which can hide a sub-cent mismatch.
	var amounts struct {
		Accounts []struct {
			Balances struct {
				Current decimal.NullDecimal `json:"current"`
			} `json:"balances"`
		} `json:"accounts"`
		Holdings []struct {
			Quantity *decimal.Decimal `json:"quantity"`
			Value    *decimal.Decimal `json:"institution_value"`
			Price    decimal.Decimal  `json:"institution_price"`
			Cost     *decimal.Decimal `json:"cost_basis"`
		} `json:"holdings"`
	}
	err = json.NewDecoder(httpResponse.Body).Decode(&amounts)
	_ = httpResponse.Body.Close()
	if err != nil || len(amounts.Holdings) != len(holdings) || len(amounts.Accounts) != len(resp.GetAccounts()) {
		return HoldingsResult{}, errors.New("plaid: invalid investment holding amounts")
	}
	out := HoldingsResult{
		Holdings:   make([]PlaidHolding, 0, len(holdings)),
		Securities: make([]PlaidSecurity, 0, len(resp.GetSecurities())),
	}
	for i, h := range holdings {
		costBasis := decimal.Zero
		if cb := amounts.Holdings[i].Cost; cb != nil {
			costBasis = *cb
		}
		currency := ""
		if iso, ok := h.GetIsoCurrencyCodeOk(); ok && iso != nil && *iso != "" {
			currency = *iso
		}
		details, err := json.Marshal(h)
		if err != nil {
			return HoldingsResult{}, err
		}
		known := amounts.Holdings[i]
		holding := PlaidHolding{
			PlaidAccountID:   h.GetAccountId(),
			PlaidSecurityID:  h.GetSecurityId(),
			InstitutionPrice: known.Price,
			MissingCost:      known.Cost == nil,
			details:          string(details),
			CostBasis:        costBasis,
			IsoCurrencyCode:  currency,
			MissingQuantity:  known.Quantity == nil,
			MissingValue:     known.Value == nil,
		}
		if known.Quantity != nil {
			holding.Quantity = *known.Quantity
		}
		if known.Value != nil {
			holding.InstitutionValue = *known.Value
		}
		out.Holdings = append(out.Holdings, holding)
	}
	for _, s := range resp.GetSecurities() {
		out.Securities = append(out.Securities, convertPlaidSecurity(s))
	}
	out.PortfolioBalances = make(map[string]ReportedBalances)
	for i, account := range resp.GetAccounts() {
		kind := MapAccountType(string(account.GetType()), string(account.GetSubtype()))
		if model.IsPortfolioAccountType(kind) {
			id := account.GetAccountId()
			if _, duplicate := out.PortfolioBalances[id]; duplicate {
				return HoldingsResult{}, errors.New("plaid: duplicate investment account in holdings response")
			}
			balance := readBalances(account.GetBalances())
			balance.Current = amounts.Accounts[i].Balances.Current
			out.PortfolioBalances[id] = balance
		}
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

func convertPlaidInvestmentTransaction(it plaid.InvestmentTransaction) PlaidInvestmentTransaction {
	out := PlaidInvestmentTransaction{
		PlaidTransactionID: it.GetInvestmentTransactionId(),
		PlaidAccountID:     it.GetAccountId(),
		Date:               it.GetDate(),
		Name:               it.GetName(),
		Price:              decimal.NewFromFloat(it.GetPrice()),
		Type:               string(it.GetType()),
		Subtype:            string(it.GetSubtype()),
	}
	if sid, ok := it.GetSecurityIdOk(); ok && sid != nil && *sid != "" {
		v := *sid
		out.PlaidSecurityID = &v
	}
	if c, ok := it.GetCancelTransactionIdOk(); ok && c != nil && *c != "" {
		v := *c
		out.CancelTransactionID = &v
	}
	if iso, ok := it.GetIsoCurrencyCodeOk(); ok && iso != nil {
		out.IsoCurrencyCode = *iso
	}
	return out
}

func convertPlaidSecurity(s plaid.Security) PlaidSecurity {
	out := PlaidSecurity{
		PlaidSecurityID: s.GetSecurityId(),
		ISIN:            s.GetIsin(), CUSIP: s.GetCusip(),
	}
	if v, ok := s.GetTickerSymbolOk(); ok && v != nil {
		out.TickerSymbol = *v
	}
	if v, ok := s.GetNameOk(); ok && v != nil {
		out.Name = *v
	}
	if v, ok := s.GetTypeOk(); ok && v != nil {
		out.Type = *v
	}
	if v, ok := s.GetIsoCurrencyCodeOk(); ok && v != nil {
		out.IsoCurrencyCode = *v
	}
	if out.IsoCurrencyCode == "" {
		out.IsoCurrencyCode = "USD"
	}
	if v, ok := s.GetIsCashEquivalentOk(); ok && v != nil {
		out.IsCashEquivalent = *v
	}
	if v, ok := s.GetClosePriceOk(); ok && v != nil {
		out.ClosePrice = decimal.NewFromFloat(*v)
	}
	return out
}

// convertPlaidTransaction uses the original decimal for sync and replay.
// The SDK rounds to float64. Keep Plaid's sign until the ledger mapper runs.
func convertPlaidTransaction(t plaid.Transaction, raw json.RawMessage) PlaidTransaction {
	var fields struct {
		Amount *decimal.Decimal `json:"amount"`
	}
	// Validate in the per-row mapper so a bad amount cannot reject a whole page.
	if err := json.Unmarshal(raw, &fields); err != nil {
		fields.Amount = nil
	}
	out := PlaidTransaction{
		PlaidTransactionID: t.GetTransactionId(),
		PlaidAccountID:     t.GetAccountId(),
		Amount:             fields.Amount,
		Currency:           t.GetIsoCurrencyCode(),
		Name:               t.GetName(),
		Date:               t.GetDate(),
		Pending:            t.GetPending(),
	}
	if out.Currency == "" {
		out.Currency = "USD"
	}
	if pid, ok := t.GetPendingTransactionIdOk(); ok && pid != nil {
		out.PendingTransactionID = *pid
	}
	if mn, ok := t.GetMerchantNameOk(); ok && mn != nil && *mn != "" {
		v := *mn
		out.MerchantName = &v
	}
	if ad, ok := t.GetAuthorizedDateOk(); ok && ad != nil && *ad != "" {
		v := *ad
		out.AuthorizedDate = &v
	}
	if pfc, ok := t.GetPersonalFinanceCategoryOk(); ok && pfc != nil {
		out.PFCConfidence = pfc.GetConfidenceLevel()
		out.PFCPrimary = pfc.GetPrimary()
		out.PFCDetailed = pfc.GetDetailed()
	}
	return out
}
