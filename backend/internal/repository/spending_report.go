package repository

import (
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// reportRateSQL is what one unit of transaction tx was worth in the report's
// currency (quote) on its day, or NULL without a rate. It needs chosenAssetJoin.
const reportRateSQL = `CASE WHEN tx.asset_id = quote.id THEN 1 ELSE (
            SELECT p.price FROM prices p
            WHERE p.asset_id = COALESCE(m.chosen_asset_id, tx.asset_id) AND p.quote_asset_id = quote.id AND p.price > 0
              AND p.as_of <= (tx.transaction_date::timestamp AT TIME ZONE 'UTC')
            ORDER BY p.as_of DESC, p.id LIMIT 1
        ) END`

const chosenAssetJoin = `LEFT JOIN (` + AssetMatchesSQL + `) m ON m.account_id = tx.account_id AND m.asset_id = tx.asset_id`

// A line filed under Income is income whatever its sign: a payroll correction
// or a taken-back reward lowers income and is no spending. Elsewhere money in
// with a category is a refund and lowers spending, and money in without one is
// income.
func incomeLine(line string) string {
	return "(txn_in_income_category(" + line + ".category_id) OR " + line + ".amount > 0 AND NOT " + line + ".is_refund)"
}

func spendingLine(line string) string {
	return "(" + line + ".amount <> 0 AND NOT " + incomeLine(line) + ")"
}

// Keep the original split/refund amount for classification. A missing historical
// rate leaves reported_amount NULL so each aggregate can report its completeness.
func pricedSpendLines(db, reportingCurrency *gorm.DB) *gorm.DB {
	return db.Table("spend_lines AS l").
		Select(`l.*, `+incomeLine("l")+` AS is_income, `+spendingLine("l")+` AS is_spending,
            COALESCE(NULLIF(tx.merchant_name, ''), NULLIF(tx.description_clean, ''), tx.description, 'Unknown') AS merchant,
            l.amount * `+reportRateSQL+` AS reported_amount, tx.tags AS tags, a.account_type AS account_type`).
		Joins("JOIN transactions tx ON tx.id = l.id").
		Joins("JOIN accounts a ON a.id = tx.account_id").
		Joins(chosenAssetJoin).
		Joins("CROSS JOIN (?) AS quote", reportingCurrency).
		Where("l.deleted_at IS NULL AND l.kind = 'flow' AND NOT l.is_transfer")
}

func reportCurrency(db *gorm.DB, book Book) *gorm.DB {
	return db.Table("users u").Joins("JOIN assets c ON c.id = u.primary_currency_asset_id").
		Select("c.id, c.symbol").Where("u.id = ?", book.CurrencyOf)
}

func (s AccountSet) lines(query *gorm.DB) *gorm.DB {
	condition, value := s.where("l.user_id", "l.account_id")
	return query.Where(condition, value)
}

// spendLines are the priced flow lines whose numbers count in a book's
// reports. Every shared account counts; a personal book counts its own.
func spendLines(db *gorm.DB, book Book) *gorm.DB {
	return book.Balances.lines(pricedSpendLines(db, reportCurrency(db, book)))
}

// namedSpendLines are the priced flow lines whose names may be shown: only
// accounts whose transactions are readable in full.
func namedSpendLines(db *gorm.DB, book Book) *gorm.DB {
	return book.Flows.lines(pricedSpendLines(db, reportCurrency(db, book)))
}

// Budget limits and opening carry are entered in USD. Reports translate them
// using the rate on the report date. Without that rate, the entire budget
// report uses USD so its limits and spending can still be compared.
type BudgetQuote struct {
	AssetID    int64
	Symbol     string
	USDRate    decimal.Decimal
	USDAssetID int64
}

func budgetQuote(db, reportingCurrency *gorm.DB, on time.Time) (BudgetQuote, error) {
	var q BudgetQuote
	day := on.UTC().Truncate(24 * time.Hour)
	err := db.Raw(`
		SELECT CASE WHEN fx.price IS NULL THEN usd.id ELSE report.id END AS asset_id,
		       CASE WHEN fx.price IS NULL THEN usd.symbol ELSE report.symbol END AS symbol,
		       COALESCE(fx.price, 1) AS usd_rate, usd.id AS usd_asset_id
		FROM assets usd CROSS JOIN (?) report
		LEFT JOIN LATERAL (
		    SELECT p.price FROM prices p
		    WHERE p.asset_id = usd.id AND p.quote_asset_id = report.id
		      AND p.price > 0 AND p.as_of <= ?
		    ORDER BY p.as_of DESC, p.id LIMIT 1
		) fx ON usd.id <> report.id
		WHERE usd.kind = 'fiat' AND usd.symbol = 'USD'`, reportingCurrency, day).Scan(&q).Error
	if err == nil && q.AssetID == 0 {
		err = ErrNotFound
	}
	return q, err
}

func budgetSpendLines(db *gorm.DB, book Book, quoteID int64) *gorm.DB {
	return book.Balances.lines(pricedSpendLines(db, db.Raw("SELECT ?::bigint AS id", quoteID)))
}

const cashFlowTotals = `COALESCE(SUM(t.reported_amount) FILTER (WHERE t.is_income), 0) AS inflow,
            COALESCE(SUM(-t.reported_amount) FILTER (WHERE t.is_spending), 0) AS outflow,
            COALESCE(BOOL_AND(t.reported_amount IS NOT NULL OR t.amount = 0), TRUE) AS complete`

func reportPeriod(db, lines *gorm.DB, from, to time.Time) (CashFlow, error) {
	lines = lines.Where("l.transaction_date >= ? AND l.transaction_date < ?", from, to)
	var totals CashFlow
	err := db.Table("(?) AS t", lines).Select(cashFlowTotals).Scan(&totals).Error
	return totals, err
}

func signedCategories(db, lines *gorm.DB, from, to time.Time) ([]CategoryAggregate, error) {
	lines = lines.Where("l.transaction_date >= ? AND l.transaction_date < ?", from, to)
	var rows []CategoryAggregate
	err := db.Table("(?) AS t", lines).
		Select(`t.category_id, COALESCE(c.name, 'Uncategorized') AS name,
            COALESCE(SUM(t.reported_amount), 0) AS amount,
            BOOL_AND(t.reported_amount IS NOT NULL OR t.amount = 0) AS complete`).
		Joins("LEFT JOIN categories c ON c.id = t.category_id").
		Group("t.category_id, c.name").Order("ABS(COALESCE(SUM(t.reported_amount), 0)) DESC, t.category_id").Scan(&rows).Error
	return rows, err
}

type BudgetActual struct {
	Amount      decimal.Decimal
	MissingRate bool
}

const budgetActual = `COALESCE(SUM(-t.reported_amount), 0) AS amount,
    COUNT(*) FILTER (WHERE t.reported_amount IS NULL) > 0 AS missing_rate`

func reportedExpenses(db, lines *gorm.DB, from, to time.Time) *gorm.DB {
	lines = lines.Where("l.transaction_date >= ? AND l.transaction_date < ?", from, to)
	return db.Table("(?) AS t", lines).Where("t.is_spending")
}

func budgetSpendByPeriod(db, lines *gorm.DB, unit string, from, to time.Time) (map[time.Time]BudgetActual, error) {
	var rows []struct {
		Bucket time.Time
		BudgetActual
	}
	err := reportedExpenses(db, lines, from, to).
		Select("date_trunc(?, t.transaction_date::timestamp) AT TIME ZONE 'UTC' AS bucket, "+budgetActual, unit).
		Group("bucket").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := make(map[time.Time]BudgetActual, len(rows))
	for _, row := range rows {
		out[row.Bucket.UTC()] = row.BudgetActual
	}
	return out, nil
}

func reportCategories(db, lines *gorm.DB, from, to time.Time) ([]CategorySpendItem, error) {
	rows := []CategorySpendItem{}
	err := reportedExpenses(db, lines, from, to).
		Select(`t.category_id, COALESCE(c.name, 'Uncategorized') AS name,
            ` + categoryColorSQL("c") + ` AS color, COALESCE(SUM(-t.reported_amount), 0) AS amount,
            BOOL_AND(t.reported_amount IS NOT NULL) AS complete`).
		Joins("LEFT JOIN categories c ON c.id = t.category_id").
		Group("t.category_id, c.name, " + categoryColorSQL("c")).
		Having("SUM(-t.reported_amount) <> 0 OR NOT BOOL_AND(t.reported_amount IS NOT NULL)").
		Order("amount DESC, t.category_id").Scan(&rows).Error
	return rows, err
}

func reportCashFlow(db, lines *gorm.DB, from, to time.Time) ([]CashFlowDay, error) {
	lines = lines.Where("l.transaction_date >= ? AND l.transaction_date < ?", from, to)
	var rows []CashFlowDay
	err := db.Table("(?) AS t", lines).
		Select("t.transaction_date AS day, " + cashFlowTotals).
		Group("day").Order("day").Scan(&rows).Error
	return rows, err
}

func reportCategoryTrend(db, lines *gorm.DB, through time.Time, months int) ([]CategoryMonthAmount, error) {
	if months <= 0 {
		months = 6
	}
	through = through.UTC()
	end := time.Date(through.Year(), through.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	var rows []CategoryMonthAmount
	err := reportedExpenses(db, lines, end.AddDate(0, -months, 0), end).
		Select(`t.category_id, COALESCE(c.name, 'Uncategorized') AS name,
			date_trunc('month', t.transaction_date::timestamp) AT TIME ZONE 'UTC' AS month,
			COALESCE(SUM(-t.reported_amount), 0) AS amount,
			BOOL_AND(t.reported_amount IS NOT NULL) AS complete`).
		Joins("LEFT JOIN categories c ON c.id = t.category_id").
		Group("t.category_id, c.name, month").Order("month, name, t.category_id").Scan(&rows).Error
	return rows, err
}

func reportTopMerchants(db, lines *gorm.DB, from, to time.Time, limit int) ([]MerchantSpendItem, error) {
	if limit <= 0 {
		limit = 10
	}
	merchants := reportedExpenses(db, lines, from, to).
		Where("t.account_type <> ?", "loan").
		Select(`t.merchant, COALESCE(SUM(-t.reported_amount), 0) AS amount,
			COUNT(DISTINCT t.id) AS count, BOOL_AND(t.reported_amount IS NOT NULL) AS priced`).
		Group("t.merchant")
	// An unpriced merchant can change the ranking even below the requested limit.
	var rows []MerchantSpendItem
	err := db.Table("(?) AS merchants", merchants).
		Select("merchant, amount, count, BOOL_AND(priced) OVER () AS complete").
		Where("amount > 0 OR NOT priced").
		Order("amount DESC, merchant").Limit(limit).Scan(&rows).Error
	return rows, err
}
