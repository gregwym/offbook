package router

import (
	"context"
	"errors"
	"time"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

func transactionDay(value *string) (*time.Time, error) {
	if value == nil {
		return nil, nil
	}
	day, err := time.Parse(time.DateOnly, *value)
	if err != nil || day.IsZero() {
		return nil, mcpserver.DebugError("Use a calendar date in YYYY-MM-DD format.")
	}
	return &day, nil
}

func transactionResult(data any, err error) (mcpserver.DebugResult, error) {
	switch {
	case errors.Is(err, service.ErrTransactionNotFound):
		err = mcpserver.DebugError("Select an available unpaired flow from read_transactions.")
	case errors.Is(err, service.ErrSplitAmountLocked), errors.Is(err, service.ErrInvalidSplits):
		err = mcpserver.DebugError("Use same-sign splits totaling the transaction, or clear splits before changing its amount.")
	case errors.Is(err, service.ErrInvalidCategory), errors.Is(err, service.ErrInvalidTags), errors.Is(err, service.ErrInvalidAmount):
		err = mcpserver.DebugError("Check the category, tags and nonzero amount.")
	case errors.Is(err, service.ErrInvalidBulkEdit), errors.Is(err, service.ErrInvalidReviewBatch):
		err = mcpserver.DebugError("Check the selection and specify one change.")
	}
	return mcpserver.DebugResult{Data: data}, accountWriteError(err)
}

func registerTransactionActions(t *mcpserver.DebugTools, svc *service.TransactionService) {
	result := func(id int64, err error) (mcpserver.DebugResult, error) {
		return transactionResult(map[string]int64{"transaction_id": id}, err)
	}

	mcpserver.AddWriteTool(t, "create_transaction", "Record a manual flow in the account currency. Use signed decimal text and YYYY-MM-DD. Check read_transactions before any retry.", false,
		func(ctx context.Context, userID int64, in struct {
			AccountID       int64   `json:"account_id"`
			Amount          string  `json:"amount"`
			TransactionDate string  `json:"transaction_date"`
			PostedDate      *string `json:"posted_date,omitempty"`
			CategoryID      *int64  `json:"category_id,omitempty"`
			MerchantName    *string `json:"merchant_name,omitempty"`
			Description     *string `json:"description,omitempty"`
			Notes           *string `json:"notes,omitempty"`
		}) (mcpserver.DebugResult, error) {
			if in.AccountID <= 0 {
				return result(0, badAccount)
			}
			amount, err := ledgerInput(in.Amount)
			if err != nil {
				return result(0, err)
			}
			date, err := transactionDay(&in.TransactionDate)
			if err != nil {
				return result(0, err)
			}
			posted, err := transactionDay(in.PostedDate)
			if err != nil {
				return result(0, err)
			}
			row, err := svc.Create(ctx, userID, service.CreateTransactionInput{
				AccountID: in.AccountID, Amount: amount, TransactionDate: *date, PostedDate: posted,
				CategoryID: in.CategoryID, MerchantName: in.MerchantName, Description: in.Description, Notes: in.Notes,
			})
			if err != nil {
				return result(0, err)
			}
			return result(row.ID, nil)
		})

	mcpserver.AddWriteTool(t, "edit_transaction", "Edit an unpaired flow's labels, notes or visibility. Empty tags clear them. Omit fields to preserve them.", true,
		func(ctx context.Context, userID int64, in struct {
			TransactionID int64     `json:"transaction_id"`
			CategoryID    *int64    `json:"category_id,omitempty"`
			ClearCategory bool      `json:"clear_category,omitempty"`
			MerchantName  *string   `json:"merchant_name,omitempty"`
			Description   *string   `json:"description,omitempty"`
			Notes         *string   `json:"notes,omitempty"`
			Tags          *[]string `json:"tags,omitempty"`
			Hidden        *bool     `json:"hidden,omitempty"`
		}) (mcpserver.DebugResult, error) {
			if in.ClearCategory && in.CategoryID != nil {
				return result(0, mcpserver.DebugError("Set or clear the category, not both."))
			}
			if !in.ClearCategory && in.CategoryID == nil && in.MerchantName == nil && in.Description == nil && in.Notes == nil && in.Tags == nil && in.Hidden == nil {
				return result(0, mcpserver.DebugError("Specify a change."))
			}
			return result(in.TransactionID, svc.UpdateFlow(ctx, userID, in.TransactionID, service.UpdateTransactionInput{
				CategoryID: in.CategoryID, ClearCategory: in.ClearCategory, MerchantName: in.MerchantName, Description: in.Description,
				Notes: in.Notes, Tags: in.Tags, Hidden: in.Hidden,
			}))
		})

	mcpserver.AddWriteTool(t, "revise_transaction", "Revise the signed amount or dates of an unpaired flow. A later sync can replace bank values.", true,
		func(ctx context.Context, userID int64, in struct {
			TransactionID   int64   `json:"transaction_id"`
			Amount          *string `json:"amount,omitempty"`
			TransactionDate *string `json:"transaction_date,omitempty"`
			PostedDate      *string `json:"posted_date,omitempty" jsonschema:"Use an empty string to clear."`
		}) (mcpserver.DebugResult, error) {
			if in.Amount == nil && in.TransactionDate == nil && in.PostedDate == nil {
				return result(0, mcpserver.DebugError("Specify an amount or date."))
			}
			var patch service.UpdateTransactionInput
			if in.Amount != nil {
				amount, err := ledgerInput(*in.Amount)
				if err != nil {
					return result(0, err)
				}
				patch.Amount = &amount
			}
			var err error
			patch.TransactionDate, err = transactionDay(in.TransactionDate)
			if err != nil {
				return result(0, err)
			}
			if in.PostedDate != nil && *in.PostedDate == "" {
				patch.PostedDate = &time.Time{}
			} else {
				patch.PostedDate, err = transactionDay(in.PostedDate)
				if err != nil {
					return result(0, err)
				}
			}
			return result(in.TransactionID, svc.UpdateFlow(ctx, userID, in.TransactionID, patch))
		})

	mcpserver.AddWriteTool(t, "delete_transaction", "Soft-delete one unpaired flow after separate confirmation. A bank can resend a deleted flow.", true,
		func(ctx context.Context, userID int64, in struct {
			TransactionID int64 `json:"transaction_id"`
		}) (mcpserver.DebugResult, error) {
			return result(in.TransactionID, svc.DeleteFlow(ctx, userID, in.TransactionID))
		})

	mcpserver.AddWriteTool(t, "split_transaction", "Replace the category splits of one unpaired flow. Use signed decimal text. An empty array clears all splits.", true,
		func(ctx context.Context, userID int64, in struct {
			TransactionID int64 `json:"transaction_id"`
			Splits        []struct {
				Amount     string  `json:"amount"`
				CategoryID *int64  `json:"category_id,omitempty"`
				Note       *string `json:"note,omitempty"`
			} `json:"splits"`
		}) (mcpserver.DebugResult, error) {
			if in.Splits == nil {
				return result(0, mcpserver.DebugError("Supply a splits array."))
			}
			lines := make([]service.SplitInput, len(in.Splits))
			for i, line := range in.Splits {
				amount, err := ledgerInput(line.Amount)
				if err != nil {
					return result(0, err)
				}
				lines[i] = service.SplitInput{Amount: amount, CategoryID: line.CategoryID, Note: line.Note}
			}
			return result(in.TransactionID, svc.SplitFlow(ctx, userID, in.TransactionID, lines))
		})

	mcpserver.AddWriteTool(t, "review_transactions", "Set or clear the review mark on selected transactions. Returns the number of matching rows.", true,
		func(ctx context.Context, userID int64, in struct {
			IDs      []int64 `json:"ids"`
			Reviewed bool    `json:"reviewed"`
		}) (mcpserver.DebugResult, error) {
			count, err := svc.SetReviewed(ctx, userID, in.IDs, in.Reviewed)
			return transactionResult(map[string]int64{"updated": count}, err)
		})

	mcpserver.AddWriteTool(t, "bulk_edit_transactions", "Set or clear a category, or change visibility for selected flows. Keep the returned undo list.", true,
		func(ctx context.Context, userID int64, in struct {
			IDs           []int64 `json:"ids"`
			CategoryID    *int64  `json:"category_id,omitempty"`
			ClearCategory bool    `json:"clear_category,omitempty"`
			Hidden        *bool   `json:"hidden,omitempty"`
		}) (mcpserver.DebugResult, error) {
			return transactionResult(svc.BulkEdit(ctx, userID, in.IDs, service.BulkEditInput{
				CategoryID: in.CategoryID, ClearCategory: in.ClearCategory, Hidden: in.Hidden,
			}))
		})

	mcpserver.AddWriteTool(t, "undo_bulk_edit", "Restore a bulk edit using its exact undo list. Later edits are skipped.", true,
		func(ctx context.Context, userID int64, in struct {
			Undo []repository.BulkEditPrior `json:"undo"`
		}) (mcpserver.DebugResult, error) {
			count, err := svc.BulkUndo(ctx, userID, in.Undo)
			return transactionResult(map[string]int{"restored": count}, err)
		})
}
