package repository

import (
	"context"
	"errors"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// BudgetRepository is the data-access contract for budgets. CRUD is scoped by
// PlanOwner, a person or a household (ADR-0018). Spending is read through a
// Book with the same predicate as Insights.
type BudgetRepository interface {
	// Create inserts the budget and its first limit-history row, effective
	// from amountFrom, in one transaction (#580).
	Create(ctx context.Context, b *model.Budget, amountFrom time.Time) error
	GetByID(ctx context.Context, owner PlanOwner, id int64) (*model.Budget, error)
	List(ctx context.Context, owner PlanOwner) ([]model.Budget, error)
	// Update saves the budget. A non-nil change also records the new limit
	// in the limit history, in the same transaction (#580).
	Update(ctx context.Context, b *model.Budget, change *BudgetLimitChange) error
	// AmountHistory returns a budget's limit history, oldest first. Callers
	// must have resolved the budget through an owner-scoped read.
	AmountHistory(ctx context.Context, budgetID int64) ([]model.BudgetAmount, error)
	SoftDelete(ctx context.Context, owner PlanOwner, id int64) error
	// BudgetQuote is the currency budgets are reported in on a day.
	BudgetQuote(ctx context.Context, book Book, on time.Time) (BudgetQuote, error)
	// SpendByPeriod totals expenses net of refunds over [from, to) for
	// categoryIDs, by calendar period ("month", "week" from Monday, or "year").
	// Keys are the UTC period starts; periods with no spend are absent.
	SpendByPeriod(ctx context.Context, book Book, quoteID int64, categoryIDs []int64, unit string, from, to time.Time) (map[time.Time]BudgetActual, error)
	// SpendByCategory is the same spending for every category (nil =
	// uncategorized), so its rows sum to the Insights total exactly (#589).
	SpendByCategory(ctx context.Context, book Book, quoteID int64, from, to time.Time) ([]CategorySpendItem, error)
}

// BudgetLimitChange records a limit edit (#580): b.Amount applies from From
// (the current period start). Earlier periods keep Prev, the limit before the
// edit: when no history row predates From, Prev is pinned at PrevFrom (the
// period before) so an edit in the creation period doesn't rewrite the months
// the user already looked at.
type BudgetLimitChange struct {
	From     time.Time
	PrevFrom time.Time
	Prev     decimal.Decimal
}

type budgetRepo struct {
	db *gorm.DB
}

func NewBudgetRepository(db *gorm.DB) BudgetRepository {
	return &budgetRepo{db: db}
}

func (r *budgetRepo) Create(ctx context.Context, b *model.Budget, amountFrom time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(b).Error; err != nil {
			return err
		}
		return upsertBudgetAmount(tx, b.ID, b.Amount, amountFrom)
	})
}

// upsertBudgetAmount records amount as the limit from `from`; a second edit
// in the same period replaces the first.
func upsertBudgetAmount(tx *gorm.DB, budgetID int64, amount decimal.Decimal, from time.Time) error {
	return tx.Exec(`INSERT INTO budget_amounts (budget_id, amount, effective_from)
		VALUES (?, ?, ?)
		ON CONFLICT (budget_id, effective_from)
		DO UPDATE SET amount = EXCLUDED.amount, updated_at = now()`,
		budgetID, amount, from.UTC().Format("2006-01-02")).Error
}

func (r *budgetRepo) AmountHistory(ctx context.Context, budgetID int64) ([]model.BudgetAmount, error) {
	var out []model.BudgetAmount
	if err := r.db.WithContext(ctx).
		Where("budget_id = ?", budgetID).
		Order("effective_from ASC").
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *budgetRepo) GetByID(ctx context.Context, owner PlanOwner, id int64) (*model.Budget, error) {
	var b model.Budget
	if err := owner.Apply(r.db.WithContext(ctx)).
		First(&b, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &b, nil
}

func (r *budgetRepo) List(ctx context.Context, owner PlanOwner) ([]model.Budget, error) {
	var out []model.Budget
	if err := owner.Apply(r.db.WithContext(ctx)).
		Order("is_active DESC, id ASC").
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (r *budgetRepo) Update(ctx context.Context, b *model.Budget, change *BudgetLimitChange) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := PlanOwner{UserID: b.UserID, HouseholdID: b.HouseholdID}.
			Apply(tx).
			Save(b)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrNotFound
		}
		if change == nil {
			return nil
		}
		if err := tx.Exec(`INSERT INTO budget_amounts (budget_id, amount, effective_from)
			SELECT ?, ?, ?
			 WHERE NOT EXISTS (SELECT 1 FROM budget_amounts WHERE budget_id = ? AND effective_from < ?)`,
			b.ID, change.Prev, change.PrevFrom.UTC().Format("2006-01-02"),
			b.ID, change.From.UTC().Format("2006-01-02")).Error; err != nil {
			return err
		}
		return upsertBudgetAmount(tx, b.ID, b.Amount, change.From)
	})
}

func (r *budgetRepo) SoftDelete(ctx context.Context, owner PlanOwner, id int64) error {
	res := owner.Apply(r.db.WithContext(ctx)).
		Delete(&model.Budget{}, id)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *budgetRepo) BudgetQuote(ctx context.Context, book Book, on time.Time) (BudgetQuote, error) {
	db := r.db.WithContext(ctx)
	return budgetQuote(db, reportCurrency(db, book), on)
}

func (r *budgetRepo) SpendByPeriod(ctx context.Context, book Book, quoteID int64, categoryIDs []int64, unit string, from, to time.Time) (map[time.Time]BudgetActual, error) {
	db := r.db.WithContext(ctx)
	lines := budgetSpendLines(db, book, quoteID).Where("l.category_id IN ?", categoryIDs)
	return budgetSpendByPeriod(db, lines, unit, from, to)
}

func (r *budgetRepo) SpendByCategory(ctx context.Context, book Book, quoteID int64, from, to time.Time) ([]CategorySpendItem, error) {
	db := r.db.WithContext(ctx)
	return reportCategories(db, budgetSpendLines(db, book, quoteID), from, to)
}
