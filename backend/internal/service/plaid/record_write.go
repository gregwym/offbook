package plaid

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

func (e RecordEdit) flow() service.CreateTransactionInput {
	account, _ := strconv.ParseInt(e.Fields["account_id"], 10, 64)
	day, _ := time.Parse(time.DateOnly, e.Fields["transaction_date"])
	amount, _ := decimal.NewFromString(e.Fields["amount"])
	input := service.CreateTransactionInput{AccountID: account, Amount: amount, TransactionDate: day}
	if v := e.Fields["category_id"]; v != "" {
		id, _ := strconv.ParseInt(v, 10, 64)
		input.CategoryID = &id
	}
	return input
}

// Values have already passed the same checks used to produce the preview.
func writeRecord(tx *gorm.DB, user int64, e RecordEdit, expected *recordEffects) (int64, error) {
	ctx := tx.Statement.Context
	f, id := e.Fields, e.ID
	str := func(k string) *string {
		v, ok := f[k]
		if !ok {
			return nil
		}
		return &v
	}
	clear := func(k string) bool { v, ok := f[k]; return ok && v == "" }
	num := func(k string) *int64 {
		if f[k] == "" {
			return nil
		}
		n, _ := strconv.ParseInt(f[k], 10, 64)
		return &n
	}
	flag := func(k string) *bool {
		if f[k] == "" {
			return nil
		}
		v := f[k] == "true"
		return &v
	}
	amount := func(k string) *decimal.Decimal {
		if f[k] == "" {
			return nil
		}
		v, _ := decimal.NewFromString(f[k])
		return &v
	}
	day := func(k string) *time.Time {
		if f[k] == "" {
			return nil
		}
		d, _ := time.Parse(time.DateOnly, f[k])
		return &d
	}
	cats := repository.NewCategoryRepository(tx)
	accts := repository.NewAccountRepository(tx)
	assets := repository.NewAssetRepository(tx)
	owner := repository.UserOwner(user)
	create := e.Action == "create"
	if e.Action == "delete" {
		if err := canRemove(tx, user, RecordChange{Table: e.Table, ID: id}); err != nil {
			return 0, err
		}
		if e.Table == "categories" {
			svc := service.NewCategoryService(cats).WithUsers(repository.NewUserRepository(tx))
			if _, err := svc.Delete(ctx, user, id, nil); err != nil {
				return 0, err
			}
			return id, nil
		}
		return id, removeRecord(tx, user, e.Table, id)
	}
	switch e.Table {
	case "accounts":
		svc := service.NewAccountService(tx, accts, assets, repository.NewPositionRepository(tx))
		if create {
			if _, err := assets.GetBySymbolKind(ctx, "USD", model.AssetKindFiat); err != nil {
				return 0, err
			}
			row, err := svc.Create(ctx, user, service.CreateAccountInput{Name: f["name"], InstitutionSlug: f["institution_slug"], AccountType: f["account_type"]})
			if err != nil {
				return 0, err
			}
			return row.ID, nil
		}
		_, err := svc.Update(ctx, user, id, service.UpdateAccountInput{Name: str("name"), IsActive: flag("is_active")})
		return id, err
	case "transactions":
		svc := recordTransactions(tx)
		if create {
			row, err := svc.Create(ctx, user, e.flow())
			if err != nil {
				return 0, err
			}
			if recordHash(effects(row)) != recordHash(expected) {
				return 0, ErrCorrectionConflict
			}
			return row.ID, nil
		}
		return id, svc.UpdateFlow(ctx, user, id, service.UpdateTransactionInput{
			Amount:          amount("amount"),
			TransactionDate: day("transaction_date"),
			CategoryID:      num("category_id"),
			ClearCategory:   clear("category_id"),
		})
	case "categories":
		svc := service.NewCategoryService(cats).WithUsers(repository.NewUserRepository(tx))
		if create {
			row, err := svc.Create(ctx, user, service.CreateCategoryInput{Name: f["name"], ParentID: num("parent_id")})
			if err != nil {
				return 0, err
			}
			return row.ID, nil
		}
		_, err := svc.Rename(ctx, user, id, f["name"])
		return id, err
	case "categorization_rules":
		svc := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(tx), cats).WithAccounts(accts)
		if create {
			row, err := svc.Create(ctx, user, service.CreateRuleInput{
				Pattern:      f["pattern"],
				MatchType:    f["match_type"],
				CategoryID:   num("category_id"),
				AccountID:    num("account_id"),
				HideMatches:  f["hide_matches"] == "true",
				MarkReviewed: f["mark_reviewed"] == "true",
			})
			if err != nil {
				return 0, err
			}
			return row.ID, nil
		}
		_, err := svc.Update(ctx, user, id, service.UpdateRuleInput{
			Pattern:         str("pattern"),
			MatchType:       str("match_type"),
			CategoryID:      num("category_id"),
			AccountID:       num("account_id"),
			HideMatches:     flag("hide_matches"),
			MarkReviewed:    flag("mark_reviewed"),
			ClearAccountID:  clear("account_id"),
			ClearCategoryID: clear("category_id"),
			IsActive:        flag("is_active"),
		})
		return id, err
	case "budgets":
		svc := service.NewBudgetService(repository.NewBudgetRepository(tx), cats)
		if create {
			row, err := svc.Create(ctx, owner, service.CreateBudgetInput{
				CategoryID: *num("category_id"),
				Period:     f["period"],
				Amount:     *amount("amount"),
				Rollover:   flag("rollover"),
			})
			if err != nil {
				return 0, err
			}
			return row.ID, nil
		}
		_, err := svc.Update(ctx, owner, id, service.UpdateBudgetInput{
			CategoryID: num("category_id"),
			Amount:     amount("amount"),
			Rollover:   flag("rollover"),
			IsActive:   flag("is_active"),
		})
		return id, err
	case "savings_goals":
		svc := service.NewSavingsGoalService(repository.NewSavingsGoalRepository(tx), accts)
		if create {
			row, err := svc.Create(ctx, owner, service.CreateGoalInput{
				Name:         f["name"],
				TargetAmount: *amount("target_amount"),
				AccountID:    num("account_id"),
				TargetDate:   day("target_date"),
			})
			if err != nil {
				return 0, err
			}
			return row.ID, nil
		}
		_, err := svc.Update(ctx, owner, id, service.UpdateGoalInput{
			Name:            str("name"),
			TargetAmount:    amount("target_amount"),
			AccountID:       num("account_id"),
			TargetDate:      day("target_date"),
			ClearTargetDate: clear("target_date"),
			ClearAccountID:  clear("account_id"),
		})
		return id, err
	case "plaid_transaction_links":
		return id, tx.Exec("UPDATE plaid_transaction_links SET confirmed_new=? WHERE user_id=? AND id=?", *flag("confirmed_new"), user, id).Error
	}
	return 0, ErrCorrectionSelection
}

func recordTransactions(tx *gorm.DB) *service.TransactionService {
	return service.NewTransactionService(repository.NewTransactionRepository(tx), repository.NewAccountRepository(tx), repository.NewCategoryRepository(tx)).
		WithRuleRepo(repository.NewCategorizationRuleRepository(tx)).
		WithStatementPositions(tx, repository.NewAssetRepository(tx))
}

func removeRecord(tx *gorm.DB, user int64, table string, id int64) error {
	if table == "transactions" {
		return recordTransactions(tx).DeleteFlow(tx.Statement.Context, user, id)
	}
	if recordSpecs[table].required == "" {
		return ErrCorrectionSelection
	}
	result := tx.Exec("UPDATE "+table+" SET deleted_at=now(),updated_at=now() WHERE user_id=? AND id=? AND deleted_at IS NULL", user, id)
	if result.Error != nil || result.RowsAffected != 1 {
		return ErrCorrectionConflict
	}
	return nil
}

// The target comes from the locked receipt, never the client. Restore only
// columns the forward operation could have affected. Preserve row identity.
func reverseRecord(tx *gorm.DB, user int64, ch RecordChange) error {
	if ch.After == nil {
		if err := canRemove(tx, user, ch); err != nil {
			return err
		}
		return removeRecord(tx, user, ch.Table, ch.ID)
	}
	spec := recordSpecs[ch.Table]
	cols := strings.Fields(spec.update)
	if ch.Table != "plaid_transaction_links" {
		cols = append(cols, "deleted_at")
	}
	if ch.Table == "transactions" {
		cols = append(cols, "categorization_method", "categorization_rule_id", "deleted_by")
	}
	var sets []string
	for _, col := range cols {
		sets = append(sets, col+"=old."+col)
	}
	if ch.Table != "plaid_transaction_links" {
		sets = append(sets, "updated_at=now()")
	}
	raw, err := json.Marshal(ch.After.Values)
	if err != nil {
		return err
	}
	where, args := "r.user_id=? AND r.id=?", []any{string(raw), user, ch.ID}
	if ch.Table == "categories" {
		// Shared catalog rows are not owner-scoped; the admin check was made
		// while planning this undo receipt.
		where, args = "r.id=?", []any{string(raw), ch.ID}
	}
	result := tx.Exec("UPDATE "+ch.Table+" r SET "+strings.Join(sets, ",")+" FROM jsonb_populate_record(NULL::"+ch.Table+",?::jsonb) old WHERE "+where, args...)
	if result.Error != nil || result.RowsAffected != 1 {
		return ErrCorrectionConflict
	}
	switch ch.Table {
	case "transactions":
		var key struct{ AccountID, AssetID int64 }
		if err := tx.Raw("SELECT account_id,asset_id FROM transactions WHERE user_id=? AND id=?", user, ch.ID).Scan(&key).Error; err != nil {
			return err
		}
		return refreshInvestmentPosition(tx.Statement.Context, tx, repository.NewTransactionRepository(tx), user, observedPositionKey{key.AccountID, key.AssetID})
	case "budgets":
		for day, value := range ch.Before.Limits {
			old, ok := ch.After.Limits[day]
			if !ok {
				if err := tx.Exec("DELETE FROM budget_amounts WHERE budget_id=? AND effective_from=?", ch.ID, day).Error; err != nil {
					return err
				}
			} else if old != value {
				if err := tx.Exec("UPDATE budget_amounts SET amount=?,updated_at=now() WHERE budget_id=? AND effective_from=?", old, ch.ID, day).Error; err != nil {
					return err
				}
			}
		}
	}
	return nil
}
