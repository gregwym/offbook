package repository

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// lockPosition takes a transaction-scoped advisory lock on the (account,
// asset) position before its ledger is folded (#593). Every position write
// folds the ledger and then upserts the result; without the lock, two
// concurrent writers can each fold before seeing the other's row and the
// slower upsert commits a stale quantity. Under the lock the last writer's
// fold runs after every earlier writer committed, so it sees all their rows.
// It must be its own statement: under READ COMMITTED the fold's snapshot is
// taken when the fold starts, i.e. after the lock is granted. Outside a
// transaction the lock is released when the statement ends, so read-only
// callers only wait out an in-flight writer.
func (r *transactionRepo) lockPosition(ctx context.Context, accountID, assetID int64) error {
	return r.db.WithContext(ctx).
		Exec(`SELECT pg_advisory_xact_lock(hashtextextended(format('position:%s:%s', ?::bigint, ?::bigint), 0))`, accountID, assetID).
		Error
}

func (r *transactionRepo) ListByAccountAndAsset(ctx context.Context, userID, accountID, assetID int64) ([]model.Transaction, error) {
	if err := r.lockPosition(ctx, accountID, assetID); err != nil {
		return nil, err
	}
	var out []model.Transaction
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND asset_id = ?", userID, accountID, assetID).
		Order("transaction_date ASC, id ASC").
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *transactionRepo) ListByAccount(ctx context.Context, userID, accountID int64) ([]model.Transaction, error) {
	if err := r.db.WithContext(ctx).Exec(`SELECT pg_advisory_xact_lock(hashtextextended(format('position:%s:%s', ?::bigint, asset_id), 0))
		FROM (SELECT DISTINCT asset_id FROM transactions WHERE user_id = ? AND account_id = ? AND deleted_at IS NULL) a`,
		accountID, userID, accountID).Error; err != nil {
		return nil, err
	}
	var out []model.Transaction
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND account_id = ?", userID, accountID).
		Order("transaction_date ASC, id ASC").
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

// CostEntry is one ledger row the cost-basis walk reads: the row itself plus
// its category's slugs and, for a trade leg, its partner's account, asset and
// amount (already joined, never queried per row).
type CostEntry struct {
	model.Transaction
	CategorySlug       string
	CategoryParentSlug string
	PairAccountID      *int64
	PairAssetID        *int64
	PairAmount         *decimal.Decimal
}

func (r *transactionRepo) ListForCostBasis(ctx context.Context, userID, accountID, assetID int64) ([]CostEntry, error) {
	if err := r.lockPosition(ctx, accountID, assetID); err != nil {
		return nil, err
	}
	var out []CostEntry
	err := r.db.WithContext(ctx).Raw(`
		SELECT t.id, t.user_id, t.account_id, t.asset_id, t.category_id, t.kind, t.amount,
		       t.transaction_date, t.source, t.transfer_pair_id, t.total_cost, t.deleted_at,
		       COALESCE(c.slug, '') AS category_slug,
		       COALESCE(p.slug, '') AS category_parent_slug,
		       pair.account_id AS pair_account_id,
		       pair.asset_id AS pair_asset_id,
		       pair.amount AS pair_amount
		FROM transactions t
		LEFT JOIN categories c ON c.id = t.category_id AND c.deleted_at IS NULL
		LEFT JOIN categories p ON p.id = c.parent_id AND p.deleted_at IS NULL
		LEFT JOIN transactions pair ON pair.id = t.transfer_pair_id AND pair.deleted_at IS NULL
		WHERE t.deleted_at IS NULL AND t.user_id = ? AND t.account_id = ? AND t.asset_id = ?
		ORDER BY t.transaction_date ASC, t.id ASC
	`, userID, accountID, assetID).Scan(&out).Error
	return out, err
}

// ListForCostBasisOf reads the cost-basis entries of a person's holdings in one
// query, ordered by pair and date, so a report can walk all of them from one
// read instead of one query per holding (#1294).
func ListForCostBasisOf(ctx context.Context, db *gorm.DB, userID int64, holdings AccountAssets) ([]CostEntry, error) {
	return ListForCostBasisOfUsers(ctx, db, []int64{userID}, holdings)
}

// ListForCostBasisOfUsers reads the live cost-basis entries of the named
// holdings for several people in one query, for a report over a household book
// (#1297). Like ListForCostBasisOf it narrows the ledger rows to the holdings a
// report needs (#1299).
func ListForCostBasisOfUsers(ctx context.Context, db *gorm.DB, userIDs []int64, holdings AccountAssets) ([]CostEntry, error) {
	if len(userIDs) == 0 || len(holdings.accounts) == 0 {
		return nil, nil
	}
	only, args := holdings.where("t.account_id", "t.asset_id")
	var out []CostEntry
	err := db.WithContext(ctx).Raw(`
		SELECT t.id, t.user_id, t.account_id, t.asset_id, t.category_id, t.kind, t.amount,
		       t.transaction_date, t.source, t.transfer_pair_id, t.total_cost, t.deleted_at,
		       t.description,
		       COALESCE(c.slug, '') AS category_slug,
		       COALESCE(p.slug, '') AS category_parent_slug,
		       pair.account_id AS pair_account_id,
		       pair.asset_id AS pair_asset_id,
		       pair.amount AS pair_amount
		FROM transactions t
		LEFT JOIN categories c ON c.id = t.category_id AND c.deleted_at IS NULL
		LEFT JOIN categories p ON p.id = c.parent_id AND p.deleted_at IS NULL
		LEFT JOIN transactions pair ON pair.id = t.transfer_pair_id AND pair.deleted_at IS NULL
		WHERE t.deleted_at IS NULL AND t.user_id IN ? AND `+only+`
		ORDER BY t.account_id ASC, t.asset_id ASC, t.transaction_date ASC, t.id ASC
	`, append([]any{userIDs}, args...)...).Scan(&out).Error
	return out, err
}

func (r *transactionRepo) FoldQuantity(ctx context.Context, userID, accountID, assetID int64) (decimal.Decimal, error) {
	if err := r.lockPosition(ctx, accountID, assetID); err != nil {
		return decimal.Zero, err
	}
	var s string
	if err := r.db.WithContext(ctx).Raw(`
		SELECT COALESCE(SUM(amount), 0)::text
		FROM transactions
		WHERE deleted_at IS NULL
		  AND user_id = ? AND account_id = ? AND asset_id = ?
	`, userID, accountID, assetID).Scan(&s).Error; err != nil {
		return decimal.Zero, err
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero, err
	}
	return d, nil
}

// AccountAssetPair identifies one (account, asset) position key. Returned by
// DistinctAccountAssetPairs for the positions rebuild.
type AccountAssetPair struct {
	AccountID int64
	AssetID   int64
}

func (r *transactionRepo) DistinctAccountAssetPairs(ctx context.Context, userID int64) ([]AccountAssetPair, error) {
	var out []AccountAssetPair
	if err := r.db.WithContext(ctx).
		Model(&model.Transaction{}).
		Distinct("account_id", "asset_id").
		Where("user_id = ? AND deleted_at IS NULL", userID).
		Order("account_id, asset_id").
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *transactionRepo) FoldQuantityThrough(ctx context.Context, userID, accountID, assetID int64, through time.Time) (decimal.Decimal, error) {
	if err := r.lockPosition(ctx, accountID, assetID); err != nil {
		return decimal.Zero, err
	}
	var s string
	if err := r.db.WithContext(ctx).Raw(`
		SELECT COALESCE(SUM(t.amount), 0)::text
		FROM transactions t
		JOIN accounts a ON a.id = t.account_id AND a.user_id = t.user_id
		WHERE t.deleted_at IS NULL
		  AND t.user_id = ? AND t.account_id = ? AND t.asset_id = ?
		  AND ((t.kind = ? AND a.account_type <> 'fixed_asset') OR t.transaction_date <= ?::date)
	`, userID, accountID, assetID, model.KindOpeningBalance, through.UTC().Format("2006-01-02")).Scan(&s).Error; err != nil {
		return decimal.Zero, err
	}
	return decimal.NewFromString(s)
}

func (r *transactionRepo) EarliestReconcilingAfter(ctx context.Context, userID, accountID, assetID int64, after time.Time) (*time.Time, error) {
	var out []time.Time
	if err := r.db.WithContext(ctx).
		Model(&model.Transaction{}).
		Where("user_id = ? AND account_id = ? AND asset_id = ? AND kind IN ? AND transaction_date > ?::date",
			userID, accountID, assetID, []string{model.KindOpeningBalance, model.KindAdjustment},
			after.UTC().Format("2006-01-02")).
		Where("(kind <> ? OR caused_by_observation_id IS NULL)", model.KindOpeningBalance).
		Order("transaction_date ASC").
		Limit(1).
		Pluck("transaction_date", &out).Error; err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	return &out[0], nil
}

func (r *transactionRepo) HasBalanceHistory(ctx context.Context, userID, accountID, assetID int64) (bool, error) {
	var found bool
	err := r.db.WithContext(ctx).Raw(`SELECT EXISTS(
   SELECT 1 FROM account_balance_observations WHERE user_id=? AND account_id=? AND asset_id=?
   UNION ALL SELECT 1 FROM transactions WHERE user_id=? AND account_id=? AND asset_id=? AND deleted_at IS NULL AND kind IN ('opening_balance','adjustment')
 )`, userID, accountID, assetID, userID, accountID, assetID).Scan(&found).Error
	return found, err
}

func (r *transactionRepo) ListReconciling(ctx context.Context, userID, accountID int64) ([]model.Transaction, error) {
	var out []model.Transaction
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND kind IN ?",
			userID, accountID, []string{model.KindOpeningBalance, model.KindAdjustment}).
		Order("transaction_date ASC, id ASC").
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *transactionRepo) FoldBeforeReconciliation(ctx context.Context, anchor *model.Transaction) (decimal.Decimal, error) {
	// An opening is dated before the entries that its report covers, so the
	// report says where the sum ends, not the opening's own date. A report
	// for a whole day is pinned to its midnight and covers all of that day.
	// Investment history uses the provider's booking day. For bank and card
	// activity imported on its booking day, keep the same-day arrival order.
	var s string
	if err := r.db.WithContext(ctx).Raw(`
		WITH checkpoint AS (
			SELECT o.id, o.as_of, (o.as_of AT TIME ZONE 'UTC')::date AS day,
				a.account_type IN ('investment', 'crypto') AS portfolio,
				o.source <> 'plaid' AND (o.as_of AT TIME ZONE 'UTC')::time = '00:00' AS whole_day
			FROM account_balance_observations o
			JOIN accounts a ON a.id = o.account_id AND a.user_id = o.user_id
			WHERE o.id = ? AND o.user_id = ? AND o.account_id = ? AND o.asset_id = ?
			  AND ((o.source = 'plaid' AND (o.as_of AT TIME ZONE 'UTC')::date = ?::date) OR ? = 'opening_balance')
		)
		SELECT COALESCE(SUM(t.amount), 0)::text
		FROM transactions t
		LEFT JOIN checkpoint c ON TRUE
		LEFT JOIN account_balance_observations linked
		  ON c.id IS NOT NULL AND linked.id = t.caused_by_observation_id
		  AND linked.user_id = t.user_id AND linked.account_id = t.account_id AND linked.asset_id = t.asset_id
		WHERE t.deleted_at IS NULL
		  AND t.user_id = ? AND t.account_id = ? AND t.asset_id = ?
		  AND t.transaction_date <= COALESCE(c.day, ?::date)
		  AND t.id <> ?
		  AND CASE
			WHEN c.id IS NULL THEN (t.transaction_date, t.id) < (?::date, ?)
			WHEN t.transaction_date < c.day THEN TRUE
			WHEN (linked.as_of AT TIME ZONE 'UTC')::date = c.day
				THEN (linked.as_of, linked.id) < (c.as_of, c.id)
			WHEN linked.id IS NOT NULL THEN TRUE
			WHEN t.source = 'plaid' AND (c.portfolio OR (t.created_at AT TIME ZONE 'UTC')::date > c.day) THEN TRUE
			WHEN c.whole_day THEN TRUE
			ELSE t.created_at <= c.as_of
		  END
	`, anchor.CausedByObservationID, anchor.UserID, anchor.AccountID, anchor.AssetID, anchor.TransactionDate, anchor.Kind,
		anchor.UserID, anchor.AccountID, anchor.AssetID, anchor.TransactionDate, anchor.ID, anchor.TransactionDate, anchor.ID).Scan(&s).Error; err != nil {
		return decimal.Zero, err
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero, err
	}
	return d, nil
}

func (r *transactionRepo) AcknowledgeAdjustment(ctx context.Context, userID, transactionID int64, note *string) (*model.Transaction, error) {
	now := time.Now().UTC()
	res := r.db.WithContext(ctx).
		Model(&model.Transaction{}).
		Where("id = ? AND user_id = ? AND kind = ?", transactionID, userID, model.KindAdjustment).
		Updates(map[string]any{
			"acknowledged_at":   now,
			"acknowledged_note": note,
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrNotFound
	}
	return r.GetWithHidden(ctx, userID, transactionID)
}

func (r *transactionRepo) ListUnacknowledgedAdjustments(ctx context.Context, userID int64) ([]model.Transaction, error) {
	var out []model.Transaction
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND kind = ? AND acknowledged_at IS NULL", userID, model.KindAdjustment).
		Order("transaction_date ASC, id ASC").
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}
