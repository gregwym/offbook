package router

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

type debugImportInput struct {
	debugPage
	View      string `json:"view" jsonschema:"Select history, jobs, or staged_rows."`
	AccountID int64  `json:"account_id" jsonschema:"Your Offbook account ID."`
	JobID     int64  `json:"job_id,omitempty" jsonschema:"Required for staged_rows. Optional filter for jobs."`
}

type debugImportJob struct {
	ID            int64            `json:"id"`
	AccountID     int64            `json:"account_id"`
	Source        string           `json:"source"`
	Extractor     *string          `json:"extractor"`
	Provider      *string          `json:"provider"`
	Status        string           `json:"status"`
	RowsTotal     *int             `json:"rows_total"`
	RowsImported  *int             `json:"rows_imported"`
	RowsDuplicate *int             `json:"rows_duplicate"`
	RowsError     *int             `json:"rows_error"`
	RowSum        *decimal.Decimal `json:"row_sum"`
	Reconciled    *bool            `json:"reconciled"`
	CreatedAt     time.Time        `json:"created_at"`
	UpdatedAt     time.Time        `json:"updated_at"`
	CompletedAt   *time.Time       `json:"completed_at"`
	UndoneAt      *time.Time       `json:"undone_at"`
	RowsUndone    *int             `json:"rows_undone"`
}

func registerDebugImports(t *mcpserver.DebugTools, db *gorm.DB, transactions *service.TransactionService) {
	mcpserver.AddDebugTool(t, "offbook_imports", "Read the audit history, status, and saved extraction of a statement import into your account.",
		func(ctx context.Context, userID int64, in debugImportInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.AccountID <= 0 || in.JobID < 0 {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Provide your positive account ID and, if used, a positive job ID.")
			}
			jobs := db.WithContext(ctx).Model(&model.IngestionJob{}).
				Joins("JOIN accounts a ON a.id = ingestion_jobs.account_id AND a.user_id = ingestion_jobs.user_id").
				Where("ingestion_jobs.user_id = ? AND ingestion_jobs.account_id = ?", userID, in.AccountID)
			if in.JobID != 0 {
				jobs = jobs.Where("ingestion_jobs.id = ?", in.JobID)
			}
			switch in.View {
			case "history":
				rows, err := transactions.ListImportHistory(ctx, userID, in.AccountID)
				if errors.Is(err, service.ErrAccountNotFound) {
					err = mcpserver.DebugError("No account with that ID is available.")
				}
				return debugListPage(rows, in.debugPage), err
			case "jobs":
				return debugDatabasePage[debugImportJob](jobs, "ingestion_jobs.id DESC", in.debugPage)
			case "staged_rows":
				if in.JobID == 0 {
					return mcpserver.DebugResult{}, mcpserver.DebugError("Provide the import job ID for staged_rows.")
				}
				var blob struct{ Extraction json.RawMessage }
				err := jobs.Select("ingestion_jobs.extraction").Take(&blob).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					err = mcpserver.DebugError("No import job with that ID is available for that account.")
				}
				if err != nil {
					return mcpserver.DebugResult{}, err
				}
				if len(blob.Extraction) == 0 {
					return mcpserver.DebugResult{}, mcpserver.DebugError("No staged extraction was saved for this job.")
				}
				var saved struct {
					Rows             []ingestion.ParsedRow      `json:"rows"`
					Positions        []ingestion.ParsedPosition `json:"positions,omitempty"`
					ClosingBalance   *decimal.Decimal           `json:"closing_balance,omitempty"`
					ClosingBalanceAt *time.Time                 `json:"closing_balance_at,omitempty"`
					DocTotals        []string                   `json:"doc_totals,omitempty"`
				}
				if err := json.Unmarshal(blob.Extraction, &saved); err != nil {
					return mcpserver.DebugResult{}, err
				}
				page := debugListPage(saved.Rows, in.debugPage)
				return mcpserver.DebugResult{Total: page.Total, Data: struct {
					Rows             any                        `json:"rows"`
					Positions        []ingestion.ParsedPosition `json:"positions,omitempty"`
					ClosingBalance   *decimal.Decimal           `json:"closing_balance,omitempty"`
					ClosingBalanceAt *time.Time                 `json:"closing_balance_at,omitempty"`
					DocTotals        []string                   `json:"doc_totals,omitempty"`
				}{page.Data, saved.Positions, saved.ClosingBalance, saved.ClosingBalanceAt, saved.DocTotals}}, nil
			default:
				return mcpserver.DebugResult{}, mcpserver.DebugError("Choose one of the import views listed by this tool.")
			}
		})
}
