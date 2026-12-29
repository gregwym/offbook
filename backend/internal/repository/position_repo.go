package repository

import (
	"context"
	"errors"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// PositionRepository is the data-access contract for positions. All reads
// are scoped by user_id — there is no cross-tenant "fetch by id" path.
// A (account_id, asset_id) pair has at most one live row (partial unique
// index uq_positions_account_asset).
type PositionRepository interface {
	GetByID(ctx context.Context, userID, id int64) (*model.Position, error)
	ListByAccountID(ctx context.Context, userID, accountID int64) ([]model.Position, error)
	ListIn(ctx context.Context, accounts AccountSet) ([]model.Position, error)
	HeldAssets(ctx context.Context, accounts ...AccountSet) ([]HeldAsset, error)
	// Upsert sets the position for (account_id, asset_id) to the provided
	// quantity (replacement, not delta — caller owns delta math). Without a
	// cost the saved one stays while the quantity does: once units came or
	// went, nobody knows what the rest cost.
	Upsert(ctx context.Context, p *model.Position) error
}

type positionRepo struct {
	current bool
	db      *gorm.DB
}

func NewPositionRepository(db *gorm.DB) PositionRepository {
	return &positionRepo{db: db}
}

// Explicit opt-in keeps trades, reconciliation and import on the ledger.
func NewCurrentPositionRepository(db *gorm.DB) PositionRepository {
	return &positionRepo{db: db, current: true}
}

func (r *positionRepo) GetByID(ctx context.Context, userID, id int64) (*model.Position, error) {
	var p model.Position
	if err := r.db.WithContext(ctx).
		Where("user_id = ?", userID).
		First(&p, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &p, nil
}

// holdingsPendingSQL mirrors AccountService.setBalance at account scope.
// A missing first snapshot has no position on which to flag an unknown quantity.
const holdingsPendingSQL = `(
	a.account_type IN ('investment', 'crypto')
	AND EXISTS (
		SELECT 1 FROM plaid_items i
		WHERE i.user_id = a.user_id AND i.plaid_item_id = a.plaid_item_id
		  AND i.deleted_at IS NULL
	)
	AND NOT EXISTS (
		SELECT 1 FROM ` + currentPositionsSQL + `
		WHERE p.user_id = a.user_id AND p.account_id = a.id AND p.deleted_at IS NULL
	)
)`

// positionBalanceUnconfirmedSQL uses positions p and accounts a. A finite
// Plaid activity window supplies movements, but no initial quantity.
const positionBalanceUnconfirmedSQL = `(
	a.plaid_item_id IS NOT NULL AND (
		(a.account_type IN ('investment', 'crypto') AND p.quantity <> 0)
		OR (a.account_type IN ('checking', 'savings', 'credit_card', 'loan') AND p.asset_id = a.primary_quote_asset_id)
	)
	AND (EXISTS (
		SELECT 1 FROM transactions t WHERE t.user_id = p.user_id AND t.account_id = p.account_id
		AND t.asset_id = p.asset_id AND t.deleted_at IS NULL AND t.source = 'plaid' AND t.kind IN ('flow', 'trade_leg')
	) OR (p.quantity = 0 AND NOT EXISTS (
		SELECT 1 FROM transactions t WHERE t.user_id = p.user_id AND t.account_id = p.account_id
		AND t.asset_id = p.asset_id AND t.deleted_at IS NULL
	)))
	AND NOT EXISTS (
		SELECT 1 FROM account_balance_observations o WHERE o.user_id = p.user_id AND o.account_id = p.account_id
		AND o.asset_id = p.asset_id
	)
	AND NOT EXISTS (
		SELECT 1 FROM transactions t WHERE t.user_id = p.user_id AND t.account_id = p.account_id
		AND t.asset_id = p.asset_id AND t.deleted_at IS NULL
		AND (t.kind = 'opening_balance' OR
			(t.kind = 'adjustment' AND a.account_type IN ('checking', 'savings', 'credit_card', 'loan')))
	)
)`

func (r *positionRepo) projectedPositions(ctx context.Context) *gorm.DB {
	query, unconfirmed := r.db.WithContext(ctx).Table("positions AS p"), positionBalanceUnconfirmedSQL
	if r.current {
		// Both branches already exclude deleted rows.
		query, unconfirmed = r.db.WithContext(ctx).Unscoped().Table(currentPositionsSQL), currentUnconfirmedSQL
	}
	return query.
		Select("p.*, held.kind AS asset_kind, " + unconfirmed + " AS balance_unconfirmed").
		Joins("JOIN accounts a ON a.id = p.account_id AND a.user_id = p.user_id").
		Joins("JOIN assets held ON held.id = p.asset_id")
}

func (r *positionRepo) ListByAccountID(ctx context.Context, userID, accountID int64) ([]model.Position, error) {
	var rows []model.Position
	if err := r.projectedPositions(ctx).
		Where("p.user_id = ? AND p.account_id = ?", userID, accountID).
		Order("p.id").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	if err := r.applyVesting(ctx, rows, Accounts(accountID)); err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *positionRepo) ListIn(ctx context.Context, accounts AccountSet) ([]model.Position, error) {
	var rows []model.Position
	if err := r.projectedPositions(ctx).
		Where(accounts.where("p.user_id", "p.account_id")).
		Order("p.account_id, p.id").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	if err := r.applyVesting(ctx, rows, accounts); err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *positionRepo) applyVesting(ctx context.Context, rows []model.Position, accounts AccountSet) error {
	if len(rows) == 0 {
		return nil
	}
	timeline, err := LoadVestingTimeline(ctx, r.db, accounts)
	if err != nil {
		return err
	}
	at := time.Now().UTC()
	for i := range rows {
		p := &rows[i]
		stockPlan := timeline.StockPlan[p.AccountID] && p.AssetKind == model.AssetKindEquity
		split := timeline.Split(p.Quantity, p.AccountID, p.AssetID, stockPlan, at, p.Mapped)
		if !split.Tracked {
			continue
		}
		p.VestingTracked, p.VestedQuantity, p.UnvestedQuantity, p.UnknownVestingQuantity = true, split.CountedQuantity, split.UnvestedQuantity, split.UnknownQuantity
		p.VestingState, p.VestingReason = split.State, split.Reason
	}
	return nil
}

func (r *positionRepo) Upsert(ctx context.Context, p *model.Position) error {
	// Conflict target is the partial unique index uq_positions_account_asset.
	// Postgres requires the index_predicate to match for partial-index UPSERT.
	return r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:     []clause.Column{{Name: "account_id"}, {Name: "asset_id"}},
			TargetWhere: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "deleted_at IS NULL"}}},
			DoUpdates: append(clause.AssignmentColumns([]string{"quantity", "updated_at"}), clause.Assignment{
				Column: clause.Column{Name: "cost_basis"},
				Value:  clause.Expr{SQL: "COALESCE(excluded.cost_basis, CASE WHEN positions.quantity = excluded.quantity THEN positions.cost_basis END)"},
			}),
		}).
		Create(p).Error
}

// HeldAsset is an asset in the ledger, with the days of its first and last
// entry, counted from ledgerDaySQL. Held is false once everyone sold all of it.
type HeldAsset struct {
	AssetID       int64
	PlaidSecurity bool
	First         time.Time
	Last          time.Time
	Held          bool
}

// HeldAssets lists everything these accounts hold or ever held. A matched code
// counts as the asset it belongs to.
func (r *positionRepo) HeldAssets(ctx context.Context, accounts ...AccountSet) ([]HeldAsset, error) {
	join, err := ledgerDays(ctx, r.db, accounts...)
	if err != nil {
		return nil, err
	}
	in := r.db.Where("FALSE")
	for _, set := range accounts {
		where, arg := set.where("t.user_id", "t.account_id")
		in = in.Or(where, arg)
	}
	var rows []HeldAsset
	err = r.db.WithContext(ctx).Raw(`
		SELECT asset_id, bool_or(plaid_security) AS plaid_security, MIN(first) AS first, MAX(last) AS last, bool_or(held) AS held
		FROM (?) AS each_person GROUP BY asset_id ORDER BY asset_id`,
		r.db.Table("transactions t").
			Select(`COALESCE(m.chosen_asset_id, t.asset_id) AS asset_id, MIN(`+ledgerDaySQL+`) AS first, MAX(t.transaction_date) AS last, SUM(`+ledgerAmountSQL+`) <> 0 AS held,
				bool_or(t.source='plaid' AND t.kind='trade_leg' AND EXISTS (SELECT 1 FROM source_records s WHERE s.transaction_id=t.id AND s.current AND s.outcome='booked')) AS plaid_security`).
			Joins(join).
			Joins("LEFT JOIN ("+AssetMatchesSQL+") m ON m.account_id = t.account_id AND m.asset_id = t.asset_id").
			Where("t.deleted_at IS NULL").Where(in).Group("t.user_id, COALESCE(m.chosen_asset_id, t.asset_id)"),
	).Scan(&rows).Error
	return rows, err
}
