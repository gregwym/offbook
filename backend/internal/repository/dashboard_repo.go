package repository

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// DashboardSummaryAggregates is the raw aggregate output from a single
// /dashboard/summary call. All monetary values are computed in Postgres
// (NUMERIC arithmetic) and arrive in Go as shopspring/decimal so we never
// touch them as floats. Net worth is NOT here: it's derived in the
// service through the single valuation derivation (#282/#344), so a
// missing price surfaces as incomplete instead of a silent $0.
type DashboardSummaryAggregates struct {
	FlowComplete     bool
	Income           decimal.Decimal // SUM(amount) WHERE amount > 0
	Spending         decimal.Decimal // SUM(-amount) WHERE amount < 0 — returned positive
	AccountCount     int64
	TransactionCount int64
	ByCategory       []CategoryAggregate
}

// CategoryAggregate is one row of the by-category spending breakdown.
type CategoryAggregate struct {
	Complete   bool
	CategoryID *int64
	Name       string // "Uncategorized" when CategoryID is nil
	Amount     decimal.Decimal
}

// CategorySpendItem is one row of the spend-by-category chart, enriched
// with the category's color so the frontend pie slices stay consistent
// with the budget bars.
type CategorySpendItem struct {
	Complete   bool
	CategoryID *int64
	Name       string // "Uncategorized" when CategoryID is nil
	Color      string // explicit or default category hex; empty for Uncategorized
	Amount     decimal.Decimal
}

// CashFlow is income and spending, both positive. Complete is false when an
// amount in it has no exchange rate for its day.
type CashFlow struct {
	Complete bool
	Inflow   decimal.Decimal
	Outflow  decimal.Decimal
}

// CashFlowDay is the CashFlow of one day.
type CashFlowDay struct {
	Day time.Time
	CashFlow
}

// CategoryMonthAmount is one (category, month) bucket of the month-over-month
// spending trend. Amount is positive (outflow sign flipped), same convention
// as CategorySpendItem.
type CategoryMonthAmount struct {
	Complete   bool
	CategoryID *int64
	Name       string // "Uncategorized" when CategoryID is nil
	Month      time.Time
	Amount     decimal.Decimal
}

// MerchantSpendItem is one row of the top-merchants rollup. Amount is
// positive (outflow sign flipped).
type MerchantSpendItem struct {
	Complete bool
	Merchant string
	Amount   decimal.Decimal
	Count    int64
}

// TradeKindAggregate is one row of the trade rollup surfaced to the AI
// context builder. Values are user-primary-currency strings to preserve
// NUMERIC precision across the wire; the LLM sees stable decimal text.
type TradeKindAggregate struct {
	Kind       string
	LegCount   int64
	GrossValue decimal.Decimal
}

// RecurringTxnRow is one flow, non-transfer, outflow transaction — a real
// row, never derived data (#368). Amount carries its original sign
// (negative); the service takes the absolute value for display and cost
// math.
type RecurringTxnRow struct {
	Merchant string
	// The transaction's own currency, and its rate to the report's that day.
	Currency string
	Rate     decimal.NullDecimal
	Amount   decimal.Decimal
	Date     time.Time
}

// Holding is what an account holds of one asset, before it is priced.
type Holding struct {
	AccountID int64
	AssetID   int64
	// Quantity is the reported total, including unvested units. Valuation
	// includes CountedQuantity only (vested units when VestingTracked).
	Quantity               decimal.Decimal
	CountedQuantity        decimal.Decimal
	UnvestedQuantity       decimal.Decimal
	UnknownVestingQuantity decimal.Decimal
	VestingState           string
	VestingReason          string
	VestingTracked         bool
	// Mapped marks a total made of the current reports that map to the asset.
	Mapped             bool
	Kind               string
	Symbol             string
	BalanceUnconfirmed bool
	// AccountCurrencyID is the currency the account reports its balance in.
	// AccountCurrency is its symbol, empty when it is not a real currency.
	AccountCurrencyID int64
	AccountCurrency   string
	// Cost basis and ownership details used by the after-tax estimate (#1261).
	CostBasis      *decimal.Decimal
	UnitsDiffer    bool
	AccountOwnerID int64
	AccountName    string
	AccountType    string
	TaxTreatment   string
	// FixedAsset is true for a fixed asset account and for the loans that
	// point at one in the same book (#1243). A loan whose asset is not in the
	// book stays a liability and counts as Debt (#1357).
	FixedAsset bool
}

// DashboardRepository runs the read-only queries behind reports. Every query
// takes the Book it may read. Holdings are not priced here: the caller values
// them through the one valuation derivation, so a missing price surfaces as
// incomplete instead of a silent $0 (#282).
type DashboardRepository struct {
	db *gorm.DB
}

func NewDashboardRepository(db *gorm.DB) *DashboardRepository {
	return &DashboardRepository{db: db}
}

// Currency is the currency the book reports in.
func (r *DashboardRepository) Currency(ctx context.Context, book Book) (model.Asset, error) {
	var currency model.Asset
	err := reportCurrency(r.db.WithContext(ctx), book).Scan(&currency).Error
	if err == nil && currency.ID == 0 {
		err = ErrNotFound
	}
	return currency, err
}

// Summarize aggregates over [from, to). The account count is current; income,
// spending, transaction count and categories belong to the period. Transfers
// and hidden lines are excluded, as in every other report.
// onlyCash leaves out investment-account and non-cash rows from the
// transaction count, as a limited key without Investments must not count them.
func (r *DashboardRepository) Summarize(ctx context.Context, book Book, from, to time.Time, onlyCash ...bool) (*DashboardSummaryAggregates, error) {
	out := &DashboardSummaryAggregates{}
	db := r.db.WithContext(ctx)

	condition, value := book.Balances.where("user_id", "id")
	if err := db.Table("accounts").Where("deleted_at IS NULL").Where(condition, value).
		Count(&out.AccountCount).Error; err != nil {
		return nil, err
	}
	condition, value = book.Balances.where("user_id", "account_id")
	count := db.Table("transactions").
		Where("deleted_at IS NULL AND transaction_date >= ? AND transaction_date < ?", from, to).
		Where(condition, value)
	if len(onlyCash) > 0 && onlyCash[0] {
		count = count.
			Where("account_id NOT IN (SELECT id FROM accounts WHERE account_type IN ('investment', 'crypto', 'fixed_asset'))").
			Where("asset_id IN (SELECT id FROM assets WHERE kind = 'fiat')")
	}
	if err := count.Count(&out.TransactionCount).Error; err != nil {
		return nil, err
	}

	totals, err := reportPeriod(db, spendLines(db, book), from, to)
	if err != nil {
		return nil, err
	}
	out.Income, out.Spending, out.FlowComplete = totals.Inflow, totals.Outflow, totals.Complete
	out.ByCategory, err = signedCategories(db, spendLines(db, book), from, to)
	return out, err
}

// SpendByCategory is spending net of refunds by category over [from, to),
// largest first.
func (r *DashboardRepository) SpendByCategory(ctx context.Context, book Book, from, to time.Time) ([]CategorySpendItem, error) {
	db := r.db.WithContext(ctx)
	return reportCategories(db, spendLines(db, book), from, to)
}

// CashFlowByDay returns the days in [from, to) that have income or spending,
// oldest first.
func (r *DashboardRepository) CashFlowByDay(ctx context.Context, book Book, from, to time.Time) ([]CashFlowDay, error) {
	db := r.db.WithContext(ctx)
	return reportCashFlow(db, spendLines(db, book), from, to)
}

// CategoryTrend is spending by (category, month) over the last `months`
// calendar months. Months without spending are absent.
func (r *DashboardRepository) CategoryTrend(ctx context.Context, book Book, through time.Time, months int) ([]CategoryMonthAmount, error) {
	db := r.db.WithContext(ctx)
	return reportCategoryTrend(db, spendLines(db, book), through, months)
}

// TopMerchants is spending net of refunds by merchant over [from, to), largest
// first. A row without a merchant name uses its short name (payeeName).
func (r *DashboardRepository) TopMerchants(ctx context.Context, book Book, from, to time.Time, limit int) ([]MerchantSpendItem, error) {
	if err := storeNames(ctx, r.db, book.Balances); err != nil {
		return nil, err
	}
	db := r.db.WithContext(ctx)
	return reportTopMerchants(db, spendLines(db, book), from, to, limit)
}

// TradeSummaryByKind counts trades over [from, to) by the kind of asset, with
// their value at today's price. Fiat legs are excluded. Alongside paired trades
// it counts a positive, unpaired non-cash flow explicitly filed under
// Investment Buys as one buy; no cash leg is assumed.
func (r *DashboardRepository) TradeSummaryByKind(ctx context.Context, book Book, from, to time.Time) ([]TradeKindAggregate, error) {
	db := r.db.WithContext(ctx)
	condition, value := book.Balances.where("t.user_id", "t.account_id")
	var rows []TradeKindAggregate
	err := db.Raw(`
		SELECT a.kind, COUNT(*) AS leg_count,
		       COALESCE(SUM(ABS(t.amount) * price.price), 0) AS gross_value
		FROM transactions t
		JOIN assets a ON a.id = t.asset_id
		LEFT JOIN (`+AssetMatchesSQL+`) m ON m.account_id = t.account_id AND m.asset_id = t.asset_id
		LEFT JOIN categories c ON c.id = t.category_id
		LEFT JOIN categories p ON p.id = c.parent_id
		CROSS JOIN (?) quote
		LEFT JOIN LATERAL (
			SELECT p.price FROM prices p
			WHERE p.asset_id = COALESCE(m.chosen_asset_id, t.asset_id) AND p.quote_asset_id = quote.id AND p.as_of <= NOW()
			ORDER BY p.as_of DESC LIMIT 1
		) price ON TRUE
		WHERE t.deleted_at IS NULL
		  AND a.kind <> 'fiat'
		  AND t.transaction_date >= ? AND t.transaction_date < ?
		  AND `+condition+`
		  AND (
		    t.transfer_pair_id IS NOT NULL
		    OR (
		      t.kind = ? AND t.amount > 0 AND t.transfer_pair_id IS NULL
		      AND NOT (a.kind = 'crypto' AND UPPER(a.symbol) IN ('USDC', 'USDT'))
		      AND (c.slug = ? OR p.slug = ?)
		    )
		  )
		GROUP BY a.kind
		ORDER BY gross_value DESC
	`, reportCurrency(db, book), from, to, value, model.KindFlow, model.InvestmentBuysCategorySlug, model.InvestmentBuysCategorySlug).Scan(&rows).Error
	return rows, err
}

// HasPendingHoldings reports whether an account still waits for its first
// holdings from the bank.
func (r *DashboardRepository) HasPendingHoldings(ctx context.Context, accounts AccountSet) (bool, error) {
	condition, value := accounts.where("a.user_id", "a.id")
	var pending bool
	err := r.db.WithContext(ctx).Raw(`
		SELECT EXISTS (
			SELECT 1 FROM accounts a
			WHERE a.deleted_at IS NULL AND `+condition+` AND `+holdingsPendingSQL+`
		)`, value).Scan(&pending).Error
	return pending, err
}

// fixedAssetCondition is the SQL condition marking an account as part of
// Fixed assets (#1243, #1357). A loan belongs only when the fixed asset it
// points at is in the same book: a shared loan whose asset stays private must
// go to Debt, not reduce an asset the reader cannot see. The returned value
// is the argument for the condition's placeholders.
func fixedAssetCondition(accounts AccountSet, alias string) (string, any) {
	linked, value := accounts.where("fa.user_id", "fa.id")
	return "(" + alias + ".account_type = 'fixed_asset' OR (" + alias + ".account_type = 'loan' AND EXISTS (" +
		"SELECT 1 FROM accounts fa WHERE fa.id = " + alias + ".fixed_asset_account_id AND fa.deleted_at IS NULL AND " + linked +
		")))", value
}

// Holdings returns what the accounts hold now, without zero quantities.
func (r *DashboardRepository) Holdings(ctx context.Context, accounts AccountSet) ([]Holding, error) {
	condition, value := accounts.where("p.user_id", "p.account_id")
	fixedCondition, fixedValue := fixedAssetCondition(accounts, "a")
	var rows []Holding
	err := r.db.WithContext(ctx).Raw(`
		SELECT p.account_id, p.asset_id, p.quantity, p.mapped, held.kind, held.symbol,
		       `+currentUnconfirmedSQL+` AS balance_unconfirmed,
		       a.primary_quote_asset_id AS account_currency_id, currency.symbol AS account_currency,
		       p.cost_basis, p.units_differ, a.user_id AS account_owner_id, a.name AS account_name,
		       a.account_type, COALESCE(a.tax_treatment, 'taxable') AS tax_treatment,
		       `+fixedCondition+` AS fixed_asset
		FROM `+currentPositionsSQL+`
		JOIN accounts a ON a.id = p.account_id AND a.user_id = p.user_id AND a.deleted_at IS NULL
		JOIN assets held ON held.id = p.asset_id
		LEFT JOIN assets currency ON currency.id = a.primary_quote_asset_id AND currency.kind = 'fiat'
		WHERE p.quantity <> 0 AND `+condition+`
		ORDER BY held.kind, held.symbol, p.asset_id, p.account_id
	`, fixedValue, value).Scan(&rows).Error
	if err != nil {
		return rows, err
	}
	timeline, err := LoadVestingTimeline(ctx, r.db, accounts)
	if err != nil {
		return nil, err
	}
	at := time.Now().UTC()
	for i := range rows {
		applyHoldingVesting(&rows[i], timeline, at)
	}
	return rows, nil
}

// applyHoldingVesting fills the valuation split of a holding from its total
// reported quantity and evidence learned up to the instant.
func applyHoldingVesting(h *Holding, timeline VestingTimeline, at time.Time) {
	stockPlan := timeline.StockPlan[h.AccountID] && h.Kind == model.AssetKindEquity
	split := timeline.Split(h.Quantity, h.AccountID, h.AssetID, stockPlan, at, h.Mapped)
	h.CountedQuantity, h.UnvestedQuantity, h.UnknownVestingQuantity = split.CountedQuantity, split.UnvestedQuantity, split.UnknownQuantity
	h.VestingState, h.VestingReason, h.VestingTracked = split.State, split.Reason, split.Tracked
}

// CountedQuantity is what valuation includes.
func (h Holding) CountedQuantityValue() decimal.Decimal {
	if h.VestingTracked {
		return h.CountedQuantity
	}
	return h.Quantity
}

// VestingPartial is true while some units lack a vesting state.
func (h Holding) VestingPartial() bool {
	return h.VestingTracked && (h.UnknownVestingQuantity.IsPositive() ||
		h.VestingState == model.VestingPartial || h.VestingState == model.VestingUnknown)
}

// HoldingsAt returns what the accounts held at a past instant, one row per
// asset: the sum of the ledger up to then. The caller values it in a single
// currency, so no account is named.
//
// An opening_balance row is the balance before an asset's first known row
// (ADR-0017), whatever date it was written on. Months before a statement or a
// connection therefore include the starting balance (#528). Before the first
// row the history is unknown and nothing is returned (#680). See openingDaysSQL
// for the day a holding found on a connection counts from, and splitDaysSQL for
// the day a stock split does.
func (r *DashboardRepository) HoldingsAt(ctx context.Context, accounts AccountSet, at time.Time) ([]Holding, error) {
	days, err := r.HoldingsOn(ctx, accounts, []time.Time{at})
	if err != nil {
		return nil, err
	}
	return days[0], nil
}

// CardPendingAfter is what is still pending on each bank-linked credit card from
// days after `day`. Such a card shows its posted balance (service.CardBalance).
func (r *DashboardRepository) CardPendingAfter(ctx context.Context, accounts AccountSet, day time.Time) (map[int64]decimal.Decimal, error) {
	condition, value := accounts.where("a.user_id", "a.id")
	var rows []struct {
		ID      int64
		Pending decimal.Decimal
	}
	err := r.db.WithContext(ctx).Raw(`
		SELECT a.id, SUM(t.amount) AS pending
		FROM accounts a
		JOIN transactions t ON t.account_id = a.id AND t.user_id = a.user_id AND t.asset_id = a.primary_quote_asset_id
		WHERE a.account_type = 'credit_card' AND (a.plaid_item_id IS NOT NULL OR a.plaid_account_id IS NOT NULL)
		  AND t.pending AND t.deleted_at IS NULL AND t.transaction_date > ?::date AND `+condition+`
		GROUP BY a.id
	`, day.Format(time.DateOnly), value).Scan(&rows).Error
	out := make(map[int64]decimal.Decimal, len(rows))
	for _, row := range rows {
		out[row.ID] = row.Pending
	}
	return out, err
}

// HoldingsOn is HoldingsAt for several instants, one result per instant, in
// one read of the ledger. An instant that has not passed yet also counts what
// the connected accounts report now.
func (r *DashboardRepository) HoldingsOn(ctx context.Context, accounts AccountSet, instants []time.Time) ([][]Holding, error) {
	out := make([][]Holding, len(instants))
	at := make(map[string][]int, len(instants))
	var closed []string
	now := time.Now()
	for i, instant := range instants {
		day := instant.Format(time.DateOnly)
		at[day] = append(at[day], i)
		if instant.Before(now) {
			closed = append(closed, day)
			continue
		}
		rows, err := r.holdings(ctx, accounts, day, true)
		if err != nil {
			return nil, err
		}
		out[i] = holdingsOf(rows)
	}
	if len(closed) == 0 {
		return out, nil
	}
	rows, err := r.holdings(ctx, accounts, strings.Join(closed, ","), false)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		for _, i := range at[row.Day.Format(time.DateOnly)] {
			out[i] = append(out[i], row.Holding)
		}
	}
	return out, nil
}

type dayHolding struct {
	Holding
	Day time.Time
}

func holdingsOf(rows []dayHolding) []Holding {
	var out []Holding
	for _, row := range rows {
		out = append(out, row.Holding)
	}
	return out
}

// readDayHoldings reads the holdings of each day, comma-separated YYYY-MM-DD,
// one row per account and asset. An open day is read on its own. The ledger is
// added up once, into steps between the asked days: days_before is how many of
// them end before a row counts. Each day then adds steps, not ledger rows.
func (r *DashboardRepository) readDayHoldings(ctx context.Context, accounts AccountSet, days string, open bool) ([]dayHolding, error) {
	join, err := ledgerDays(ctx, r.db, accounts)
	if err != nil {
		return nil, err
	}
	condition, value := accounts.where("t.user_id", "t.account_id")
	fixedCondition, fixedValue := fixedAssetCondition(accounts, "a")
	args := []any{days, model.KindOpeningBalance, value, fixedValue}
	positions := trendPositions(open, days, accounts, &args)
	// Keep accounts separate until vesting is applied: one account's unvested
	// units must never be deducted from another account's holding.
	var rows []dayHolding
	err = r.db.WithContext(ctx).Raw(`
		WITH asked AS MATERIALIZED (
			SELECT ARRAY(SELECT DISTINCT unnest(string_to_array(?, ',')::date[]) ORDER BY 1) AS days
		), steps AS MATERIALIZED (
			SELECT t.user_id, t.account_id, t.asset_id,
			       t.kind = ? AND began.amount IS NULL AND a.account_type <> 'fixed_asset' AS whole_opening,
			       width_bucket(`+ledgerDaySQL+` - 1, asked.days) AS days_before,
			       SUM(`+ledgerAmountSQL+`) AS quantity
			FROM asked, transactions t `+join+`
			JOIN accounts a ON a.id = t.account_id AND a.user_id = t.user_id
			WHERE t.deleted_at IS NULL AND `+condition+`
			GROUP BY 1, 2, 3, 4, 5
		), balances AS (
			SELECT d.day, s.user_id, s.account_id, s.asset_id,
			       SUM(s.quantity) FILTER (WHERE s.whole_opening OR s.days_before < d.n) AS quantity
			FROM steps s, asked, unnest(asked.days) WITH ORDINALITY AS d(day, n)
			GROUP BY d.day, d.n, s.user_id, s.account_id, s.asset_id
			HAVING MIN(s.days_before) < d.n
		)
		SELECT p.day, p.account_id, p.asset_id, SUM(p.quantity) AS quantity, held.kind, held.symbol,
		       BOOL_OR(`+currentUnconfirmedSQL+`) IS TRUE AS balance_unconfirmed, BOOL_OR(p.mapped) AS mapped,
		       MAX(a.account_type) AS account_type,
		       BOOL_OR(`+fixedCondition+`) AS fixed_asset
		FROM (`+positions+`) p
		JOIN accounts a ON a.id = p.account_id AND a.user_id = p.user_id
		JOIN assets held ON held.id = p.asset_id
		GROUP BY p.day, p.account_id, p.asset_id, held.kind, held.symbol
		HAVING SUM(p.quantity) <> 0
		ORDER BY p.day, p.account_id, p.asset_id
	`, args...).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	timeline, err := LoadVestingTimeline(ctx, r.db, accounts)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		row := &rows[i]
		row.Day = row.Day.UTC()
		applyHoldingVesting(&row.Holding, timeline, row.Day.AddDate(0, 0, 1).Add(-time.Nanosecond))
	}
	return rows, nil
}

// HoldingsByAccountAt is HoldingsAt for every account at once, grouped by
// account. It reads the ledger once instead of once per account.
func (r *DashboardRepository) HoldingsByAccountAt(ctx context.Context, accounts AccountSet, at time.Time) (map[int64][]Holding, error) {
	rows, err := r.readDayHoldings(ctx, accounts, at.Format(time.DateOnly), !at.Before(time.Now()))
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]Holding, len(rows))
	for _, row := range rows {
		holding := row.Holding
		holding.AccountID = 0
		out[row.AccountID] = append(out[row.AccountID], holding)
	}
	return out, nil
}

// holdings reads the holdings of each day, merging accounts that hold the same
// asset.
func (r *DashboardRepository) holdings(ctx context.Context, accounts AccountSet, days string, open bool) ([]dayHolding, error) {
	rows, err := r.readDayHoldings(ctx, accounts, days, open)
	if err != nil {
		return nil, err
	}
	type dayAsset struct {
		day, asset int64
		fixed      bool
		debt       bool
	}
	byKey := map[dayAsset]*dayHolding{}
	reasons := map[dayAsset][]string{}
	var order []dayAsset
	for i := range rows {
		row := &rows[i]
		k := dayAsset{row.Day.Unix(), row.AssetID, row.FixedAsset, model.IsLiabilityAccountType(row.AccountType)}
		if row.VestingReason != "" {
			reasons[k] = append(reasons[k], row.VestingReason)
		}
		current, ok := byKey[k]
		if !ok {
			copyRow := *row
			copyRow.AccountID = 0
			byKey[k], order = &copyRow, append(order, k)
			continue
		}
		current.Quantity = current.Quantity.Add(row.Quantity)
		current.CountedQuantity = current.CountedQuantity.Add(row.CountedQuantity)
		current.UnvestedQuantity = current.UnvestedQuantity.Add(row.UnvestedQuantity)
		current.UnknownVestingQuantity = current.UnknownVestingQuantity.Add(row.UnknownVestingQuantity)
		current.BalanceUnconfirmed = current.BalanceUnconfirmed || row.BalanceUnconfirmed
		current.VestingTracked = current.VestingTracked || row.VestingTracked
		switch {
		case current.VestingState == model.VestingUnknown || row.VestingState == model.VestingUnknown:
			if row.VestingState != "" {
				current.VestingState = model.VestingUnknown
			}
		case current.VestingState == model.VestingPartial || row.VestingState == model.VestingPartial:
			if row.VestingState != "" {
				current.VestingState = model.VestingPartial
			}
		case row.VestingState != "":
			current.VestingState = model.VestingComplete
		}
	}
	out := make([]dayHolding, 0, len(order))
	for _, k := range order {
		row := byKey[k]
		if row.Quantity.IsZero() {
			continue
		}
		if row.VestingTracked {
			if row.UnknownVestingQuantity.IsPositive() {
				if row.VestingState != model.VestingUnknown {
					row.VestingState = model.VestingPartial
				}
			}
			row.VestingReason = strings.Join(uniqueStrings(reasons[k]), "; ")
		}
		out = append(out, *row)
	}
	slices.SortStableFunc(out, func(a, b dayHolding) int {
		if !a.Day.Equal(b.Day) {
			return a.Day.Compare(b.Day)
		}
		switch {
		case a.AssetID < b.AssetID:
			return -1
		case a.AssetID > b.AssetID:
			return 1
		case a.FixedAsset != b.FixedAsset:
			if !a.FixedAsset {
				return -1
			}
			return 1
		case model.IsLiabilityAccountType(a.AccountType) != model.IsLiabilityAccountType(b.AccountType):
			if !model.IsLiabilityAccountType(a.AccountType) {
				return -1
			}
			return 1
		}
		return 0
	})
	return out, nil
}

func uniqueStrings(in []string) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// RecurringCandidates returns every spending row in the book's history, by
// merchant then date. The service finds the repeating charges, so its rules
// stay in one testable place.
func (r *DashboardRepository) RecurringCandidates(ctx context.Context, book Book) ([]RecurringTxnRow, error) {
	if err := storeNames(ctx, r.db, book.Balances); err != nil {
		return nil, err
	}
	condition, value := book.Balances.where("tx.user_id", "tx.account_id")
	db := r.db.WithContext(ctx)
	var rows []RecurringTxnRow
	err := db.Raw(`
		SELECT
			`+reportPayee("tx")+` AS merchant,
			own.symbol AS currency, `+reportRateSQL+` AS rate,
			tx.amount, tx.transaction_date AS date
		FROM transactions tx
		JOIN assets own ON own.id = tx.asset_id
		JOIN accounts acct ON acct.id = tx.account_id AND acct.account_type <> 'loan'
		`+payeeNameJoin("tx")+`
		`+chosenAssetJoin+`
		CROSS JOIN (?) AS quote
		WHERE tx.deleted_at IS NULL
		  AND `+notUncountedCategory("tx.category_id")+`
		  AND `+notIncomeCategory("tx.category_id")+`
		  AND tx.hidden_at IS NULL
		  AND tx.kind = 'flow'
		  AND tx.amount < 0
		  AND `+condition+`
		ORDER BY merchant, tx.transaction_date
	`, reportCurrency(db, book), value).Scan(&rows).Error
	for i := range rows {
		rows[i].Date = rows[i].Date.UTC()
	}
	return rows, err
}

// EarliestFlowDate is where the book's income and spending history starts, or
// nil when it has none. Averages skip the months before it (#692). Every
// account whose numbers count in the book starts that history.
func (r *DashboardRepository) EarliestFlowDate(ctx context.Context, book Book) (*time.Time, error) {
	return r.transactionDate(ctx, book.Balances, "MIN(t.transaction_date) FILTER (WHERE t.kind = 'flow')")
}

// EarliestEntryDate is the day of the first ledger entry of any kind that the
// book counts, or nil when there is none.
func (r *DashboardRepository) EarliestEntryDate(ctx context.Context, book Book) (*time.Time, error) {
	return r.transactionDate(ctx, book.Balances, "MIN("+ledgerDaySQL+")")
}

// EarliestEntryDatesByAccount is EarliestEntryDate for every account at once,
// read in one pass over the ledger instead of one pass per account.
func (r *DashboardRepository) EarliestEntryDatesByAccount(ctx context.Context, accounts AccountSet) (map[int64]time.Time, error) {
	join, err := ledgerDays(ctx, r.db, accounts)
	if err != nil {
		return nil, err
	}
	condition, value := accounts.where("t.user_id", "t.account_id")
	var rows []struct {
		AccountID int64
		Day       time.Time
	}
	err = r.db.WithContext(ctx).Raw(
		`SELECT t.account_id, MIN(`+ledgerDaySQL+`) AS day FROM transactions t `+join+
			` WHERE t.deleted_at IS NULL AND `+condition+` GROUP BY t.account_id`, value).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[int64]time.Time, len(rows))
	for _, row := range rows {
		out[row.AccountID] = row.Day.UTC()
	}
	return out, nil
}

// LatestTransactionDate is how far the book's transactions reach, or nil when
// it has none. A charge has stopped only when the book has moved past it
// (#653).
func (r *DashboardRepository) LatestTransactionDate(ctx context.Context, book Book) (*time.Time, error) {
	return r.transactionDate(ctx, book.Balances, "MAX(t.transaction_date)")
}

func (r *DashboardRepository) transactionDate(ctx context.Context, accounts AccountSet, aggregate string) (*time.Time, error) {
	condition, value := accounts.where("t.user_id", "t.account_id")
	join := ""
	if strings.Contains(aggregate, "began") {
		var err error
		if join, err = ledgerDays(ctx, r.db, accounts); err != nil {
			return nil, err
		}
	}
	var date sql.NullTime
	err := r.db.WithContext(ctx).Raw(
		`SELECT `+aggregate+` FROM transactions t `+join+` WHERE t.deleted_at IS NULL AND `+condition, value).Row().Scan(&date)
	if err != nil || !date.Valid {
		return nil, err
	}
	return new(date.Time.UTC()), nil
}

// AccountInfo describes one account of a report.
type AccountInfo struct {
	ID              int64
	Name            string
	AccountType     string
	OwnerUserID     int64
	CurrencyID      int64
	Currency        string
	HoldingsPending bool
	// CheckedFrom and CheckedTo are when the balances of the account were last
	// read from its institution or entered: the earliest and the latest of its
	// assets. Nil while one of them has no report.
	CheckedFrom, CheckedTo *time.Time
}

// Accounts lists the open accounts in the set.
func (r *DashboardRepository) Accounts(ctx context.Context, accounts AccountSet) ([]AccountInfo, error) {
	condition, value := accounts.where("a.user_id", "a.id")
	var rows []AccountInfo
	err := r.db.WithContext(ctx).Raw(`
		SELECT a.id, a.name, a.account_type, a.user_id AS owner_user_id,
		       currency.id AS currency_id, currency.symbol AS currency,
		       `+holdingsPendingSQL+` AS holdings_pending,
		       CASE WHEN COUNT(p.id) = COUNT(seen.as_of) THEN MIN(seen.as_of) END AS checked_from,
		       CASE WHEN COUNT(p.id) = COUNT(seen.as_of) THEN MAX(seen.as_of) END AS checked_to
		FROM accounts a
		JOIN assets currency ON currency.id = a.primary_quote_asset_id
		LEFT JOIN `+currentPositionsSQL+` ON p.deleted_at IS NULL AND p.account_id = a.id
		LEFT JOIN LATERAL (
		       SELECT o.as_of
		       FROM account_balance_observations o
		       WHERE o.account_id = a.id AND o.asset_id = p.asset_id AND o.user_id = a.user_id
		       ORDER BY o.as_of DESC LIMIT 1
		   ) seen ON TRUE
		WHERE a.deleted_at IS NULL AND `+condition+`
		GROUP BY a.id, currency.id
		ORDER BY a.id
	`, value).Scan(&rows).Error
	return rows, err
}
