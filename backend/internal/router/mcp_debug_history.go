package router

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

func debugDatabasePage[T any](query *gorm.DB, order string, in debugPage) (mcpserver.DebugResult, error) {
	var total int64
	if err := query.Session(&gorm.Session{}).Select("count(*)").Count(&total).Error; err != nil {
		return mcpserver.DebugResult{}, err
	}
	rows := []T{}
	err := query.Order(order).Limit(in.size()).Offset(in.Offset).Find(&rows).Error
	return mcpserver.DebugResult{Data: rows, Total: &total}, err
}

type debugHistoryInput struct {
	debugPage
	debugDateRange
	View      string `json:"view" jsonschema:"Select deleted_accounts, deleted_transactions, deleted_positions, transfer_candidates, transfer_dismissals, rule_runs, or rule_changes."`
	AccountID int64  `json:"account_id,omitempty" jsonschema:"Filter deleted entries by account ID."`
	RunID     int64  `json:"run_id,omitempty" jsonschema:"Rule application run ID for rule_changes."`
}

type debugDeletedAccount struct {
	model.Account
	DeletedAt time.Time `json:"deleted_at"`
}

type debugDeletedTransaction struct {
	model.Transaction
	DeletedAt time.Time `json:"deleted_at"`
	DeletedBy *string   `json:"deleted_by"`
}

type debugDeletedPosition struct {
	model.Position
	DeletedAt time.Time `json:"deleted_at"`
}

func registerDebugHistory(t *mcpserver.DebugTools, db *gorm.DB, transfers *service.TransferMatchingService) {
	mcpserver.AddDebugTool(t, "offbook_history", "Read saved diagnostic history of your deleted ledger records, transfer matching, and rule applications. Date filters apply to deleted records by deletion date.",
		func(ctx context.Context, userID int64, in debugHistoryInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			from, to, err := in.parse()
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.AccountID < 0 || in.RunID < 0 {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Account and run IDs must be positive when provided.")
			}
			owned := db.WithContext(ctx).Where("user_id = ?", userID)
			deleted := owned.Session(&gorm.Session{}).Unscoped().Where("deleted_at IS NOT NULL")
			if from != nil {
				deleted = deleted.Where("deleted_at >= ?", *from)
			}
			if to != nil {
				deleted = deleted.Where("deleted_at < ?", to.AddDate(0, 0, 1))
			}
			switch in.View {
			case "deleted_accounts":
				if in.AccountID != 0 {
					deleted = deleted.Where("id = ?", in.AccountID)
				}
				return debugDatabasePage[debugDeletedAccount](deleted.Model(&model.Account{}), "deleted_at DESC, id DESC", in.debugPage)
			case "deleted_transactions":
				if in.AccountID != 0 {
					deleted = deleted.Where("account_id = ?", in.AccountID)
				}
				return debugDatabasePage[debugDeletedTransaction](deleted.Model(&model.Transaction{}), "deleted_at DESC, id DESC", in.debugPage)
			case "deleted_positions":
				if in.AccountID != 0 {
					deleted = deleted.Where("account_id = ?", in.AccountID)
				}
				return debugDatabasePage[debugDeletedPosition](deleted.Model(&model.Position{}).Select("positions.*"), "deleted_at DESC, id DESC", in.debugPage)
			case "transfer_candidates":
				rows, err := transfers.ProposeMatches(ctx, userID)
				return debugListPage(rows, in.debugPage), err
			case "transfer_dismissals":
				return debugDatabasePage[model.TransferMatchDismissal](owned.Model(&model.TransferMatchDismissal{}), "id DESC", in.debugPage)
			case "rule_runs":
				return debugDatabasePage[model.RuleApplyRun](owned.Model(&model.RuleApplyRun{}), "id DESC", in.debugPage)
			case "rule_changes":
				if in.RunID == 0 {
					return mcpserver.DebugResult{}, mcpserver.DebugError("Provide a rule application run ID for rule_changes.")
				}
				changes := db.WithContext(ctx).Model(&model.RuleApplyChange{}).
					Joins("JOIN rule_apply_runs r ON r.id = rule_apply_changes.run_id").
					Where("r.user_id = ? AND r.id = ?", userID, in.RunID)
				return debugDatabasePage[model.RuleApplyChange](changes, "rule_apply_changes.id", in.debugPage)
			default:
				return mcpserver.DebugResult{}, mcpserver.DebugError("Choose one of the history views listed by this tool.")
			}
		})
}
