package router

import (
	"context"
	"errors"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

func registerCorrectionReceipt(t *mcpserver.DebugTools, svc *plaid.CorrectionReceipts) {
	if !t.IsUnified() {
		return
	}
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
