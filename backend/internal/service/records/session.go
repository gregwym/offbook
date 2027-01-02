package records

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// ErrRecordNotFound also covers records that belong to someone else.
var ErrRecordNotFound = service.NewInputError("no record with that ID is available")

// session is one open receipt with the domain services bound to its
// transaction. Edits go through the services the web app uses, so both follow
// the same rules.
type session struct {
	ctx       context.Context
	tx        *gorm.DB
	userID    int64
	receiptID int64
	origin    string
	ids       []int64
	// filed are the transactions that got a category by hand.
	filed     []int64
	household service.BookOf

	accounts     *service.AccountService
	transactions *service.TransactionService
	trades       *service.TradeService
	categories   *service.CategoryService
	rules        *service.CategorizationRuleService
	budgets      *service.BudgetService
	goals        *service.SavingsGoalService
	loans        *service.LoanService
}

func newSession(ctx context.Context, tx *gorm.DB, receipt *model.ChangeReceipt) *session {
	accounts := repository.NewAccountRepository(tx)
	assets := repository.NewAssetRepository(tx)
	categories := repository.NewCategoryRepository(tx)
	current := repository.NewCurrentPositionRepository(tx)
	prices := repository.NewPriceRepository(tx)
	rules := repository.NewCategorizationRuleRepository(tx)
	transactions := repository.NewTransactionRepository(tx)
	return &session{
		ctx: ctx, tx: tx, userID: receipt.UserID, receiptID: receipt.ID, origin: receipt.Origin,
		accounts: service.NewAccountService(tx, accounts, assets, current).
			WithValuation(valuation.NewService(current, prices, assets, accounts)),
		transactions: service.NewTransactionService(transactions, accounts, categories).
			WithStatementPositions(tx, assets).InBatch(),
		trades:     service.NewTradeService(tx, accounts, assets).InBatch(),
		categories: service.NewCategoryService(tx),
		rules:      service.NewCategorizationRuleService(rules, categories).WithBulkApply(transactions, tx).WithAccounts(accounts),
		budgets:    service.NewBudgetService(repository.NewBudgetRepository(tx), categories),
		goals:      service.NewSavingsGoalService(repository.NewSavingsGoalRepository(tx), accounts),
		loans:      service.NewLoanService(tx, accounts),
	}
}

// newPlan says whose budget or goal a new one is.
func (s *session) newPlan(shared bool) (repository.PlanOwner, error) {
	if !shared {
		return repository.UserOwner(s.userID), nil
	}
	book, err := s.household(s.ctx, s.userID)
	if err == nil && book.ReadOnly {
		err = service.NewInputError("you can view this household but not change it")
	}
	return book.Plans, err
}

// plan says whose the stored budget or goal is. One of another household is
// not found, like one of another person.
func (s *session) plan(store string, id int64) (repository.PlanOwner, error) {
	var households []int64
	if err := s.tx.Table(store).Where("id = ? AND household_id IS NOT NULL", id).Pluck("household_id", &households).Error; err != nil {
		return repository.PlanOwner{}, err
	}
	owner, err := s.newPlan(len(households) > 0)
	if errors.Is(err, service.ErrNoHousehold) || err == nil && len(households) > 0 && *owner.HouseholdID != households[0] {
		err = ErrRecordNotFound
	}
	return owner, err
}

// apply runs one edit and returns the ID of the record it created or changed.
func (s *session) apply(e Edit) (int64, error) {
	t, err := tableNamed(e.Table)
	if err != nil {
		return 0, err
	}
	run := t.actions[e.Action]
	if run == nil {
		return 0, service.NewInputError("%s supports: %s", t.Name, strings.Join(t.Actions, ", "))
	}
	if (e.ID > 0) == (e.Action == "create") {
		return 0, service.NewInputError("give id for update and delete, and leave it out for create")
	}
	var last int64
	if err := s.tx.Raw("SELECT coalesce(max(id), 0) FROM record_changes WHERE receipt_id = ?", s.receiptID).Scan(&last).Error; err != nil {
		return 0, err
	}
	if err := run(s, e.ID, e.Fields); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			err = ErrRecordNotFound
		}
		return 0, err
	}
	if e.ID != 0 {
		return e.ID, nil
	}
	var id int64
	err = s.tx.Raw(`SELECT row_id FROM record_changes WHERE receipt_id = ? AND id > ? AND table_name = ? AND before IS NULL
		ORDER BY id LIMIT 1`, s.receiptID, last, t.store).Scan(&id).Error
	return id, err
}

// owned requires a live row of the caller before a direct write.
func (s *session) owned(table string, id int64) *gorm.DB {
	return s.tx.Table(table).Where("id = ? AND user_id = ?", id, s.userID)
}

// one turns "matched nothing" into ErrRecordNotFound.
func one(result *gorm.DB) error {
	if result.Error == nil && result.RowsAffected == 0 {
		return ErrRecordNotFound
	}
	return result.Error
}

// Row reads the stored record, including fields the app does not show.
func (s *Service) Row(ctx context.Context, userID int64, table string, id int64) (map[string]any, error) {
	t, err := tableNamed(table)
	if err != nil {
		return nil, err
	}
	query := s.db.WithContext(ctx).Table("? AS t", clause.Table{Name: t.store}).Select("to_jsonb(t)")
	switch t.store {
	case "user_settings":
		if id != userID {
			return nil, ErrRecordNotFound
		}
		query = query.Where("t.user_id = ?", userID)
	case "categories":
		query = query.Where("t.id = ?", id)
	case "budgets", "savings_goals":
		book, err := s.household(ctx, userID)
		if err != nil && !errors.Is(err, service.ErrNoHousehold) {
			return nil, err
		}
		query = query.Where("t.id = ? AND (t.user_id = ? OR t.household_id = ?)", id, userID, book.Plans.HouseholdID)
	default:
		query = query.Where("t.id = ? AND t.user_id = ?", id, userID)
	}
	var raw []byte
	err = query.Row().Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrRecordNotFound
	}
	if err != nil {
		return nil, err
	}
	row, err := readable(raw)
	if err != nil || t.store != "transactions" {
		return row, err
	}
	var splits []byte
	if err := s.db.WithContext(ctx).Raw(`SELECT jsonb_agg(jsonb_build_object('category_id', category_id, 'amount', trim_scale(amount)::text, 'note', note, 'fixed_asset_account_id', fixed_asset_account_id) ORDER BY id)
		FROM transaction_splits WHERE transaction_id = ?`, id).Row().Scan(&splits); err != nil {
		return nil, err
	}
	if splits != nil {
		row["splits"] = json.RawMessage(splits)
	}
	return row, nil
}

func tableNamed(name string) (*Table, error) {
	i := slices.IndexFunc(tables, func(t Table) bool { return t.Name == name })
	if i < 0 {
		names := make([]string, 0, len(tables))
		for _, t := range tables {
			names = append(names, t.Name)
		}
		return nil, service.NewInputError("unknown table %q; choose one of: %s", name, strings.Join(names, ", "))
	}
	return &tables[i], nil
}
