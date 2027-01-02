package repository

import (
	"context"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// OutflowFilter narrows the money that went into fixed assets or repaid debt
// (#1243). LoansOnly keeps only loan ledger rows, for "Principal paid".
type OutflowFilter struct {
	AccountIDs []int64
	Unsecured  *bool
	AssetID    *int64
	Other      bool
	LoansOnly  bool
}

func accountSetSQL(ownerColumn, accountColumn string, set AccountSet) (string, []any) {
	switch {
	case set.owner != 0 && set.withHidden:
		return ownerColumn + " = ?", []any{set.owner}
	case set.owner != 0:
		return "(" + ownerColumn + " = ? AND " + Shown(accountColumn) + ")", []any{set.owner}
	case len(set.ids) == 0:
		return "FALSE", nil
	default:
		marks := make([]string, len(set.ids))
		args := make([]any, len(set.ids))
		for i, id := range set.ids {
			marks[i] = "?"
			args[i] = id
		}
		return accountColumn + " IN (" + strings.Join(marks, ", ") + ")", args
	}
}

func outflowIn(column string, ids []int64) (string, []any) {
	marks := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		marks[i] = "?"
		args[i] = id
	}
	return column + " IN (" + strings.Join(marks, ", ") + ")", args
}

// outflowBaseSQL is the union of the two ways money goes into fixed assets:
// loan payment ledger rows (secured, or unsecured for debt repaid) and direct
// payments whose category is in the Fixed assets tree. A consistent split
// replaces its parent row, as it does in spend_lines.
func outflowBaseSQL(book Book, from, to time.Time, f OutflowFilter) (string, []any) {
	var parts []string
	var args []any
	commonWhere := `tx.kind = 'flow' AND tx.deleted_at IS NULL AND tx.hidden_at IS NULL`
	quote := `CROSS JOIN (SELECT c.id, c.symbol FROM users u JOIN assets c ON c.id = u.primary_currency_asset_id WHERE u.id = ?) AS quote`
	balanceCond, balanceArgs := accountSetSQL("tx.user_id", "tx.account_id", book.Balances)
	branchFilters := func() (string, []any) {
		sql := " AND " + balanceCond
		a := append([]any{}, balanceArgs...)
		if len(f.AccountIDs) > 0 {
			in, inArgs := outflowIn("tx.account_id", f.AccountIDs)
			sql += " AND " + in
			a = append(a, inArgs...)
		}
		return sql, a
	}

	// 1. Loan payment ledger rows.
	{
		sql := `SELECT tx.id AS txn_id, tx.user_id, tx.account_id, tx.category_id, tx.transaction_date, tx.amount,
			tx.amount * ` + reportRateSQL + ` AS reported_amount, a.unsecured, TRUE AS is_loan,
			tx.loan_payment_part, tx.tags, ` + reportPayee("tx") + ` AS merchant,
			a.fixed_asset_account_id AS asset_account_id, FALSE AS is_split
		FROM transactions tx
		JOIN accounts a ON a.id = tx.account_id` + payeeNameJoin("tx") + chosenAssetJoin + " " + quote + `
		WHERE ` + commonWhere + ` AND tx.loan_payment_id IS NOT NULL
		  AND tx.transaction_date >= ? AND tx.transaction_date < ?`
		a := []any{book.CurrencyOf, from, to}
		extra, extraArgs := branchFilters()
		sql += extra
		a = append(a, extraArgs...)
		parts = append(parts, sql)
		args = append(args, a...)
	}

	if !f.LoansOnly {
		fixedCategory := `(c.slug = 'fixed-assets' OR p.slug = 'fixed-assets')`
		// 2. Lines of a consistent split, one row per split line.
		{
			sql := `SELECT tx.id AS txn_id, tx.user_id, tx.account_id, s.category_id, tx.transaction_date, s.amount,
				-(s.amount * ` + reportRateSQL + `) AS reported_amount, FALSE AS unsecured, FALSE AS is_loan,
				NULL::text AS loan_payment_part, tx.tags, ` + reportPayee("tx") + ` AS merchant,
				s.fixed_asset_account_id AS asset_account_id, TRUE AS is_split
			FROM transactions tx
			JOIN accounts a ON a.id = tx.account_id
			JOIN transaction_splits s ON s.transaction_id = tx.id
			JOIN categories c ON c.id = s.category_id
			LEFT JOIN categories p ON p.id = c.parent_id ` + payeeNameJoin("tx") + chosenAssetJoin + " " + quote + `
			WHERE ` + commonWhere + ` AND tx.loan_payment_id IS NULL
			  AND txn_splits_consistent(tx.id, tx.amount) AND ` + fixedCategory + `
			  AND tx.transaction_date >= ? AND tx.transaction_date < ?`
			a := []any{book.CurrencyOf, from, to}
			extra, extraArgs := branchFilters()
			sql += extra
			a = append(a, extraArgs...)
			parts = append(parts, sql)
			args = append(args, a...)
		}
		// 3. A parent row without consistent splits.
		{
			sql := `SELECT tx.id AS txn_id, tx.user_id, tx.account_id, tx.category_id, tx.transaction_date, tx.amount,
				-(tx.amount * ` + reportRateSQL + `) AS reported_amount, FALSE AS unsecured, FALSE AS is_loan,
				NULL::text AS loan_payment_part, tx.tags, ` + reportPayee("tx") + ` AS merchant,
				tx.fixed_asset_account_id AS asset_account_id, FALSE AS is_split
			FROM transactions tx
			JOIN accounts a ON a.id = tx.account_id
			JOIN categories c ON c.id = tx.category_id
			LEFT JOIN categories p ON p.id = c.parent_id ` + payeeNameJoin("tx") + chosenAssetJoin + " " + quote + `
			WHERE ` + commonWhere + ` AND tx.loan_payment_id IS NULL
			  AND (NOT EXISTS (SELECT 1 FROM transaction_splits s WHERE s.transaction_id = tx.id)
			       OR NOT txn_splits_consistent(tx.id, tx.amount))
			  AND ` + fixedCategory + `
			  AND tx.transaction_date >= ? AND tx.transaction_date < ?`
			a := []any{book.CurrencyOf, from, to}
			extra, extraArgs := branchFilters()
			sql += extra
			a = append(a, extraArgs...)
			parts = append(parts, sql)
			args = append(args, a...)
		}
	}
	return strings.Join(parts, " UNION ALL "), args
}

// outflowLines is the priced outflow rows of a book in [from, to), with the
// target asset resolved only when it is a live fixed asset the book lists.
func outflowLines(db *gorm.DB, book Book, from, to time.Time, f OutflowFilter) *gorm.DB {
	baseSQL, args := outflowBaseSQL(book, from, to, f)
	listedCond, listedArgs := accountSetSQL("fa.user_id", "fa.id", book.Listed)
	q := db.Table("(?) AS b", db.Raw(baseSQL, args...)).
		Joins("LEFT JOIN accounts fa ON fa.id = b.asset_account_id AND fa.deleted_at IS NULL AND fa.account_type = 'fixed_asset' AND "+listedCond, listedArgs...)
	if f.Unsecured != nil {
		q = q.Where("b.unsecured = ?", *f.Unsecured)
	}
	if f.AssetID != nil {
		q = q.Where("fa.id = ?", *f.AssetID)
	}
	if f.Other {
		q = q.Where("fa.id IS NULL")
	}
	return q
}

const outflowTotals = `COUNT(*) AS count, COALESCE(SUM(b.reported_amount), 0) AS amount,
	COALESCE(BOOL_AND(b.reported_amount IS NOT NULL OR b.amount = 0), TRUE) AS complete`

// OutflowTotal totals the outflows matching f in [from, to).
func (r *DashboardRepository) OutflowTotal(ctx context.Context, book Book, from, to time.Time, f OutflowFilter) (PrincipalPaid, error) {
	db := r.db.WithContext(ctx)
	var row struct {
		Count    int64
		Amount   decimal.Decimal
		Complete bool
	}
	if err := outflowLines(db, book, from, to, f).Select(outflowTotals).Scan(&row).Error; err != nil {
		return PrincipalPaid{}, err
	}
	return PrincipalPaid{Present: row.Count > 0, Amount: row.Amount, Complete: row.Complete}, nil
}

// OutflowDays gives outflows by day, kind, loan/direct and fixed asset share,
// so one query serves a range total, its trend and the flow chart's shares.
func (r *DashboardRepository) OutflowDays(ctx context.Context, book Book, from, to time.Time, f OutflowFilter) ([]PrincipalPaidDay, error) {
	db := r.db.WithContext(ctx)
	var days []PrincipalPaidDay
	err := outflowLines(db, book, from, to, f).
		Select(`b.transaction_date AS day, b.unsecured, b.is_loan AS loan, fa.id AS asset_id, COALESCE(fa.name, '') AS asset_name,
			COALESCE(SUM(b.reported_amount), 0) AS amount,
			COALESCE(BOOL_AND(b.reported_amount IS NOT NULL OR b.amount = 0), TRUE) AS complete`).
		Group("b.transaction_date, b.unsecured, b.is_loan, fa.id, fa.name").
		Order("b.transaction_date, b.unsecured, b.is_loan, fa.id NULLS LAST, fa.name").
		Scan(&days).Error
	return days, err
}

// OutflowTransactions returns one page of the loan ledger rows and direct
// fixed asset payments whose sum OutflowTotal totals, newest first, with the
// count and sum of every page of the same selection. Unpriced rows are left
// out so the amounts add up to the converted total.
func (r *DashboardRepository) OutflowTransactions(ctx context.Context, book Book, from, to time.Time, f OutflowFilter, limit, offset int) ([]ReportTxnRow, int64, decimal.Decimal, error) {
	db := r.db.WithContext(ctx)
	if err := storeNames(ctx, r.db, book.Listed); err != nil {
		return nil, 0, decimal.Zero, err
	}
	base := outflowLines(db, book, from, to, f).
		Joins("LEFT JOIN categories c ON c.id = b.category_id").
		Joins("LEFT JOIN accounts a ON a.id = b.account_id").
		Where("b.reported_amount IS NOT NULL OR b.amount = 0")
	var totals struct {
		Total  int64
		Amount decimal.Decimal
	}
	if err := base.Session(&gorm.Session{}).
		Select("COUNT(DISTINCT b.txn_id) AS total, COALESCE(SUM(b.reported_amount), 0) AS amount").
		Scan(&totals).Error; err != nil {
		return nil, 0, decimal.Zero, err
	}
	if totals.Total == 0 || int64(offset) >= totals.Total {
		return []ReportTxnRow{}, totals.Total, totals.Amount, nil
	}
	var rows []ReportTxnRow
	err := base.Session(&gorm.Session{}).
		Select(`b.txn_id AS transaction_id, b.transaction_date AS date, b.merchant, b.account_id,
			COALESCE(a.name, 'Unknown') AS account_name,
			SUM(b.reported_amount) AS amount,
			COALESCE(BOOL_AND(CASE WHEN b.is_loan
				THEN (b.amount > 0 AND b.category_id IS NOT NULL AND ` + notIncomeCategory("b.category_id") + ` AND ` + notUncountedCategory("b.category_id") + `)
				ELSE (b.amount > 0) END), TRUE) AS refund,
			COALESCE(MAX(COALESCE(b.loan_payment_part, '')), '') AS loan_part,
			COALESCE(BOOL_OR(b.is_split), FALSE) AS split,
			ARRAY_AGG(DISTINCT COALESCE(c.name, 'Uncategorized')) AS categories`).
		Group("b.txn_id, b.transaction_date, b.merchant, b.account_id, a.name").
		Order("b.transaction_date DESC, b.txn_id DESC").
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
