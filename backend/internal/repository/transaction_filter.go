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
	// categorization_method matches exactly.
	CategorizationMethod string
	// Unsettled restricts to the rows Organize asks the owner about.
	Unsettled bool
	From      *time.Time // inclusive lower bound on transaction_date
	To        *time.Time // inclusive upper bound on transaction_date
	Search    string     // ILIKE %term% across description, merchant_name and the shown name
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
	// (reportPayee) equals it exactly — the Top merchants grouping.
	Merchant string
	// Currency, with Spending, is the fiat symbol SpendTotal converts into
	// (such as a budget's USD fallback). Empty or unknown uses the book currency.
	Currency    string
	GroupTrades bool
	// OnlyCash leaves out investment accounts and non-cash assets. A limited
	// key without Investments reads only cash accounts and fiat transactions.
	OnlyCash bool
	Limit    int
	Offset   int
}

// spendLineCond is the spending-lens predicate over spend_lines aliased s
// (joined to its transaction as m) — the same rows SpendByCategory,
// TopMerchants and budget spend sum (#571). It repeats the account and date
// bounds that filtered() applies to the outer rows: spend_lines works out
// is_transfer for every line it reads, so leaving the bounds outside made a
// one-month drill-down pay for the whole history (#795).
func spendLineCond(accounts AccountSet, f TransactionFilter) (string, []any) {
	return spendLineFilter("s", reportPayee("m"), accounts, f)
}

// spendLineFilter is spendLineCond over one spend_lines alias and its
// transaction's merchant label expression. SpendTotal applies it to priced
// lines so each matched split line is converted on its own.
func spendLineFilter(line, merchant string, accounts AccountSet, f TransactionFilter) (string, []any) {
	own, value := accounts.where(line+".user_id", line+".account_id")
	cond := own + ` AND ` + line + `.deleted_at IS NULL AND ` + line + `.is_transfer = FALSE
		AND ` + line + `.kind = 'flow' AND ` + spendingLine(line)
	args := []any{value}
	if f.AccountID != nil {
		cond += " AND " + line + ".account_id = ?"
		args = append(args, *f.AccountID)
	}
	if f.From != nil {
		cond += " AND " + line + ".transaction_date >= ?"
		args = append(args, *f.From)
	}
	if f.To != nil {
		cond += " AND " + line + ".transaction_date <= ?"
		args = append(args, *f.To)
	}
	switch {
	case f.UncategorizedOnly:
		cond += " AND " + line + ".category_id IS NULL"
	case f.CategoryID != nil && len(f.SubcategoryIDs) > 0:
		cond += " AND " + line + ".category_id IN ?"
		args = append(args, append([]int64{*f.CategoryID}, f.SubcategoryIDs...))
	case f.CategoryID != nil:
		cond += " AND " + line + ".category_id = ?"
		args = append(args, *f.CategoryID)
	}
	if f.Merchant != "" {
		cond += " AND " + merchant + " = ?"
		args = append(args, f.Merchant)
	}
	return cond, args
}

// filtered builds the List query's WHERE over transactions. Search and the
// merchant filter first store the names that are still missing, so a visible
// name (model answer or local fallback) is always found through the same
// display_name column the list reads.
func (r *transactionRepo) filtered(ctx context.Context, book Book, f TransactionFilter) (*gorm.DB, error) {
	accounts := book.Listed
	if f.Search != "" || f.Merchant != "" {
		if err := storeNames(ctx, r.db, accounts); err != nil {
			return nil, err
		}
	}
	q := r.db.WithContext(ctx).Model(&model.Transaction{}).Where(accounts.where("user_id", "account_id"))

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
		cond, args := spendLineCond(accounts, f)
		q = q.Where("id IN (SELECT s.id FROM spend_lines s JOIN transactions m ON m.id = s.id"+payeeNameJoin("m")+"WHERE "+cond+")", args...)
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
	if f.Unsettled {
		q = unsettled(q)
	}
	if f.From != nil {
		q = q.Where("transaction_date >= ?", *f.From)
	}
	if f.To != nil {
		q = q.Where("transaction_date <= ?", *f.To)
	}
	if s := f.Search; s != "" {
		pattern := "%" + s + "%"
		q = q.Where(`description ILIKE ? OR merchant_name ILIKE ? OR EXISTS (
			SELECT 1 FROM csv_display_names d
			WHERE d.user_id = transactions.user_id AND d.transaction_id = transactions.id AND d.display_name ILIKE ?)`,
			pattern, pattern, pattern)
	}
	if f.Tag != "" {
		q = q.Where("tags @> ARRAY[?]::text[]", f.Tag)
	}
	if f.OnlyCash {
		cash, value := accounts.where("a.user_id", "a.id")
		q = q.Where("account_id IN (SELECT a.id FROM accounts a WHERE "+cash+" AND a.account_type NOT IN ('investment', 'crypto', 'fixed_asset'))", value)
		q = q.Where("asset_id IN (SELECT id FROM assets WHERE kind = 'fiat')")
	}
	return q, nil
}

func (r *transactionRepo) List(ctx context.Context, userID int64, f TransactionFilter) ([]model.Transaction, int64, error) {
	return r.ListBook(ctx, PersonalBook(userID), f)
}

// ListBook lists the transactions of the accounts this book may show. The
// account boundary is part of the SQL, so counts, pages and names never see
// another account.
func (r *transactionRepo) ListBook(ctx context.Context, book Book, f TransactionFilter) ([]model.Transaction, int64, error) {
	q, err := r.filtered(ctx, book, f)
	if err != nil {
		return nil, 0, err
	}

	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	var total int64
	if f.GroupTrades && f.AssetID == nil && !f.Spending {
		q, total, err = r.tradeActivityPage(ctx, q, limit, f.Offset)
		if err != nil {
			return nil, 0, err
		}
	} else {
		if err := q.Count(&total).Error; err != nil {
			return nil, 0, err
		}
		q = q.Order("transaction_date DESC, id DESC").Limit(limit).Offset(f.Offset)
	}

	var out []model.Transaction
	if f.AssetID != nil && f.AccountID != nil {
		q = q.Preload("TransferPair", "account_id = ? AND kind = ?", *f.AccountID, model.KindTradeLeg)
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
	if err := AttachCSVDisplayNames(ctx, r.db, out); err != nil {
		return nil, 0, err
	}
	if err := AttachPaymentPlatforms(ctx, r.db, out); err != nil {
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

// SpendingTotal is the converted spending figure of all rows List(f) returns.
// Amount is in Currency (positive = spent, refunds net against it), and
// Complete is false when a matched line had no historical rate on its day and
// was left out of Amount.
type SpendingTotal struct {
	Amount   decimal.Decimal
	Currency string
	Complete bool
}

// SpendTotal converts each spending-lens allocation (positive = spent,
// refunds net against it) of the rows List(f) returns with the same historical
// rates, asset mapping and report currency as Insights / Reports / budgets
// (#571, #1187). A stock spend counts its shares times the rate on its day,
// not its share quantity as dollars. Only meaningful with f.Spending.
func (r *transactionRepo) SpendTotal(ctx context.Context, userID int64, f TransactionFilter) (SpendingTotal, error) {
	return r.SpendTotalBook(ctx, PersonalBook(userID), f)
}

func (r *transactionRepo) SpendTotalBook(ctx context.Context, book Book, f TransactionFilter) (SpendingTotal, error) {
	db := r.db.WithContext(ctx)
	var quote struct {
		ID     int64
		Symbol string
	}
	if f.Currency != "" {
		if err := db.Table("assets").Select("id, symbol").
			Where("kind = 'fiat' AND UPPER(symbol) = UPPER(?)", f.Currency).Limit(1).Scan(&quote).Error; err != nil {
			return SpendingTotal{}, err
		}
	}
	if quote.ID == 0 {
		if err := reportCurrency(db, book).Scan(&quote).Error; err != nil {
			return SpendingTotal{}, err
		}
		if quote.ID == 0 {
			return SpendingTotal{}, ErrNotFound
		}
	}
	q, err := r.filtered(ctx, book, f)
	if err != nil {
		return SpendingTotal{}, err
	}
	ids := q.Select("id")
	cond, args := spendLineFilter("t", "t.merchant", book.Listed, f)
	lines := pricedSpendLines(db, db.Raw("SELECT ?::bigint AS id", quote.ID))
	var row struct {
		Amount   string
		Complete bool
	}
	err = db.Table("(?) AS t", lines).
		Where(cond, args...).
		Where("t.id IN (?)", ids).
		Select(`COALESCE(SUM(-t.reported_amount), 0)::text AS amount,
			COALESCE(BOOL_AND(t.reported_amount IS NOT NULL OR t.amount = 0), TRUE) AS complete`).
		Scan(&row).Error
	if err != nil {
		return SpendingTotal{}, err
	}
	amount, err := decimal.NewFromString(row.Amount)
	if err != nil {
		return SpendingTotal{}, err
	}
	return SpendingTotal{Amount: amount, Currency: quote.Symbol, Complete: row.Complete}, nil
}

// TagCount is one of a user's tags and how many live rows carry it (#544).
type TagCount struct {
	Name  string `json:"name"`
	Count int64  `json:"count"`
}

func (r *transactionRepo) ListTags(ctx context.Context, userID int64, onlyCash ...bool) ([]TagCount, error) {
	return r.ListTagsBook(ctx, PersonalBook(userID), onlyCash...)
}

func (r *transactionRepo) ListTagsBook(ctx context.Context, book Book, onlyCash ...bool) ([]TagCount, error) {
	out := []TagCount{}
	own, value := book.Listed.where("t.user_id", "t.account_id")
	args := []any{value}
	cash := ""
	if len(onlyCash) > 0 && onlyCash[0] {
		cond, cashValue := book.Listed.where("a.user_id", "a.id")
		cash = ` AND t.account_id IN (SELECT a.id FROM accounts a WHERE ` + cond + ` AND a.account_type NOT IN ('investment', 'crypto', 'fixed_asset'))
			AND t.asset_id IN (SELECT id FROM assets WHERE kind = 'fiat')`
		args = append(args, cashValue)
	}
	err := r.db.WithContext(ctx).Raw(`
		SELECT tag AS name, COUNT(*) AS count
		FROM transactions t, unnest(t.tags) AS tag
		WHERE `+own+` AND t.deleted_at IS NULL`+cash+`
		GROUP BY tag
		ORDER BY lower(tag), tag`, args...).Scan(&out).Error
	return out, err
}
