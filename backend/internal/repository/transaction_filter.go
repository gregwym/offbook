package repository

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// TransactionFilter narrows the set of transactions returned by List.
// Zero values mean "no filter on that dimension"; nil pointers mean the same.
// UncategorizedOnly takes precedence over CategoryID — set at most one.
type TransactionFilter struct {
	AccountID *int64
	AssetID   *int64
	// TransactionID restricts the list to one exact owned transaction.
	TransactionID     *int64
	CategoryID        *int64
	UncategorizedOnly bool // matches rows with no assigned or default category
	// CategorizationMethod, when non-empty, restricts to rows where
	// categorization_method matches exactly. Inbox state is separate.
	CategorizationMethod string
	// Reviewed, when non-nil, restricts to reviewed (true) or unreviewed
	// (false) rows (#424). Unreviewed is restricted to kind=flow: reconciling
	// rows and trade legs are system-written and never enter the inbox.
	Reviewed *bool
	From     *time.Time // inclusive lower bound on transaction_date
	To       *time.Time // inclusive upper bound on transaction_date
	Search   string     // ILIKE %term% across description + merchant_name
	// Tag, when non-empty, restricts to rows carrying this exact tag (#544).
	Tag string
	// Spending switches to the spending lens (#571): only rows with a
	// spend_lines allocation that the spending figures count (flow, not a
	// transfer or hidden, outflow or refund). CategoryID/UncategorizedOnly
	// then match the allocation's category, so a split row appears under
	// each category it is split into.
	Spending bool
	// SubcategoryIDs, with Spending and CategoryID, widens the category
	// match to these categories too — a group budget's covered set (#596).
	SubcategoryIDs []int64
	// Merchant, with Spending, restricts to rows whose merchant label
	// (merchantLabelSQL) equals it exactly — the Top merchants grouping.
	Merchant    string
	GroupTrades bool
	Limit       int
	Offset      int
}

// merchantLabelSQL is the merchant label Top merchants groups by, over
// transactions aliased m.
const merchantLabelSQL = `COALESCE(NULLIF(m.merchant_name, ''), NULLIF(m.description_clean, ''), m.description, 'Unknown')`

// spendLineCond is the spending-lens predicate over spend_lines aliased s
// (joined to its transaction as m) — the same rows SpendByCategory,
// TopMerchants and budget spend sum (#571). It repeats the account and date
// bounds that filtered() applies to the outer rows: spend_lines works out
// is_transfer for every line it reads, so leaving the bounds outside made a
// one-month drill-down pay for the whole history (#795).
func spendLineCond(userID int64, f TransactionFilter) (string, []any) {
	cond := `s.user_id = ? AND s.deleted_at IS NULL AND s.is_transfer = FALSE
		AND s.kind = 'flow' AND (s.amount < 0 OR s.is_refund)`
	args := []any{userID}
	if f.AccountID != nil {
		cond += " AND s.account_id = ?"
		args = append(args, *f.AccountID)
	}
	if f.From != nil {
		cond += " AND s.transaction_date >= ?"
		args = append(args, *f.From)
	}
	if f.To != nil {
		cond += " AND s.transaction_date <= ?"
		args = append(args, *f.To)
	}
	switch {
	case f.UncategorizedOnly:
		cond += " AND s.category_id IS NULL"
	case f.CategoryID != nil && len(f.SubcategoryIDs) > 0:
		cond += " AND s.category_id IN ?"
		args = append(args, append([]int64{*f.CategoryID}, f.SubcategoryIDs...))
	case f.CategoryID != nil:
		cond += " AND s.category_id = ?"
		args = append(args, *f.CategoryID)
	}
	if f.Merchant != "" {
		cond += " AND " + merchantLabelSQL + " = ?"
		args = append(args, f.Merchant)
	}
	return cond, args
}

// filtered builds the List query's WHERE over transactions.
func (r *transactionRepo) filtered(ctx context.Context, userID int64, f TransactionFilter) *gorm.DB {
	q := r.db.WithContext(ctx).Model(&model.Transaction{}).Where("user_id = ?", userID)

	if f.AccountID != nil {
		q = q.Where("account_id = ?", *f.AccountID)
	}
	if f.AssetID != nil {
		q = q.Where("asset_id = ?", *f.AssetID)
	}
	if f.TransactionID != nil {
		q = q.Where("id = ?", *f.TransactionID)
	}
	const reconciliationRow = "source = 'system' AND kind IN ?"
	reconciliationKinds := []string{model.KindOpeningBalance, model.KindAdjustment}
	switch {
	case f.Spending:
		cond, args := spendLineCond(userID, f)
		q = q.Where("id IN (SELECT s.id FROM spend_lines s JOIN transactions m ON m.id = s.id WHERE "+cond+")", args...)
	case f.UncategorizedOnly:
		q = q.Where("category_id IS NULL AND (NOT ("+reconciliationRow+") OR NOT EXISTS (?))",
			reconciliationKinds, reconciliationCategory(r.db))
	case f.CategoryID != nil:
		q = q.Where("category_id = ? OR (category_id IS NULL AND ("+reconciliationRow+") AND ? = (?))",
			*f.CategoryID, reconciliationKinds, *f.CategoryID, reconciliationCategory(r.db))
	}
	if m := f.CategorizationMethod; m != "" {
		q = q.Where("categorization_method = ?", m)
	}
	if f.Reviewed != nil {
		if *f.Reviewed {
			q = q.Where("reviewed_at IS NOT NULL")
		} else {
			q = q.Where("reviewed_at IS NULL AND kind = ?", model.KindFlow)
		}
	}
	if f.From != nil {
		q = q.Where("transaction_date >= ?", *f.From)
	}
	if f.To != nil {
		q = q.Where("transaction_date <= ?", *f.To)
	}
	if s := f.Search; s != "" {
		pattern := "%" + s + "%"
		q = q.Where("description ILIKE ? OR merchant_name ILIKE ?", pattern, pattern)
	}
	if f.Tag != "" {
		q = q.Where("tags @> ARRAY[?]::text[]", f.Tag)
	}
	return q
}

func (r *transactionRepo) List(ctx context.Context, userID int64, f TransactionFilter) ([]model.Transaction, int64, error) {
	q := r.filtered(ctx, userID, f)

	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	var total int64
	// The inbox contains flows only. Keep a merchant's ambiguous payments
	// together before pagination so repeats can be handled as a group.
	inbox := f.Reviewed != nil && !*f.Reviewed
	if !inbox && f.GroupTrades && f.AssetID == nil && !f.Spending {
		var err error
		q, total, err = r.tradeActivityPage(ctx, q, limit, f.Offset)
		if err != nil {
			return nil, 0, err
		}
	} else {
		if err := q.Count(&total).Error; err != nil {
			return nil, 0, err
		}
		if inbox {
			q = q.Order("UPPER(COALESCE(NULLIF(BTRIM(merchant_name), ''), BTRIM(description_clean))), account_id, asset_id, (amount < 0)")
		}
		q = q.Order("transaction_date DESC, id DESC").Limit(limit).Offset(f.Offset)
	}

	var out []model.Transaction
	if f.AssetID != nil && f.AccountID != nil {
		q = q.Preload("TransferPair", "user_id = ? AND account_id = ? AND kind = ?", userID, *f.AccountID, model.KindTradeLeg)
	}
	if err := q.Find(&out).Error; err != nil {
		return nil, 0, err
	}
	for i := range out {
		row := &out[i]
		if partner := row.TransferPair; partner != nil &&
			(row.Kind != model.KindTradeLeg || partner.TransferPairID == nil || *partner.TransferPairID != row.ID) {
			row.TransferPair = nil
		}
	}
	if err := r.attachSplits(ctx, out); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// Keep reciprocal trade legs on one page and leave individual ledger rows
// intact for filters and edits. A filter may still select only one side.
func (r *transactionRepo) tradeActivityPage(ctx context.Context, matches *gorm.DB, limit, offset int) (*gorm.DB, int64, error) {
	db := r.db.WithContext(ctx)
	activities := db.Table("(?) AS matches", matches.Select("id, user_id, account_id, asset_id, kind, transfer_pair_id, transaction_date")).
		Joins(`LEFT JOIN transactions partner ON matches.kind = ? AND partner.id = matches.transfer_pair_id
			AND partner.transfer_pair_id = matches.id AND partner.kind = ? AND partner.deleted_at IS NULL
			AND partner.user_id = matches.user_id AND partner.account_id = matches.account_id
			AND partner.asset_id <> matches.asset_id AND partner.transaction_date = matches.transaction_date`, model.KindTradeLeg, model.KindTradeLeg).
		Select("matches.id, matches.transaction_date, GREATEST(matches.id, COALESCE(partner.id, matches.id)) AS activity_id")
	grouped := db.Table("(?) AS activities", activities)
	var total int64
	if err := grouped.Distinct("activity_id").Count(&total).Error; err != nil {
		return nil, 0, err
	}
	page := db.Table("(?) AS activities", activities).Select("activity_id").Group("activity_id").
		Order("MAX(transaction_date) DESC, activity_id DESC").Limit(limit).Offset(offset)
	return db.Model(&model.Transaction{}).
		Joins("JOIN (?) AS activity ON activity.id = transactions.id", activities).
		Where("activity.activity_id IN (?)", page).
		Order("activity.transaction_date DESC, activity.activity_id DESC, transactions.id DESC"), total, nil
}

// SpendTotal sums the spending-lens allocations (positive = spent, refunds
// net against it) of the rows List(f) returns, so a drill-down's total
// equals the Insights / budget figure it came from (#571). Only meaningful
// with f.Spending.
func (r *transactionRepo) SpendTotal(ctx context.Context, userID int64, f TransactionFilter) (decimal.Decimal, error) {
	cond, args := spendLineCond(userID, f)
	ids := r.filtered(ctx, userID, f).Select("id")
	var s string
	err := r.db.WithContext(ctx).Raw(
		"SELECT COALESCE(SUM(-s.amount), 0)::text FROM spend_lines s JOIN transactions m ON m.id = s.id WHERE "+cond+" AND s.id IN (?)",
		append(args, ids)...,
	).Scan(&s).Error
	if err != nil {
		return decimal.Zero, err
	}
	return decimal.NewFromString(s)
}

// TagCount is one of a user's tags and how many live rows carry it (#544).
type TagCount struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

func (r *transactionRepo) ListTags(ctx context.Context, userID int64) ([]TagCount, error) {
	out := []TagCount{}
	err := r.db.WithContext(ctx).Raw(`
		SELECT tag AS name, COUNT(*) AS count
		FROM transactions t, unnest(t.tags) AS tag
		WHERE t.user_id = ? AND t.deleted_at IS NULL
		GROUP BY tag
		ORDER BY lower(tag), tag`, userID).Scan(&out).Error
	return out, err
}
