package router

import (
	"context"
	"errors"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

func registerCorrectionTools(t *mcpserver.DebugTools, svc *plaid.CorrectionReceipts) {
	if !t.IsUnified() {
		return
	}
	mcpserver.AddDebugTool(t, "correction_preview", "Preview selected items or supply undo_of alone to reverse one correction receipt. Compare ledger sums with any reported quantity at its own timestamp. A null unit price means valuation is unavailable.",
		func(ctx context.Context, userID int64, in struct {
			Items  []plaid.CorrectionItem `json:"items,omitempty"`
			UndoOf int64                  `json:"undo_of,omitempty"`
		}) (mcpserver.DebugResult, error) {
			plan, err := svc.Preview(ctx, userID, in.Items, in.UndoOf)
			var reason plaid.RecoveryRejection
			switch {
			case errors.As(err, &reason):
				err = mcpserver.DebugError(reason.Error())
			case errors.Is(err, plaid.ErrCorrectionSelection), errors.Is(err, repository.ErrNotFound):
				err = mcpserver.DebugError("Check the selected entries, their posted status and current source evidence.")
			case errors.Is(err, plaid.ErrCorrectionConflict):
				err = mcpserver.DebugError("Check the existing receipt and current ledger before proceeding.")
			}
			return mcpserver.DebugResult{Data: plan}, err
		})
	mcpserver.AddDebugTool(t, "correction_receipt", "Read a historical correction and its reversal link by operation ID or receipt ID. For an active opening correction, offset or bank recovery, needs_review means the current entries or source could not be verified.",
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
	result := func(receipt plaid.CorrectionReceipt, err error) (mcpserver.DebugResult, error) {
		switch {
		case errors.Is(err, plaid.ErrReceiptSelector):
			err = mcpserver.DebugError("Provide a unique operation ID.")
		case errors.Is(err, plaid.ErrCorrectionSelection), errors.Is(err, plaid.ErrArchiveHistoryChanged), errors.Is(err, plaid.ErrCorrectionConflict), errors.Is(err, repository.ErrNotFound):
			err = mcpserver.DebugError("Check the operation receipt and obtain a current preview before submitting another correction.")
		}
		return mcpserver.DebugResult{Data: receipt}, err
	}
	mcpserver.AddCorrectionTool(t, "apply_correction", "Add opposite adjustments for posted flows, leaving originals intact. Copy the digest and lines from read_correction_preview (offset items only). Require owner approval before writing.", false,
		func(ctx context.Context, userID int64, in plaid.CorrectionOrder) (mcpserver.DebugResult, error) {
			return result(svc.ApplyCorrection(ctx, userID, in, 0))
		})
	mcpserver.AddCorrectionTool(t, "recover_bank_entries", "Post only selected missing bank entries. Each confirmed_new_link_id also changes that retired decision to a match with the new entry. Copy the digest and lines from read_correction_preview (recover_source items only). Require separate owner approval before writing.", false,
		func(ctx context.Context, userID int64, in plaid.CorrectionOrder) (mcpserver.DebugResult, error) {
			return result(svc.RecoverBankEntries(ctx, userID, in))
		})
	mcpserver.AddCorrectionTool(t, "revise_opening", "Correct existing bank openings using confirmed first-period amounts and dates. Use only revise_opening preview lines and digest. Require owner approval before writing.", true,
		func(ctx context.Context, userID int64, in plaid.CorrectionOrder) (mcpserver.DebugResult, error) {
			return result(svc.ReviseOpening(ctx, userID, in))
		})
	mcpserver.AddCorrectionTool(t, "withdraw_opening", "Remove erroneous bank openings only for confirmed zero openings. Use only withdraw_opening preview lines and digest. Require separate deletion approval before writing.", true,
		func(ctx context.Context, userID int64, in plaid.CorrectionOrder) (mcpserver.DebugResult, error) {
			return result(svc.WithdrawOpening(ctx, userID, in))
		})
	mcpserver.AddCorrectionTool(t, "withdraw_adjustments", "Remove selected system adjustments. Copy the digest and lines from read_correction_preview (withdraw_adjustment items only). Require separate owner approval before writing.", true,
		func(ctx context.Context, userID int64, in plaid.CorrectionOrder) (mcpserver.DebugResult, error) {
			return result(svc.WithdrawAdjustments(ctx, userID, in))
		})
	mcpserver.AddCorrectionTool(t, "undo_correction", "Reverse one receipt in full, restoring any resolved confirmed-new decisions and removing unchanged offsets or recovered bank entries, restoring withdrawn adjustments or reversing opening changes. Copy undo_of, digest and lines from read_correction_preview. Require separate owner approval before writing.", true,
		func(ctx context.Context, userID int64, in struct {
			plaid.CorrectionOrder
			UndoOf int64 `json:"undo_of"`
		}) (mcpserver.DebugResult, error) {
			if in.UndoOf <= 0 {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Provide a positive receipt ID.")
			}
			return result(svc.ApplyCorrection(ctx, userID, in.CorrectionOrder, in.UndoOf))
		})
}
