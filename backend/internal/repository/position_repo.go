package repository

import (
	"context"
	"errors"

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
	ListByUserID(ctx context.Context, userID int64) ([]model.Position, error)
	// Upsert sets the position for (account_id, asset_id) to the provided
	// quantity (replacement, not delta — caller owns delta math). When the
	// row already exists, cost_basis is updated only if non-nil on `p`.
	Upsert(ctx context.Context, p *model.Position) error
}

type positionRepo struct {
	db *gorm.DB
}

func NewPositionRepository(db *gorm.DB) PositionRepository {
	return &positionRepo{db: db}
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

// positionBalanceUnconfirmedSQL uses positions p and accounts a. A finite
// Plaid activity window supplies movements, but no initial quantity.
const positionBalanceUnconfirmedSQL = `(
	a.plaid_item_id IS NOT NULL AND a.account_type IN ('investment', 'crypto') AND p.quantity <> 0
	AND EXISTS (
		SELECT 1 FROM transactions t WHERE t.user_id = p.user_id AND t.account_id = p.account_id
		AND t.asset_id = p.asset_id AND t.deleted_at IS NULL AND t.source = 'plaid' AND t.plaid_transaction_id IS NOT NULL
	)
	AND NOT EXISTS (
		SELECT 1 FROM account_balance_observations o WHERE o.user_id = p.user_id AND o.account_id = p.account_id
		AND o.asset_id = p.asset_id
	)
	AND NOT EXISTS (
		SELECT 1 FROM transactions t WHERE t.user_id = p.user_id AND t.account_id = p.account_id
		AND t.asset_id = p.asset_id AND t.deleted_at IS NULL AND t.kind = 'opening_balance'
	)
)`

func (r *positionRepo) projectedPositions(ctx context.Context) *gorm.DB {
	return r.db.WithContext(ctx).Table("positions AS p").
		Select("p.*, " + positionBalanceUnconfirmedSQL + " AS balance_unconfirmed").
		Joins("JOIN accounts a ON a.id = p.account_id AND a.user_id = p.user_id")
}

func (r *positionRepo) ListByAccountID(ctx context.Context, userID, accountID int64) ([]model.Position, error) {
	var rows []model.Position
	if err := r.projectedPositions(ctx).
		Where("p.user_id = ? AND p.account_id = ?", userID, accountID).
		Order("p.id").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *positionRepo) ListByUserID(ctx context.Context, userID int64) ([]model.Position, error) {
	var rows []model.Position
	if err := r.projectedPositions(ctx).
		Where("p.user_id = ?", userID).
		Order("p.account_id, p.id").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (r *positionRepo) Upsert(ctx context.Context, p *model.Position) error {
	// Conflict target is the partial unique index uq_positions_account_asset.
	// Postgres requires the index_predicate to match for partial-index UPSERT.
	updates := []string{"quantity", "updated_at"}
	if p.CostBasis != nil {
		updates = append(updates, "cost_basis")
	}
	return r.db.WithContext(ctx).
		Clauses(clause.OnConflict{
			Columns:     []clause.Column{{Name: "account_id"}, {Name: "asset_id"}},
			TargetWhere: clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: "deleted_at IS NULL"}}},
			DoUpdates:   clause.AssignmentColumns(updates),
		}).
		Create(p).Error
}
