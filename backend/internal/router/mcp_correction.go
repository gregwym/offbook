package router

import (
	"context"
	"errors"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

func registerCorrectionReads(t *mcpserver.DebugTools, svc *plaid.CorrectionReceipts) {
	if !t.IsUnified() {
		return
	}
	mcpserver.AddDebugTool(t, "correction_preview", "Preview selected offsets or withdrawals without writing. Compare ledger sums with any reported quantity at its own timestamp. A null unit price means valuation is unavailable.",
		func(ctx context.Context, userID int64, in struct {
			Items []plaid.CorrectionItem `json:"items"`
		}) (mcpserver.DebugResult, error) {
			plan, err := svc.Preview(ctx, userID, in.Items)
			switch {
			case errors.Is(err, plaid.ErrCorrectionSelection), errors.Is(err, repository.ErrNotFound):
				err = mcpserver.DebugError("Check the selected entries, their posted status and current source evidence.")
			case errors.Is(err, plaid.ErrCorrectionConflict):
				err = mcpserver.DebugError("A selected entry already has an offset. Check the existing receipt.")
			}
			return mcpserver.DebugResult{Data: plan}, err
		})
	mcpserver.AddDebugTool(t, "correction_receipt", "Read a historical correction and its reversal link by operation ID or receipt ID. A receipt does not verify the current ledger.",
		func(ctx context.Context, userID int64, in struct {
			ReceiptID   int64  `json:"receipt_id,omitempty"`
			OperationID string `json:"operation_id,omitempty" jsonschema:"Original operation ID to look up a lost response."`
		}) (mcpserver.DebugResult, error) {
			receipt, err := svc.Lookup(ctx, userID, in.OperationID, in.ReceiptID)
			switch {
			case errors.Is(err, plaid.ErrReceiptSelector):
				err = mcpserver.DebugError("Provide one operation ID or positive receipt ID.")
			case errors.Is(err, repository.ErrNotFound):
				err = mcpserver.DebugError("No matching correction receipt is available.")
			}
			return mcpserver.DebugResult{Data: receipt}, err
		})
}
