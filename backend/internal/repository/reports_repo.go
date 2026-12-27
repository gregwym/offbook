package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Groupings a report may aggregate its lines by.
const (
	ReportByCategory = "category"
	ReportByMerchant = "merchant"
	ReportByAccount  = "account"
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

// ReportMissingRow is one original currency of the lines left out of converted
// totals because they had no exchange rate on their trade day.
type ReportMissingRow struct {
	Currency string
	Income   decimal.Decimal
	Spending decimal.Decimal
	Count    int64
}

func reportLines(db *gorm.DB, book Book) *gorm.DB {
	return book.Flows.lines(pricedSpendLines(db, reportCurrency(db, book)))
}

func reportRange(lines *gorm.DB, from, to time.Time, filter ReportLineFilter) *gorm.DB {
	lines = lines.Where("l.transaction_date >= ? AND l.transaction_date < ?", from, to)
	return filter.apply(lines)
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
		selectExpr = `t.category_id AS id, COALESCE(c.name, 'Uncategorized') AS name, COALESCE(c.color, '') AS color`
		groupExpr = `t.category_id, c.name, c.color`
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
// show, or nil when there is none. An opening can only move back to another
// visible entry, already in this minimum. Looking up the whole connection
// would let accounts outside the book determine the date.
func (r *DashboardRepository) ReportHistoryFrom(ctx context.Context, book Book) (*time.Time, error) {
	condition, value := book.Flows.where("t.user_id", "t.account_id")
	var date sql.NullTime
	err := r.db.WithContext(ctx).Raw(
		`SELECT MIN(t.transaction_date) FROM transactions t
		 WHERE t.deleted_at IS NULL AND t.hidden_at IS NULL AND `+condition, value).Row().Scan(&date)
	if err != nil || !date.Valid {
		return nil, err
	}
	return new(date.Time.UTC()), nil
}
