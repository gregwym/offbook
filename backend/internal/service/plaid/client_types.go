package plaid

import (
	"slices"
	"time"

	"github.com/plaid/plaid-go/v40/plaid"
	"github.com/shopspring/decimal"
)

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
	// StockPlanAccounts names accounts reported as stock plans by the provider.
	StockPlanAccounts map[string]bool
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
	PriceDate        string // Day of the price, YYYY-MM-DD; empty when Plaid does not say.
	InstitutionValue decimal.Decimal
	CostBasis        decimal.Decimal // 0 with MissingCost when Plaid returns null
	IsoCurrencyCode  string
	// VestedQuantity and VestedValue are nil when absent or null and a
	// pointer to zero when the provider explicitly reported zero.
	VestedQuantity   *decimal.Decimal
	VestedValue      *decimal.Decimal
	StockPlanAccount bool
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
	// ConsentExpiresAt is nil when the bank schedules no end of consent.
	ConsentExpiresAt *time.Time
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
// are saved with the account's identity details, not on the accounts row.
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
