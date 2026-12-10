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
// PlanOwner — a personal book (user_id) or a household (household_id), per
// ADR-0018. Spend computation stays user-scoped: only the personal evaluation
// path uses it; household spend is computed by the aggregator.
type BudgetRepository interface {
	BudgetQuote(ctx context.Context, userID int64, on time.Time) (BudgetQuote, error)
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
	// CurrentPeriodSpend totals reported expenses net of refunds over [from, to)
	// for the categories covered by this budget.
	CurrentPeriodSpend(ctx context.Context, userID, quoteID int64, categoryIDs []int64, from, to time.Time) (BudgetActual, error)
	// SpendByCategoryInRange groups the same reported expenses by category.
	// One query for the whole batch — avoids N round-trips when computing
	// alerts across many budgets. Categories with no matching transactions
	// are simply absent from the result map.
	SpendByCategoryInRange(ctx context.Context, userID, quoteID int64, categoryIDs []int64, from, to time.Time) (map[int64]BudgetActual, error)
	// SpendByPeriod returns the spend of categoryIDs (same predicate as
	// CurrentPeriodSpend) bucketed by calendar period ("month", "week" or
	// "year", Monday-start weeks) over [from, to). Keys are the UTC bucket
	// start dates; periods with no spend are absent. Used for rollover.
	SpendByPeriod(ctx context.Context, userID, quoteID int64, categoryIDs []int64, unit string, from, to time.Time) (map[time.Time]BudgetActual, error)
	// SpendAllCategoriesInRange is the month's spending for every category
	// (nil = uncategorized) over [from, to), with the same predicate as
	// CurrentPeriodSpend and the Insights spending total — so its rows sum to
	// that total exactly (#589). Categories with no spend are absent.
	SpendAllCategoriesInRange(ctx context.Context, userID, quoteID int64, from, to time.Time) ([]CategorySpendItem, error)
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

func (r *budgetRepo) BudgetQuote(ctx context.Context, userID int64, on time.Time) (BudgetQuote, error) {
	db := r.db.WithContext(ctx)
	return budgetQuote(db, personalReportCurrency(db, userID), on)
}

func (r *budgetRepo) SpendByCategoryInRange(ctx context.Context, userID, quoteID int64, categoryIDs []int64, from, to time.Time) (map[int64]BudgetActual, error) {
	db := r.db.WithContext(ctx)
	lines := budgetSpendLines(db, quoteID).Where("l.user_id = ?", userID).Where("l.category_id IN ?", categoryIDs)
	rows, err := reportCategories(db, lines, from, to)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]BudgetActual, len(rows))
	for _, row := range rows {
		out[*row.CategoryID] = BudgetActual{Amount: row.Amount, MissingRate: !row.Complete}
	}
	return out, nil
}

func (r *budgetRepo) CurrentPeriodSpend(ctx context.Context, userID, quoteID int64, categoryIDs []int64, from, to time.Time) (BudgetActual, error) {
	db := r.db.WithContext(ctx)
	lines := budgetSpendLines(db, quoteID).Where("l.user_id = ?", userID).Where("l.category_id IN ?", categoryIDs)
	var actual BudgetActual
	err := reportedExpenses(db, lines, from, to).Select(budgetActual).Scan(&actual).Error
	return actual, err
}

func (r *budgetRepo) SpendByPeriod(ctx context.Context, userID, quoteID int64, categoryIDs []int64, unit string, from, to time.Time) (map[time.Time]BudgetActual, error) {
	db := r.db.WithContext(ctx)
	lines := budgetSpendLines(db, quoteID).Where("l.user_id = ?", userID).Where("l.category_id IN ?", categoryIDs)
	return budgetSpendByPeriod(db, lines, unit, from, to)
}

func (r *budgetRepo) SpendAllCategoriesInRange(ctx context.Context, userID, quoteID int64, from, to time.Time) ([]CategorySpendItem, error) {
	db := r.db.WithContext(ctx)
	return reportCategories(db, budgetSpendLines(db, quoteID).Where("l.user_id = ?", userID), from, to)
}
