package router

import (
	"context"
	"errors"
	"math"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

type debugPlaidSourceInput struct {
	debugPage
	debugDateRange
	AccountID     int64  `json:"account_id" jsonschema:"Your Offbook account ID for a connected Plaid account."`
	View          string `json:"view" jsonschema:"Select holdings for the current snapshot, bank_transactions, or investment_transactions."`
	TransactionID string `json:"transaction_id,omitempty" jsonschema:"Filter by original Plaid ID. Supply dates unless Offbook already knows the transaction date."`
}

type refillOriginalsInput struct {
	AccountID int64  `json:"account_id" jsonschema:"Your connected bank or credit card account ID."`
	Preview   string `json:"preview,omitempty" jsonschema:"Omit for a preview. To apply, copy the matching preview digest after owner approval."`
}

func registerDebugPlaidSource(t *mcpserver.DebugTools, svc *plaid.Service) {
	mcpserver.AddWriteTool(t, "refill_plaid_originals",
		"Preview missing original descriptions and archived originals for existing entries in one account. Obtain owner approval before applying with the preview digest. Recheck after any interrupted call. Never books entries or advances synchronization.",
		false, func(ctx context.Context, userID int64, in refillOriginalsInput) (mcpserver.DebugResult, error) {
			out, err := svc.RefillOriginals(ctx, userID, in.AccountID, in.Preview)
			switch {
			case errors.Is(err, plaid.ErrRefillChanged):
				err = mcpserver.DebugError("The original records or matches changed. Run a new preview.")
			case errors.Is(err, plaid.ErrDebugSourceUnavailable):
				err = mcpserver.DebugError("An active, verified bank or card connection is required.")
			case errors.Is(err, plaid.ErrDebugSourceBusy):
				err = mcpserver.DebugError("Try again when this connection finishes syncing.")
			case errors.Is(err, plaid.ErrDebugSourceProduct):
				err = mcpserver.DebugError("Offbook could not verify existing Transactions access.")
			}
			return mcpserver.DebugResult{Data: out}, err
		})

	mcpserver.AddDebugTool(t, "offbook_plaid_source",
		"Read current Plaid responses for your connected account, where prior product use is verified. Returns original signs, exact decimal strings, nulls and available Offbook IDs. The holdings snapshot is current and transaction history reflects what Plaid returns now.",
		func(ctx context.Context, userID int64, in debugPlaidSourceInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.AccountID <= 0 || in.Offset > math.MaxInt32 {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Provide a positive account ID and an offset within Plaid's supported range.")
			}
			switch in.View {
			case "holdings":
				if in.From != "" || in.To != "" || in.TransactionID != "" || in.Offset != 0 || in.Limit != 0 {
					return mcpserver.DebugResult{}, mcpserver.DebugError("Holdings is one current snapshot. Omit dates, transaction ID, offset, and limit.")
				}
			case "bank_transactions", "investment_transactions":
			default:
				return mcpserver.DebugResult{}, mcpserver.DebugError("Choose holdings, bank_transactions, or investment_transactions.")
			}
			from, to, err := in.parse()
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			out, err := svc.ReadDebugSource(ctx, userID, plaid.DebugSourceQuery{
				AccountID: in.AccountID, View: in.View, From: from, To: to,
				Limit: int32(in.size()), Offset: int32(in.Offset), TransactionID: in.TransactionID,
			})
			switch {
			case errors.Is(err, plaid.ErrDebugSourceUnavailable):
				err = mcpserver.DebugError("No active Plaid connection is available for that account.")
			case errors.Is(err, plaid.ErrDebugSourceBusy):
				err = mcpserver.DebugError("Plaid sync is running for this connection. Try again after it finishes.")
			case errors.Is(err, plaid.ErrDebugSourceProduct):
				err = mcpserver.DebugError("Offbook cannot verify that this Plaid product was already in use for this connection.")
			case errors.Is(err, plaid.ErrDebugSourceMissingAccount):
				err = mcpserver.DebugError("Plaid did not return this account in the current holdings snapshot.")
			case errors.Is(err, plaid.ErrDebugSourceDates):
				err = mcpserver.DebugError("Provide both dates. Offbook does not have a date for that Plaid transaction ID.")
			}
			return mcpserver.DebugResult{Data: out, Source: "plaid_current", Total: out.Total}, err
		})
}
