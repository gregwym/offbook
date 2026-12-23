package mcptools

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/records"
)

type deletedFilter struct {
	mcpserver.Page
	days
	AccountID mcpserver.ID `json:"account_id,omitempty"`
}

// deleted defines a view of removed rows; T is the row with its deletion time.
func deleted[T any](src Sources, name, about string, table any, account string) View {
	return view("deleted."+name, about, func(ctx context.Context, userID int64, in deletedFilter) (Result, error) {
		from, to, err := in.bounds()
		if err != nil {
			return Result{}, err
		}
		query := src.DB.WithContext(ctx).Session(&gorm.Session{}).Unscoped().Model(table).
			Where("user_id = ? AND deleted_at IS NOT NULL", userID)
		if from != nil {
			query = query.Where("deleted_at >= ?", *from)
		}
		if to != nil {
			query = query.Where("deleted_at < ?", to.AddDate(0, 0, 1))
		}
		if in.AccountID != 0 {
			query = query.Where(account+" = ?", in.AccountID)
		}
		return stored[T](query, "deleted_at DESC, id DESC", in.Page)
	})
}

func (src Sources) historyViews() []View {
	changes := records.New(src.DB, src.Household.Book)
	return []View{
		view("records", "The tables the change tool can edit, with their fields.", func(context.Context, int64, none) (Result, error) {
			return one(records.Tables(), nil)
		}),
		view("record", "One record as stored.", func(ctx context.Context, userID int64, in struct {
			Table string       `json:"table"`
			ID    mcpserver.ID `json:"id"`
		}) (Result, error) {
			return one(changes.Row(ctx, userID, in.Table, int64(in.ID)))
		}),
		view("receipts", "What was changed or undone through this interface, newest first.", func(ctx context.Context, userID int64, in mcpserver.Page) (Result, error) {
			rows, total, err := changes.Receipts(ctx, userID, in.Size(), in.Skip())
			return Result{Data: rows, Total: &total}, err
		}),
		view("receipt", "Every row one change touched, before and after.", func(ctx context.Context, userID int64, in struct {
			ID          mcpserver.ID `json:"receipt_id,omitempty"`
			OperationID string       `json:"operation_id,omitempty" jsonschema:"The one sent with the change. Give this or receipt_id."`
		}) (Result, error) {
			if (in.ID == 0) == (in.OperationID == "") {
				return Result{}, service.NewInputError("give receipt_id or operation_id")
			}
			return one(changes.Receipt(ctx, userID, int64(in.ID), in.OperationID))
		}),
		deleted[struct {
			model.Account
			DeletedAt time.Time `json:"deleted_at"`
		}](src, "accounts", "Accounts you deleted.", &model.Account{}, "id"),
		deleted[struct {
			model.Transaction
			DeletedAt time.Time `json:"deleted_at"`
			DeletedBy *string   `json:"deleted_by"`
		}](src, "transactions", "Entries that were deleted, and whether you, a sync or an undo removed them.", &model.Transaction{}, "account_id"),
		view("rules.runs", "Past rules, Organize and automatic runs, how many entries each changed, and whether it was undone.", func(ctx context.Context, userID int64, in mcpserver.Page) (Result, error) {
			return stored[model.RuleApplyRun](src.DB.WithContext(ctx).Model(&model.RuleApplyRun{}).Where("user_id = ?", userID), "id DESC", in)
		}),
		view("rules.changes", "What one rules run changed.", func(ctx context.Context, userID int64, in struct {
			mcpserver.Page
			RunID mcpserver.ID `json:"run_id"`
		}) (Result, error) {
			return stored[model.RuleApplyChange](src.DB.WithContext(ctx).Model(&model.RuleApplyChange{}).
				Joins("JOIN rule_apply_runs r ON r.id = rule_apply_changes.run_id").
				Where("r.user_id = ? AND r.id = ?", userID, in.RunID), "rule_apply_changes.id", in.Page)
		}),
	}
}
