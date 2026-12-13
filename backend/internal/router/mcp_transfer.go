package router

import (
	"context"
	"errors"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/service"
)

type transferPairInput struct {
	A int64 `json:"transaction_id_a"`
	B int64 `json:"transaction_id_b"`
}

func transferResult(data any, err error) (mcpserver.DebugResult, error) {
	switch {
	case errors.Is(err, service.ErrTransactionNotFound):
		err = mcpserver.DebugError("Check the selected transactions and their current links.")
	case errors.Is(err, service.ErrTransferSameAccount), errors.Is(err, service.ErrTransferNotFlow),
		errors.Is(err, service.ErrTransferAlreadyLinked), errors.Is(err, service.ErrTransferAmountMismatch):
		err = mcpserver.DebugError("Choose two unpaired flows across accounts with opposite amounts of the same asset.")
	}
	return mcpserver.DebugResult{Data: data}, err
}

func registerTransferActions(t *mcpserver.DebugTools, svc *service.TransferMatchingService) {
	const invalid = mcpserver.DebugError("Use positive transaction IDs.")
	mcpserver.AddWriteTool(t, "confirm_transfer", "Link two flows as a transfer. Check read_history with view transfer_candidates first. A confirmed pair is excluded from spending.", true,
		func(ctx context.Context, userID int64, in transferPairInput) (mcpserver.DebugResult, error) {
			if in.A <= 0 || in.B <= 0 {
				return mcpserver.DebugResult{}, invalid
			}
			_, _, err := svc.Confirm(ctx, userID, in.A, in.B)
			return transferResult(in, err)
		})
	mcpserver.AddWriteTool(t, "dismiss_transfer", "Mark a proposed pair as unrelated so it stops being suggested. This does not unlink a confirmed transfer.", true,
		func(ctx context.Context, userID int64, in transferPairInput) (mcpserver.DebugResult, error) {
			if in.A <= 0 || in.B <= 0 {
				return mcpserver.DebugResult{}, invalid
			}
			return transferResult(in, svc.Dismiss(ctx, userID, in.A, in.B))
		})
	mcpserver.AddWriteTool(t, "unlink_transfer", "Clear the selected transfer link and any reciprocal link. Check the partner in read_transactions before unlinking.", true,
		func(ctx context.Context, userID int64, in struct {
			ID int64 `json:"transaction_id"`
		}) (mcpserver.DebugResult, error) {
			if in.ID <= 0 {
				return mcpserver.DebugResult{}, invalid
			}
			return transferResult(in, svc.Unlink(ctx, userID, in.ID))
		})
}
