package repository

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// PrincipalPaid is the net of the ledger rows of loan payment groups in a
// range: the payment received less the interest, escrow and fees it was used
// for, which is the principal paid. Present is false when the range has no
// loan payment row at all. Complete is false when a row had no exchange rate
// on its day.
type PrincipalPaid struct {
	Present  bool
	Amount   decimal.Decimal
	Complete bool
}

// LoanFilter narrows principal paid to some accounts, and to the loans that
// have no fixed asset behind them or to those that have one.
type LoanFilter struct {
	AccountIDs []int64
	Unsecured  *bool
}

func principalPaidLines(db *gorm.DB, book Book, accounts AccountSet, from, to time.Time, loans LoanFilter) *gorm.DB {
	condition, value := accounts.where("tx.user_id", "tx.account_id")
	lines := db.Table("transactions AS tx").
		Joins("JOIN accounts a ON a.id = tx.account_id").
		Joins(payeeNameJoin("tx")).
		Joins(chosenAssetJoin).
		Joins("CROSS JOIN (?) AS quote", reportCurrency(db, book)).
		Where("tx.kind = ? AND tx.deleted_at IS NULL AND tx.hidden_at IS NULL AND tx.loan_payment_id IS NOT NULL", model.KindFlow).
		Where("tx.transaction_date >= ? AND tx.transaction_date < ?", from, to).
		Where(condition, value)
	if len(loans.AccountIDs) > 0 {
		lines = lines.Where("tx.account_id IN ?", loans.AccountIDs)
	}
	if loans.Unsecured != nil {
		lines = lines.Where("a.unsecured = ?", *loans.Unsecured)
	}
	return lines.Select(`tx.id, tx.user_id, tx.account_id, tx.category_id, tx.transaction_date, tx.amount,
		tx.loan_payment_part, a.unsecured,
		` + reportPayee("tx") + ` AS merchant,
		tx.tags, tx.amount * ` + reportRateSQL + ` AS reported_amount`)
}

// PrincipalPaid totals the net of loan payment rows in [from, to). It reads
// every row of a payment group, including a receipt filed under Transfer, so
// the net is always the principal the group paid down.
func (r *DashboardRepository) PrincipalPaid(ctx context.Context, book Book, from, to time.Time, loans LoanFilter) (PrincipalPaid, error) {
	db := r.db.WithContext(ctx)
	var row struct {
		Count    int64
		Amount   decimal.Decimal
		Complete bool
	}
	err := db.Table("(?) AS t", principalPaidLines(db, book, book.Balances, from, to, loans)).
		Select(`COUNT(*) AS count, COALESCE(SUM(t.reported_amount), 0) AS amount,
			COALESCE(BOOL_AND(t.reported_amount IS NOT NULL OR t.amount = 0), TRUE) AS complete`).
		Scan(&row).Error
	if err != nil {
		return PrincipalPaid{}, err
	}
	return PrincipalPaid{Present: row.Count > 0, Amount: row.Amount, Complete: row.Complete}, nil
}

// PrincipalPaidDay is the principal paid on one day on the loans of one kind,
// or a direct payment into fixed assets. Loan tells a loan ledger row from a
// direct payment, and AssetID names the fixed asset share (nil is Other fixed
// assets) when the asset is visible to the book.
type PrincipalPaidDay struct {
	Day       time.Time
	Unsecured bool
	Loan      bool
	AssetID   *int64
	AssetName string
	Amount    decimal.Decimal
	Complete  bool
}

// PrincipalPaidDays gives PrincipalPaid by day and kind of loan, so one query
// serves a range total and its trend. Days without a loan payment row are left
// out.
func (r *DashboardRepository) PrincipalPaidDays(ctx context.Context, book Book, from, to time.Time, loans LoanFilter) ([]PrincipalPaidDay, error) {
	db := r.db.WithContext(ctx)
	var days []PrincipalPaidDay
	err := db.Table("(?) AS t", principalPaidLines(db, book, book.Balances, from, to, loans)).
		Select(`t.transaction_date AS day, t.unsecured, COALESCE(SUM(t.reported_amount), 0) AS amount,
			BOOL_AND(t.reported_amount IS NOT NULL OR t.amount = 0) AS complete`).
		Group("t.transaction_date, t.unsecured").Order("t.transaction_date, t.unsecured").
		Scan(&days).Error
	return days, err
}

// PrincipalPaidTransactions returns one page of the loan payment rows whose
// net PrincipalPaid totals, newest first, with the count and net of every
// page of the same selection. Unpriced rows are left out so the amounts add
// up to the converted total.
func (r *DashboardRepository) PrincipalPaidTransactions(ctx context.Context, book Book, from, to time.Time, loans LoanFilter, limit, offset int) ([]ReportTxnRow, int64, decimal.Decimal, error) {
	db := r.db.WithContext(ctx)
	if err := storeNames(ctx, r.db, book.Listed); err != nil {
		return nil, 0, decimal.Zero, err
	}
	base := db.Table("(?) AS t", principalPaidLines(db, book, book.Listed, from, to, loans)).
		Joins("LEFT JOIN categories c ON c.id = t.category_id").
		Joins("LEFT JOIN accounts a ON a.id = t.account_id").
		Where("t.reported_amount IS NOT NULL OR t.amount = 0")
	var totals struct {
		Total  int64
		Amount decimal.Decimal
	}
	if err := base.Session(&gorm.Session{}).
		Select("COUNT(DISTINCT t.id) AS total, COALESCE(SUM(t.reported_amount), 0) AS amount").
		Scan(&totals).Error; err != nil {
		return nil, 0, decimal.Zero, err
	}
	if totals.Total == 0 || int64(offset) >= totals.Total {
		return []ReportTxnRow{}, totals.Total, totals.Amount, nil
	}
	var rows []ReportTxnRow
	err := base.Session(&gorm.Session{}).
		Select(`t.id AS transaction_id, t.transaction_date AS date, t.merchant, t.account_id,
			COALESCE(a.name, 'Unknown') AS account_name,
			SUM(t.reported_amount) AS amount,
			BOOL_AND(t.amount > 0 AND t.category_id IS NOT NULL
				AND ` + notIncomeCategory("t.category_id") + ` AND ` + notUncountedCategory("t.category_id") + `) AS refund,
			COALESCE(MAX(t.loan_payment_part), '') AS loan_part,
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
