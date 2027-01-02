package repository

import (
	"context"
	"errors"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// TransactionRepository is the data-access contract for transactions.
// All read paths are scoped by user_id.
type TransactionRepository interface {
	Create(ctx context.Context, t *model.Transaction) error
	// GetByID does not find what is in a hidden account. GetWithHidden does,
	// for what changes the ledger.
	GetByID(ctx context.Context, userID, id int64) (*model.Transaction, error)
	GetWithHidden(ctx context.Context, userID, id int64) (*model.Transaction, error)
	// List, ListTags and SpendTotal leave out hidden accounts and cover the
	// user's personal book. The *Book variants run the same query over the
	// accounts a book may list.
	List(ctx context.Context, userID int64, f TransactionFilter) ([]model.Transaction, int64, error)
	ListBook(ctx context.Context, book Book, f TransactionFilter) ([]model.Transaction, int64, error)
	// ListTags returns the user's distinct tags on live rows with how many
	// rows carry each, alphabetical (case-insensitive) (#544).
	ListTags(ctx context.Context, userID int64, onlyCash ...bool) ([]TagCount, error)
	ListTagsBook(ctx context.Context, book Book, onlyCash ...bool) ([]TagCount, error)
	// SpendTotal converts the spending-lens allocations of List(f)'s rows with
	// the report's historical rates and currency (#571, #1187).
	SpendTotal(ctx context.Context, userID int64, f TransactionFilter) (SpendingTotal, error)
	SpendTotalBook(ctx context.Context, book Book, f TransactionFilter) (SpendingTotal, error)
	Update(ctx context.Context, t *model.Transaction) error
	SoftDelete(ctx context.Context, userID, id int64) error
	// CreateTradePair inserts two paired transaction rows in one DB
	// transaction, generating a shared transfer_pair_id pointing at both
	// rows' IDs. Used by manual trade entry and Plaid investment-
	// transactions ingestion (#238). Both legs must already carry the
	// same UserID; the repo does NOT enforce that the pair makes
	// accounting sense (signs/quantities/assets) — that's the service's
	// job. On success the supplied legs are populated with their assigned
	// IDs and the shared TransferPairID.
	//
	// Each leg's TransferPairID is the other leg's ID, so either side can
	// find its partner with one indexed lookup.
	//
	// Every trade goes through here, so this is also where legs without a
	// category are filed under Investment Buys or Investment Sells
	// (ADR 0047).
	CreateTradePair(ctx context.Context, security, cash *model.Transaction) error
	// ListByAccountAndAsset returns every non-deleted transaction for the
	// (account, asset) pair ordered by transaction_date ASC, id ASC. Used
	// by the cost-basis recompute, which walks the entire trade history
	// per (account, asset) and folds quantities + cash legs together.
	// Takes the position lock first (see lockPosition).
	ListByAccountAndAsset(ctx context.Context, userID, accountID, assetID int64) ([]model.Transaction, error)
	// ListByAccount returns every non-deleted transaction of one account,
	// ordered by transaction_date ASC, id ASC. Read-only callers that need
	// more than one asset use this instead of per-asset lookups (#1297).
	ListByAccount(ctx context.Context, userID, accountID int64) ([]model.Transaction, error)
	// ListForCostBasis returns the same rows as ListByAccountAndAsset with the
	// category slugs and the cash partner's fields joined in one query, so the
	// walk never asks per row (#1261).
	ListForCostBasis(ctx context.Context, userID, accountID, assetID int64) ([]CostEntry, error)
	// FoldQuantity returns Σ amount over non-deleted transactions for the
	// (account, asset) pair — the quantity the position should equal
	// (ADR-0017). Returns 0 when there are no rows. Takes the position lock
	// first (see lockPosition).
	FoldQuantity(ctx context.Context, userID, accountID, assetID int64) (decimal.Decimal, error)
	// HasBalanceHistory includes a first observation that needed no opening.
	HasBalanceHistory(ctx context.Context, userID, accountID, assetID int64) (bool, error)
	// FoldQuantityThrough is FoldQuantity restricted to rows dated on or
	// before through's calendar day (UTC) — the ledger as it stood at the end
	// of that day. A backdated balance is compared with this, not with the
	// current fold, so later activity is not absorbed into it (#669).
	//
	// An opening_balance row always counts, whatever its date: it is the
	// balance before the first known row, the policy HoldingsAt uses
	// (#528). The two agree on every day from the pair's first row on; before
	// it, history shows no data (#680).
	// Takes the position lock first (see lockPosition).
	FoldQuantityThrough(ctx context.Context, userID, accountID, assetID int64, through time.Time) (decimal.Decimal, error)
	// EarliestReconcilingAfter returns the date of the earliest ledger
	// checkpoint after the given UTC date. The caller checks observations
	// separately, so a linked opening's ledger date is ignored here.
	EarliestReconcilingAfter(ctx context.Context, userID, accountID, assetID int64, after time.Time) (*time.Time, error)
	// ListReconciling returns every opening_balance/adjustment row for the
	// account (across all assets it holds), oldest first — the per-account
	// reconciliation view's (#370) ledger-side half.
	ListReconciling(ctx context.Context, userID, accountID int64) ([]model.Transaction, error)
	// FoldBeforeReconciliation calculates the ledger balance before applying
	// an opening or adjustment. Openings and Plaid rows with a linked observation
	// use its report date and time. Other rows retain (transaction_date, id) ordering.
	FoldBeforeReconciliation(ctx context.Context, anchor *model.Transaction) (decimal.Decimal, error)
	// ReplaceSplits atomically replaces the category splits of one owned
	// transaction (#438). An empty slice clears them. Returns ErrNotFound when
	// the transaction is not the user's / is deleted.
	ReplaceSplits(ctx context.Context, userID, txnID int64, splits []model.TransactionSplit) error
	// BulkEdit applies one edit to the user's live flow rows among ids and
	// records it as one receipt (#567). Ids of other users, deleted or non-flow
	// rows are not matched. A category edit skips split entries and counts them.
	BulkEdit(ctx context.Context, userID int64, ids []int64, edit BulkEdit) (BulkEdited, error)
	// AcknowledgeAdjustment marks an adjustment transaction reviewed (#370)
	// without altering ledger fields (amount/kind/quantity facts are
	// untouched — same category as the existing Notes field). Only rows with
	// kind=adjustment are acknowledgeable: opening_balance is the expected
	// day-0 anchor, never "unexplained". Returns ErrNotFound if no such row
	// exists for the user.
	AcknowledgeAdjustment(ctx context.Context, userID, transactionID int64, note *string) (*model.Transaction, error)
	// ListUnacknowledgedAdjustments returns every live kind=adjustment row
	// for the user with acknowledged_at IS NULL — the input to the
	// per-account "needs attention" flag (#370), computed once per request
	// across every account rather than per-account.
	ListUnacknowledgedAdjustments(ctx context.Context, userID int64) ([]model.Transaction, error)
	// DistinctAccountAssetPairs returns every (account_id, asset_id) pair that
	// has at least one non-deleted transaction for the user. Used by the
	// positions rebuild to materialize positions.quantity = Σ amount per pair
	// (ADR-0017) — proving positions is a pure fold of the ledger.
	DistinctAccountAssetPairs(ctx context.Context, userID int64) ([]AccountAssetPair, error)
	// ListForCategorizationScope returns the live transactions of accounts.
	//
	// scope filters the underlying query:
	//   - "all"           — every non-deleted transaction
	//   - "uncategorized" — category_id IS NULL
	//   - "plaid_default" — categorization_method = 'plaid_default'
	//
	// Manual rows (categorization_method = 'manual') are NOT filtered out
	// here — the bulk-apply service inspects each row so it can include them
	// or count "skipped_manual" for the ones a rule matches. For
	// scope='plaid_default' the method filter inherently excludes manual rows.
	ListForCategorizationScope(ctx context.Context, accounts AccountSet, scope string) ([]model.Transaction, error)
	// ImportJobAssetIDs locks reported positions for undo and returns the
	// assets of the import's live rows, including confirmed adjustments.
	ImportJobAssetIDs(ctx context.Context, userID, jobID int64) ([]int64, error)
	// CountLiveByImportJobs counts live rows with no other active support.
	CountLiveByImportJobs(ctx context.Context, userID int64, jobIDs []int64) (map[int64]int64, error)
	// ListUnmatchedTransfers returns the account's live, non-hidden,
	// unpaired rows of an asset in the Transfer category or its subcategories, dated
	// after after's calendar day when after is non-nil and through through's
	// calendar day, with no live unpaired row in another of the user's
	// accounts carrying the same asset, the exact opposite amount, and a
	// date within five days. Read-only; nothing is persisted.
	ListUnmatchedTransfers(ctx context.Context, userID, accountID, assetID int64, after *time.Time, through time.Time) ([]model.Transaction, error)
}

// CategorizationScopes enumerates the valid `scope` values for
// ListForCategorizationScope and the bulk re-categorize endpoint.
const (
	CategorizationScopeAll           = "all"
	CategorizationScopeUncategorized = "uncategorized"
	CategorizationScopePlaidDefault  = "plaid_default"
)

type transactionRepo struct {
	db *gorm.DB
}

func NewTransactionRepository(db *gorm.DB) TransactionRepository {
	return &transactionRepo{db: db}
}

func (r *transactionRepo) Create(ctx context.Context, t *model.Transaction) error {
	if t.NeedsReconciliationCategory() {
		id, err := NewCategoryRepository(r.db).ReconciliationID(ctx)
		if err != nil {
			return err
		}
		t.CategoryID = &id
	}
	return r.db.WithContext(ctx).Create(t).Error
}

func (r *transactionRepo) GetByID(ctx context.Context, userID, id int64) (*model.Transaction, error) {
	return r.get(ctx, ShownAccounts(userID), id)
}

func (r *transactionRepo) GetWithHidden(ctx context.Context, userID, id int64) (*model.Transaction, error) {
	return r.get(ctx, AccountsWithHidden(userID), id)
}

func (r *transactionRepo) get(ctx context.Context, accounts AccountSet, id int64) (*model.Transaction, error) {
	var t model.Transaction
	if err := r.db.WithContext(ctx).
		Where(accounts.where("user_id", "account_id")).
		First(&t, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	rows := []model.Transaction{t}
	if err := r.attachSplits(ctx, rows); err != nil {
		return nil, err
	}
	if err := AttachCSVDisplayNames(ctx, r.db, rows); err != nil {
		return nil, err
	}
	return &rows[0], nil
}

// attachSplits fills Splits on each row with one query (#438).
func (r *transactionRepo) attachSplits(ctx context.Context, rows []model.Transaction) error {
	if len(rows) == 0 {
		return nil
	}
	ids := make([]int64, len(rows))
	idx := make(map[int64]int, len(rows))
	for i := range rows {
		ids[i] = rows[i].ID
		idx[rows[i].ID] = i
	}
	var splits []model.TransactionSplit
	if err := r.db.WithContext(ctx).Where("transaction_id IN ?", ids).Order("id ASC").Find(&splits).Error; err != nil {
		return err
	}
	for _, sp := range splits {
		i := idx[sp.TransactionID]
		rows[i].Splits = append(rows[i].Splits, sp)
	}
	for i := range rows {
		if len(rows[i].Splits) == 0 {
			continue
		}
		sum := decimal.Zero
		for _, sp := range rows[i].Splits {
			sum = sum.Add(sp.Amount)
		}
		rows[i].SplitsNeedAttention = !sum.Equal(rows[i].Amount)
	}
	return nil
}

func (r *transactionRepo) ReplaceSplits(ctx context.Context, userID, txnID int64, splits []model.TransactionSplit) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Undoing an import compares the parent timestamp, even when only split lines changed.
		parent := tx.Model(&model.Transaction{}).Where("user_id = ? AND id = ?", userID, txnID).
			UpdateColumn("updated_at", gorm.Expr("clock_timestamp()"))
		if parent.Error != nil {
			return parent.Error
		}
		if parent.RowsAffected == 0 {
			return ErrNotFound
		}
		if err := tx.Where("transaction_id = ? AND user_id = ?", txnID, userID).Delete(&model.TransactionSplit{}).Error; err != nil {
			return err
		}
		if len(splits) == 0 {
			return nil
		}
		for i := range splits {
			splits[i].ID = 0
			splits[i].TransactionID = txnID
			splits[i].UserID = userID
		}
		return tx.Create(&splits).Error
	})
}

func (r *transactionRepo) Update(ctx context.Context, t *model.Transaction) error {
	res := r.db.WithContext(ctx).
		Where("user_id = ?", t.UserID).
		Save(t)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

// softDeleteWhere soft-deletes the live rows matching cond in one UPDATE,
// recording who deleted them (#696) alongside deleted_at. updated_at is left
// alone, matching GORM's own soft delete.
func softDeleteWhere(tx *gorm.DB, by string, cond string, args ...any) *gorm.DB {
	return tx.Model(&model.Transaction{}).Where(cond, args...).
		UpdateColumns(map[string]any{"deleted_at": time.Now().UTC(), "deleted_by": by})
}

func (r *transactionRepo) ListForCategorizationScope(ctx context.Context, accounts AccountSet, scope string) ([]model.Transaction, error) {
	q := r.db.WithContext(ctx).
		Model(&model.Transaction{}).
		Where(accounts.where("user_id", "account_id"))
	switch scope {
	case CategorizationScopeUncategorized:
		q = q.Where("category_id IS NULL")
	case CategorizationScopePlaidDefault:
		q = q.Where("categorization_method IN ?", []string{"plaid_default", model.CategorizationGuess})
	case CategorizationScopeAll, "":
		// no extra predicate
	default:
		return nil, errors.New("unknown categorization scope: " + scope)
	}
	var out []model.Transaction
	if err := q.Order("id ASC").Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *transactionRepo) CreateTradePair(ctx context.Context, security, cash *model.Transaction) error {
	if security == nil || cash == nil {
		return errors.New("trade pair requires two legs")
	}
	if security.UserID == 0 || security.UserID != cash.UserID {
		return errors.New("trade pair legs must share a user_id")
	}
	// Wrap both inserts in one DB transaction so a mid-flight failure
	// rolls back the partner row. Use a tx-bound repo for both writes.
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := fileTrade(tx, security, cash); err != nil {
			return err
		}
		if err := tx.Create(security).Error; err != nil {
			return err
		}
		if err := tx.Create(cash).Error; err != nil {
			return err
		}
		security.TransferPairID = &cash.ID
		cash.TransferPairID = &security.ID
		if err := tx.Model(security).Where("id = ?", security.ID).
			Update("transfer_pair_id", cash.ID).Error; err != nil {
			return err
		}
		if err := tx.Model(cash).Where("id = ?", cash.ID).
			Update("transfer_pair_id", security.ID).Error; err != nil {
			return err
		}
		return nil
	})
}

// fileTrade puts a trade without a category under Investment Buys or
// Investment Sells. A category that a rule gave one side is for both.
func fileTrade(tx *gorm.DB, security, cash *model.Transaction) error {
	for _, legs := range [][2]*model.Transaction{{security, cash}, {cash, security}} {
		if from, to := legs[0], legs[1]; from.CategoryID != nil {
			if to.CategoryID == nil {
				to.CategoryID, to.CategorizationMethod, to.CategorizationRuleID = from.CategoryID, from.CategorizationMethod, from.CategorizationRuleID
			}
			return nil
		}
	}
	slug := model.InvestmentSellsCategorySlug
	if security.Amount.IsPositive() {
		slug = model.InvestmentBuysCategorySlug
	}
	var c model.Category
	if err := tx.Where("slug = ?", slug).First(&c).Error; err != nil {
		return err
	}
	for _, leg := range []*model.Transaction{security, cash} {
		leg.CategoryID = &c.ID
		if leg.CategorizationMethod == nil {
			leg.CategorizationMethod = new("plaid_default")
		}
	}
	return nil
}

func (r *transactionRepo) SoftDelete(ctx context.Context, userID, id int64) error {
	res := softDeleteWhere(r.db.WithContext(ctx), model.DeletedByUser, "user_id = ? AND id = ?", userID, id)
	if res.Error == nil && res.RowsAffected == 0 {
		return ErrNotFound
	}
	return res.Error
}
