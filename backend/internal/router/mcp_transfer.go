package router

import (
	"context"
	"errors"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/service"
)

func transferResult(data any, err error) (mcpserver.DebugResult, error) {
	if errors.Is(err, service.ErrTransactionNotFound) {
		err = mcpserver.DebugError("Check the selected transactions and their current links.")
	}
	return mcpserver.DebugResult{Data: data}, err
}

func registerTransferActions(t *mcpserver.DebugTools, svc *service.TransferMatchingService) {
	const invalid = mcpserver.DebugError("Use positive transaction IDs.")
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
