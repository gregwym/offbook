package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// Groupings a report may aggregate its lines by.
const (
	ReportByCategory = "category"
	ReportByMerchant = "merchant"
	ReportByAccount  = "account"
)

// Directions a report detail may read lines in.
const (
	ReportIncome   = "income"
	ReportSpending = "spending"
	ReportNet      = "net"
)

// ReportLineFilter narrows report lines by the dimensions people filter on.
// Values inside one dimension are alternatives (union); dimensions combine by
// intersection. Uncategorized adds rows with no category to CategoryIDs.
type ReportLineFilter struct {
	AccountIDs    []int64
	CategoryIDs   []int64
	Uncategorized bool
	Merchants     []string
	Tags          []string
}

// apply puts the filter on report lines aliased l.
func (f ReportLineFilter) apply(q *gorm.DB) *gorm.DB {
	if len(f.AccountIDs) > 0 {
		q = q.Where("l.account_id IN ?", f.AccountIDs)
	}
	switch {
	case len(f.CategoryIDs) > 0 && f.Uncategorized:
		q = q.Where("(l.category_id IN ? OR l.category_id IS NULL)", f.CategoryIDs)
	case len(f.CategoryIDs) > 0:
		q = q.Where("l.category_id IN ?", f.CategoryIDs)
	case f.Uncategorized:
		q = q.Where("l.category_id IS NULL")
	}
	if len(f.Merchants) > 0 {
		q = q.Where(`COALESCE(NULLIF(tx.merchant_name, ''), NULLIF(tx.description_clean, ''), tx.description, 'Unknown') IN ?`, f.Merchants)
	}
	if len(f.Tags) > 0 {
		q = q.Where("tx.tags && ?::text[]", pq.StringArray(f.Tags))
	}
	return q
}

// ReportDayRow is one day of one group of report lines. Income and Spending
// are both positive when money came in or went out; Spending is negative for
// a net refund. Complete is false when a line on that side had no exchange
// rate for its day and was left out of the converted amount.
type ReportDayRow struct {
	Day              time.Time
	Key              string
	ID               *int64
	Name             string
	Color            string
	Income           decimal.Decimal
	Spending         decimal.Decimal
	IncomeComplete   bool
	SpendingComplete bool
	// Count is the number of distinct priced transactions in the group that
	// day. A split transaction appears in each group it has a line in.
	Count int64
}

// ReportAccountOptionRow and ReportCategoryOptionRow are one selectable
// account or category of a report.
type ReportAccountOptionRow struct {
	ID   int64
	Name string
}

type ReportCategoryOptionRow struct {
	ID    *int64
	Name  string
	Color string
}

// ReportOptionRows are the values a book's visible lines offer as filters.
type ReportOptionRows struct {
	Accounts   []ReportAccountOptionRow
	Categories []ReportCategoryOptionRow
	Merchants  []string
	Tags       []string
}

// ReportSelection narrows a detail to the group picked in a summary or a
// trend bucket part. Zero fields do not narrow.
type ReportSelection struct {
	CategoryID    *int64
	Uncategorized bool
	Merchant      *string
	AccountID     *int64
}

// ReportTxnRow is one original transaction of a detail page, with the sum of
// the matched lines' amounts in the selected direction.
type ReportTxnRow struct {
	TransactionID      int64
	Date               time.Time
	Merchant           string
	AccountID          int64
	AccountName        string
	Amount             decimal.Decimal
	Categories         model.Tags
	Refund             bool
	PrincipalRepayment bool
	// LoanPart is which part of a loan payment the row is (receipt, interest,
	// escrow or fees) on a principal-paid detail page.
	LoanPart string
	Split    bool
}

// ReportMissingRow is one original currency of the lines left out of converted
// totals because they had no exchange rate on their trade day.
type ReportMissingRow struct {
	Currency string
	Income   decimal.Decimal
	Spending decimal.Decimal
	Count    int64
}

// reportLines are the priced lines whose numbers a report summary adds up:
// every account that counts in the book, whether or not it may be named.
func reportLines(db *gorm.DB, book Book) *gorm.DB {
	return book.Balances.lines(pricedSpendLines(db, reportCurrency(db, book)))
}

func reportRange(lines *gorm.DB, from, to time.Time, filter ReportLineFilter) *gorm.DB {
	lines = lines.Where("l.transaction_date >= ? AND l.transaction_date < ?", from, to)
	return filter.apply(lines)
}

// reportVisibleLines are the lines a book reports on, without pricing them.
// Options use it so they offer only values that appear in a visible income,
// spending or refund line of the book's counted accounts. A shared book asks
// only for categories, whose totals it shows; personal lists use named lines.
func reportVisibleLines(db *gorm.DB, book Book) *gorm.DB {
	return book.Balances.lines(db.Table("spend_lines AS l").
		Joins("JOIN transactions tx ON tx.id = l.id").
		Where("l.deleted_at IS NULL AND l.kind = 'flow' AND NOT l.is_transfer").
		Select(`l.*, COALESCE(NULLIF(tx.merchant_name, ''), NULLIF(tx.description_clean, ''), tx.description, 'Unknown') AS merchant, tx.tags AS tags`))
}

// ReportDays aggregates the book's lines in [from, to) by day and by category,
// merchant or account. The same line rules as Insights apply through spendLines.
func (r *DashboardRepository) ReportDays(ctx context.Context, book Book, from, to time.Time, groupBy string, filter ReportLineFilter) ([]ReportDayRow, error) {
	db := r.db.WithContext(ctx)
	lines := reportRange(reportLines(db, book), from, to, filter)
	var selectExpr, groupExpr string
	switch groupBy {
	case ReportByMerchant:
		selectExpr = `NULL::bigint AS id, t.merchant AS name, ''::text AS color`
		groupExpr = `t.merchant`
	case ReportByAccount:
		selectExpr = `t.account_id AS id, COALESCE(a.name, 'Unknown') AS name, ''::text AS color`
		groupExpr = `t.account_id, a.name`
	default:
		selectExpr = `t.category_id AS id, COALESCE(c.name, 'Uncategorized') AS name, ` + categoryColorSQL("c") + ` AS color`
		groupExpr = `t.category_id, c.name, ` + categoryColorSQL("c")
	}
	var rows []ReportDayRow
	err := db.Table("(?) AS t", lines).
		Joins("LEFT JOIN categories c ON c.id = t.category_id").
		Joins("LEFT JOIN accounts a ON a.id = t.account_id").
		Select(`t.transaction_date AS day, ` + selectExpr + `,
			COALESCE(SUM(t.reported_amount) FILTER (WHERE t.amount > 0 AND NOT t.is_refund), 0) AS income,
			COALESCE(SUM(-t.reported_amount) FILTER (WHERE t.amount < 0 OR t.is_refund), 0) AS spending,
			COALESCE(BOOL_AND(CASE WHEN t.amount > 0 AND NOT t.is_refund
				THEN (t.reported_amount IS NOT NULL OR t.amount = 0) ELSE TRUE END), TRUE) AS income_complete,
			COALESCE(BOOL_AND(CASE WHEN t.amount < 0 OR t.is_refund
				THEN (t.reported_amount IS NOT NULL OR t.amount = 0) ELSE TRUE END), TRUE) AS spending_complete,
			COUNT(DISTINCT t.id) FILTER (WHERE t.reported_amount IS NOT NULL OR t.amount = 0) AS count`).
		Group("t.transaction_date, " + groupExpr).
		Order("day").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for i := range rows {
		row := &rows[i]
		row.Day = row.Day.UTC()
		switch groupBy {
		case ReportByMerchant:
			row.Key = "merchant:" + row.Name
		case ReportByAccount:
			row.Key = fmt.Sprintf("account:%d", *row.ID)
		default:
			if row.ID == nil {
				row.Key = "category:none"
			} else {
				row.Key = fmt.Sprintf("category:%d", *row.ID)
			}
		}
	}
	return rows, nil
}

// ReportCount is the number of distinct priced transactions among the book's
// lines in [from, to) that match the filter.
func (r *DashboardRepository) ReportCount(ctx context.Context, book Book, from, to time.Time, filter ReportLineFilter) (int64, error) {
	db := r.db.WithContext(ctx)
	lines := reportRange(reportLines(db, book), from, to, filter)
	var count int64
	err := db.Table("(?) AS t", lines).
		Where("t.reported_amount IS NOT NULL OR t.amount = 0").
		Select("COUNT(DISTINCT t.id)").Scan(&count).Error
	return count, err
}

// ReportMissing lists the lines in [from, to) that had no exchange rate on
// their trade day, summed in their own currency. They are left out of
// converted totals.
func (r *DashboardRepository) ReportMissing(ctx context.Context, book Book, from, to time.Time, filter ReportLineFilter) ([]ReportMissingRow, error) {
	db := r.db.WithContext(ctx)
	lines := reportRange(reportLines(db, book), from, to, filter)
	var rows []ReportMissingRow
	err := db.Table("(?) AS t", lines).
		Where("t.reported_amount IS NULL AND t.amount <> 0").
		Joins("JOIN transactions tx ON tx.id = t.id").
		Joins("JOIN assets own ON own.id = tx.asset_id").
		Select(`own.symbol AS currency,
			COALESCE(SUM(t.amount) FILTER (WHERE t.amount > 0 AND NOT t.is_refund), 0) AS income,
			COALESCE(SUM(-t.amount) FILTER (WHERE t.amount < 0 OR t.is_refund), 0) AS spending,
			COUNT(DISTINCT t.id) AS count`).
		Group("own.symbol").Order("own.symbol").Scan(&rows).Error
	return rows, err
}

// ReportOptions lists the filter values the book's visible lines offer:
// categories always, and withPersonal accounts, merchants and tags too.
func (r *DashboardRepository) ReportOptions(ctx context.Context, book Book, withPersonal bool) (*ReportOptionRows, error) {
	db := r.db.WithContext(ctx)
	out := &ReportOptionRows{}
	if err := db.Table("(?) AS t", reportVisibleLines(db, book)).
		Joins("LEFT JOIN categories c ON c.id = t.category_id").
		Select("t.category_id AS id, COALESCE(c.name, 'Uncategorized') AS name, " + categoryColorSQL("c") + " AS color").
		Group("t.category_id, c.name, " + categoryColorSQL("c")).
		Order("COALESCE(c.name, 'Uncategorized'), t.category_id NULLS LAST, t.category_id").
		Scan(&out.Categories).Error; err != nil {
		return nil, err
	}
	if !withPersonal {
		return out, nil
	}
	if err := db.Table("(?) AS t", reportVisibleLines(db, book)).
		Joins("LEFT JOIN accounts a ON a.id = t.account_id").
		Select("t.account_id AS id, COALESCE(a.name, 'Unknown') AS name").
		Group("t.account_id, a.name").
		Order("COALESCE(a.name, 'Unknown'), t.account_id").
		Scan(&out.Accounts).Error; err != nil {
		return nil, err
	}
	if err := db.Table("(?) AS t", reportVisibleLines(db, book)).
		Distinct("t.merchant").Order("t.merchant").Pluck("t.merchant", &out.Merchants).Error; err != nil {
		return nil, err
	}
	if err := db.Table("(?) AS t", reportVisibleLines(db, book)).
		Joins("CROSS JOIN LATERAL unnest(t.tags) AS tag").
		Distinct("tag").Order("tag").Pluck("tag", &out.Tags).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// reportTxnQuery builds the one predicate summary groups and detail pages
// share for a direction, filter, group selection and priced lines. It returns
// the query over the detail's per-line rows and the SQL amount expression of
// the direction: Income keeps money in positive, Spending keeps money out
// positive (a refund negative) and Net keeps the ledger sign.
func (r *DashboardRepository) reportTxnQuery(db *gorm.DB, book Book, from, to time.Time, direction string, filter ReportLineFilter, selection ReportSelection) (*gorm.DB, string, error) {
	lines := reportRange(reportLines(db, book), from, to, filter)
	q := db.Table("(?) AS t", lines).
		Joins("LEFT JOIN categories c ON c.id = t.category_id").
		Joins("LEFT JOIN accounts a ON a.id = t.account_id").
		Where("t.reported_amount IS NOT NULL")
	if selection.Uncategorized {
		q = q.Where("t.category_id IS NULL")
	} else if selection.CategoryID != nil {
		q = q.Where("t.category_id = ?", *selection.CategoryID)
	}
	if selection.Merchant != nil {
		q = q.Where("t.merchant = ?", *selection.Merchant)
	}
	if selection.AccountID != nil {
		q = q.Where("t.account_id = ?", *selection.AccountID)
	}
	var amountExpr string
	switch direction {
	case ReportIncome:
		q = q.Where("(t.amount > 0 AND NOT t.is_refund)")
		amountExpr = "t.reported_amount"
	case ReportSpending:
		q = q.Where("(t.amount < 0 OR t.is_refund)")
		amountExpr = "-t.reported_amount"
	case ReportNet:
		q = q.Where("t.amount <> 0")
		amountExpr = "t.reported_amount"
	default:
		return nil, "", fmt.Errorf("unknown report direction %q", direction)
	}
	return q, amountExpr, nil
}

// ReportTransactions returns one page of matched original transactions in
// [from, to), newest first, with the count and amount sum of every page of
// the same selection. Each transaction adds only its matched lines: another
// split of the same original is not included. Unpriced lines are left out so
// the summed amounts equal the converted value of the summary selection.
func (r *DashboardRepository) ReportTransactions(ctx context.Context, book Book, from, to time.Time, direction string, filter ReportLineFilter, selection ReportSelection, limit, offset int) ([]ReportTxnRow, int64, decimal.Decimal, error) {
	db := r.db.WithContext(ctx)
	base, amountExpr, err := r.reportTxnQuery(db, book, from, to, direction, filter, selection)
	if err != nil {
		return nil, 0, decimal.Zero, err
	}
	var totals struct {
		Total  int64
		Amount decimal.Decimal
	}
	if err := base.Session(&gorm.Session{}).
		Select("COUNT(DISTINCT t.id) AS total, COALESCE(SUM(" + amountExpr + "), 0) AS amount").
		Scan(&totals).Error; err != nil {
		return nil, 0, decimal.Zero, err
	}
	if totals.Total == 0 || int64(offset) >= totals.Total {
		return []ReportTxnRow{}, totals.Total, totals.Amount, nil
	}
	var rows []ReportTxnRow
	err = base.Session(&gorm.Session{}).
		Select(`t.id AS transaction_id, t.transaction_date AS date, t.merchant, t.account_id,
			COALESCE(a.name, 'Unknown') AS account_name,
			SUM(` + amountExpr + `) AS amount,
			BOOL_AND(t.is_refund) AS refund,
			BOOL_OR(t.amount > 0 AND a.account_type = 'loan') AS principal_repayment,
			(SELECT COUNT(*) FROM spend_lines sl WHERE sl.id = t.id) > 1 AS split,
			ARRAY_AGG(DISTINCT COALESCE(c.name, 'Uncategorized')) AS categories`).
		Group("t.id, t.transaction_date, t.merchant, t.account_id, a.name").
		Order("t.transaction_date DESC, t.id DESC").
		Limit(limit).Offset(offset).
		Scan(&rows).Error
	if err != nil {
		return nil, 0, decimal.Zero, err
	}
	for i := range rows {
		rows[i].Date = rows[i].Date.UTC()
	}
	return rows, totals.Total, totals.Amount, nil
}

// ReportsOnlyAmount sums the directed amount of the lines an account set
// reports on, without reading or returning any named row. It applies the same
// date range, filter, selection and unpriced-line rule as ReportTransactions.
// A merchant selection names lines the accounts shared for reports only may
// not offer, so it contributes nothing.
func (r *DashboardRepository) ReportsOnlyAmount(ctx context.Context, book Book, accounts AccountSet, from, to time.Time, direction string, filter ReportLineFilter, selection ReportSelection) (decimal.Decimal, error) {
	if selection.Merchant != nil || selection.AccountID != nil {
		return decimal.Zero, nil
	}
	db := r.db.WithContext(ctx)
	scoped := book
	scoped.Balances, scoped.Flows = accounts, accounts
	base, amountExpr, err := r.reportTxnQuery(db, scoped, from, to, direction, filter, selection)
	if err != nil {
		return decimal.Zero, err
	}
	var total decimal.Decimal
	err = base.Session(&gorm.Session{}).Select("COALESCE(SUM(" + amountExpr + "), 0)").Scan(&total).Error
	return total, err
}

// ReportFlowsFrom is the first day of income or spending the Reports summary
// reads, or nil when the book has none. It uses the same lines and exclusions
// as the summary: transfer-only, hidden, non-flow and zero rows do not start
// the coverage.
func (r *DashboardRepository) ReportFlowsFrom(ctx context.Context, book Book) (*time.Time, error) {
	db := r.db.WithContext(ctx)
	lines := spendLines(db, book).Where("l.amount <> 0")
	var date sql.NullTime
	err := db.Table("(?) AS t", lines).Select("MIN(t.transaction_date)").Row().Scan(&date)
	if err != nil || !date.Valid {
		return nil, err
	}
	return new(date.Time.UTC()), nil
}

// ReportHistoryFrom is the first day of the book's ledger that Reports may
// show, or nil when there is none. It follows the accounts whose numbers count
// in the book (Balances), named or not: history_from carries only a date, and
// leaving out reports-only accounts would hide their earlier months. An opening
// can only move back to another visible entry, already in this minimum. Looking
// up the whole connection would let accounts outside the book determine the
// date.
func (r *DashboardRepository) ReportHistoryFrom(ctx context.Context, book Book) (*time.Time, error) {
	condition, value := book.Balances.where("t.user_id", "t.account_id")
	var date sql.NullTime
	err := r.db.WithContext(ctx).Raw(
		`SELECT MIN(t.transaction_date) FROM transactions t
		 WHERE t.deleted_at IS NULL AND t.hidden_at IS NULL AND `+condition, value).Row().Scan(&date)
	if err != nil || !date.Valid {
		return nil, err
	}
	return new(date.Time.UTC()), nil
}
