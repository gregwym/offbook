package router

import (
	"context"
	"errors"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

type debugPlaidArchiveInput struct {
	debugPage
	debugDateRange
	AccountID     int64  `json:"account_id" jsonschema:"Your Offbook account ID."`
	SourceID      int64  `json:"source_id,omitempty" jsonschema:"Read one saved original by the source ID returned from the list."`
	ProviderID    string `json:"plaid_transaction_id,omitempty" jsonschema:"Match the exact Plaid transaction ID across saved versions."`
	TransactionID int64  `json:"transaction_id,omitempty" jsonschema:"Filter by the linked Offbook transaction ID."`
	Unbooked      bool   `json:"unbooked_only,omitempty" jsonschema:"Only list originals not posted to your ledger."`
}

func registerDebugPlaidArchive(t *mcpserver.DebugTools, svc *plaid.SourceService) {
	if t.IsUnified() {
		mcpserver.AddDebugTool(t, "plaid_preview", "Preview changes and balances from stored Plaid sources for a date range without syncing or writing.",
			func(ctx context.Context, userID int64, in struct {
				AccountID       int64  `json:"account_id"`
				From            string `json:"from" jsonschema:"Inclusive date in YYYY-MM-DD."`
				To              string `json:"to" jsonschema:"Inclusive date in YYYY-MM-DD."`
				ArchivedHistory bool   `json:"archived_history,omitempty" jsonschema:"Check eligible retired bank history instead of replaying current records."`
			}) (mcpserver.DebugResult, error) {
				dates := debugDateRange{From: in.From, To: in.To}
				from, to, err := dates.parse()
				if err != nil || from == nil || to == nil || in.AccountID <= 0 {
					return mcpserver.DebugResult{}, mcpserver.DebugError("Provide your account ID and a valid date range.")
				}
				var data any
				if in.ArchivedHistory {
					data, err = svc.PreviewArchivedBankHistory(ctx, userID, in.AccountID, in.From, in.To)
				} else {
					data, err = svc.Preview(ctx, userID, in.AccountID, in.From, in.To)
				}
				if errors.Is(err, repository.ErrNotFound) {
					err = mcpserver.DebugError("No account with that ID is available.")
				}
				return mcpserver.DebugResult{Source: "plaid_saved_by_offbook_sync", Data: data}, err
			})
	}
	mcpserver.AddDebugTool(t, "offbook_plaid_archive",
		"Read your Plaid originals and changes saved during Offbook sync, their source timestamps, and linked ledger entries. Empty means Offbook did not save a matching original. This tool only reads saved records.",
		func(ctx context.Context, userID int64, in debugPlaidArchiveInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			if _, _, err := in.parse(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.AccountID <= 0 || in.SourceID < 0 || in.TransactionID < 0 {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Provide a positive account ID and positive IDs for any record filters.")
			}
			const source = "plaid_saved_by_offbook_sync"
			if in.SourceID != 0 {
				row, err := svc.DebugFind(ctx, userID, in.AccountID, in.SourceID)
				if errors.Is(err, repository.ErrNotFound) {
					err = mcpserver.DebugError("No saved original with that ID is available for this account.")
				}
				return mcpserver.DebugResult{Source: source, Data: row}, err
			}
			rows, total, err := svc.List(ctx, userID, in.AccountID, plaidsource.Filter{
				From: in.From, To: in.To, ProviderID: in.ProviderID, TransactionID: in.TransactionID, Unbooked: in.Unbooked, Limit: in.size(), Offset: in.Offset,
			})
			if errors.Is(err, repository.ErrNotFound) {
				err = mcpserver.DebugError("No account with that ID is available.")
			}
			for i := range rows {
				rows[i].FirstSeenAt = rows[i].FirstSeenAt.UTC()
				rows[i].LastSeenAt = rows[i].LastSeenAt.UTC()
			}
			return mcpserver.DebugResult{Source: source, Data: rows, Total: &total}, err
		})
}
