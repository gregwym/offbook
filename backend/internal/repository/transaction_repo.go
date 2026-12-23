package repository

import (
	"context"
	"errors"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// TransactionRepository is the data-access contract for transactions.
// All read paths are scoped by user_id.
type TransactionRepository interface {
	Create(ctx context.Context, t *model.Transaction) error
	GetByID(ctx context.Context, userID, id int64) (*model.Transaction, error)
	List(ctx context.Context, userID int64, f TransactionFilter) ([]model.Transaction, int64, error)
	// ListTags returns the user's distinct tags on live rows with how many
	// rows carry each, alphabetical (case-insensitive) (#544).
	ListTags(ctx context.Context, userID int64) ([]TagCount, error)
	// SpendTotal sums the spending-lens allocations of List(f)'s rows (#571).
	SpendTotal(ctx context.Context, userID int64, f TransactionFilter) (decimal.Decimal, error)
	Update(ctx context.Context, t *model.Transaction) error
	SoftDelete(ctx context.Context, userID, id int64) error
	// CreateBatch inserts many transactions in one round-trip, doing
	// nothing on conflict with the (plaid_transaction_id) unique index.
	// Returns the number of rows actually inserted — caller compares that
	// to len(txns) to derive "skipped as duplicate" if needed.
	CreateBatch(ctx context.Context, txns []model.Transaction) (int64, error)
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
	// an opening or adjustment. Plaid rows with a linked observation use its
	// report date and time. Other rows retain (transaction_date, id) ordering.
	FoldBeforeReconciliation(ctx context.Context, anchor *model.Transaction) (decimal.Decimal, error)
	// ReplaceSplits atomically replaces the category splits of one owned
	// transaction (#438). An empty slice clears them. Returns ErrNotFound when
	// the transaction is not the user's / is deleted.
	ReplaceSplits(ctx context.Context, userID, txnID int64, splits []model.TransactionSplit) error
	// SetReviewed sets (reviewedAt non-nil) or clears (nil) reviewed_at on the
	// given rows, scoped to the user, and returns the number of rows changed.
	// Ids belonging to other users / deleted rows are silently not matched.
	SetReviewed(ctx context.Context, userID int64, ids []int64, reviewedAt *time.Time) (int64, error)
	// BulkEdit applies one edit to the user's live flow rows among ids in a
	// single DB transaction (#567) and returns the prior state of every row it
	// actually changed, so the edit can be undone. Ids of other users, deleted
	// or non-flow rows are not matched. A category edit skips split parents
	// (their category lives on the lines) and reports how many it skipped.
	BulkEdit(ctx context.Context, userID int64, ids []int64, edit BulkEdit) ([]BulkEditPrior, int, error)
	// BulkRestore writes each prior state back in one DB transaction (#567),
	// skipping rows modified since the edit (updated_at no longer equals
	// prior.UpdatedAt) and deleted rows. A rule id the user doesn't own is
	// dropped. Returns the rows restored.
	BulkRestore(ctx context.Context, userID int64, prior []BulkEditPrior) (int, error)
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
	// ListForCategorizationScope returns a chunk of non-deleted transactions
	// for the user, ordered by id ASC for cursor-style pagination. Callers
	// drive a loop by passing the last returned row's id as afterID on the
	// next call. The empty slice signals end-of-scan.
	//
	// scope filters the underlying query:
	//   - "all"           — every non-deleted transaction
	//   - "uncategorized" — category_id IS NULL
	//   - "plaid_default" — categorization_method = 'plaid_default'
	//
	// Manual rows (categorization_method = 'manual') are NOT filtered out
	// here — the bulk-apply service inspects each row so it can count
	// "skipped_manual" for the response. For scope='plaid_default' the
	// method filter inherently excludes manual rows.
	ListForCategorizationScope(ctx context.Context, userID int64, scope string, afterID int64, limit int) ([]model.Transaction, error)
	// ExistingExternalIDs returns the subset of the supplied external_ids that
	// already have a LIVE (deleted_at IS NULL) transaction for the (user,
	// account) pair — matching the uq_transactions_external partial index. Used
	// by CSV import (#330) to classify rows as new vs duplicate before insert.
	// Empty input → empty set.
	ExistingExternalIDs(ctx context.Context, userID, accountID int64, externalIDs []string) (map[string]struct{}, error)
	// ImportBatch inserts CSV-sourced transactions in one round-trip, doing
	// nothing on conflict with the (account_id, external_id) partial unique
	// index uq_transactions_external. Returns the number of rows inserted —
	// the caller compares against len(txns) to count duplicates skipped by a
	// concurrent import. Like CreateBatch, this only guards LIVE duplicates;
	// soft-deleted rows sit outside the partial index.
	ImportBatch(ctx context.Context, txns []model.Transaction) (int64, error)
	// ImportJobAssetIDs locks reported positions for undo and returns the
	// assets of the import's live rows, including confirmed adjustments.
	ImportJobAssetIDs(ctx context.Context, userID, jobID int64) ([]int64, error)
	// SoftDeleteByImportJob soft-deletes every live row created by the job
	// (flow rows and reconciling adjustments) and returns how many were
	// removed. User-scoped.
	SoftDeleteByImportJob(ctx context.Context, userID, jobID int64) (int64, error)
	// CountLiveByImportJobs counts live rows with no other active support.
	CountLiveByImportJobs(ctx context.Context, userID int64, jobIDs []int64) (map[int64]int64, error)
	// ListUnmatchedTransfers returns the account's live, non-hidden,
	// unpaired rows in the Transfer category or its subcategories, dated
	// after after's calendar day when after is non-nil and through through's
	// calendar day, with no live unpaired row in another of the user's
	// accounts carrying the same asset, the exact opposite amount, and a
	// date within five days. Read-only; nothing is persisted.
	ListUnmatchedTransfers(ctx context.Context, userID, accountID int64, after *time.Time, through time.Time) ([]model.Transaction, error)
}

// CategorizationScopes enumerates the valid `scope` values for
// ListForCategorizationScope and the bulk re-categorize endpoint.
const (
	CategorizationScopeAll           = "all"
	CategorizationScopeUncategorized = "uncategorized"
	CategorizationScopePlaidDefault  = "plaid_default"

	// Scopes of apply runs that Organize records (ADR 0043).
	ApplyScopeOrganize = "organize"
	ApplyScopeAuto     = "auto"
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
	var t model.Transaction
	if err := r.db.WithContext(ctx).
		Where("user_id = ?", userID).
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
		// Bulk undo compares the parent timestamp, even when only split lines changed.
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

func (r *transactionRepo) CreateBatch(ctx context.Context, txns []model.Transaction) (int64, error) {
	if len(txns) == 0 {
		return 0, nil
	}
	// ON CONFLICT DO NOTHING on the partial unique index
	// `uq_transactions_user_plaid` (migration 000004 — user-scoped per #63):
	//   (user_id, plaid_transaction_id)
	//   WHERE deleted_at IS NULL AND plaid_transaction_id IS NOT NULL
	// Postgres requires the conflict target's columns AND its partial
	// predicate to match the index exactly, hence TargetWhere — without
	// it we get "no unique or exclusion constraint matching the ON CONFLICT
	// specification".
	//
	// Note: this only catches LIVE duplicates. A soft-deleted row with the
	// same (user_id, plaid_transaction_id) sits outside the partial index,
	// so a naive re-insert WOULD create a second row. The Plaid service's
	// resurrect-on-resurface pass (see plaid.Service.SyncTransactions)
	// handles that case by undeleting the existing row instead of inserting.
	res := r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}, {Name: "plaid_transaction_id"}},
		TargetWhere: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "deleted_at IS NULL AND plaid_transaction_id IS NOT NULL"},
		}},
		DoNothing: true,
	}).Create(&txns)
	if res.Error != nil {
		return 0, res.Error
	}
	return res.RowsAffected, nil
}

// softDeleteWhere soft-deletes the live rows matching cond in one UPDATE,
// recording who deleted them (#696) alongside deleted_at. updated_at is left
// alone, matching GORM's own soft delete.
func softDeleteWhere(tx *gorm.DB, by string, cond string, args ...any) *gorm.DB {
	return tx.Model(&model.Transaction{}).Where(cond, args...).
		UpdateColumns(map[string]any{"deleted_at": time.Now().UTC(), "deleted_by": by})
}

func (r *transactionRepo) ListForCategorizationScope(ctx context.Context, userID int64, scope string, afterID int64, limit int) ([]model.Transaction, error) {
	if limit <= 0 {
		limit = 1000
	}
	q := r.db.WithContext(ctx).
		Model(&model.Transaction{}).
		Where("user_id = ?", userID)
	if afterID > 0 {
		q = q.Where("id > ?", afterID)
	}
	switch scope {
	case CategorizationScopeUncategorized:
		q = q.Where("category_id IS NULL")
	case CategorizationScopePlaidDefault:
		q = q.Where("categorization_method = ?", "plaid_default")
	case CategorizationScopeAll, "":
		// no extra predicate
	default:
		return nil, errors.New("unknown categorization scope: " + scope)
	}
	var out []model.Transaction
	if err := q.Order("id ASC").Limit(limit).Find(&out).Error; err != nil {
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
