package router

import (
	"context"
	"errors"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

type debugAccountInput struct {
	AccountID   int64  `json:"account_id,omitempty" jsonschema:"Offbook account ID. Omit to list your accounts."`
	AccountType string `json:"account_type,omitempty" jsonschema:"Filter the list by account type."`
	Institution string `json:"institution,omitempty" jsonschema:"Filter the list by institution slug."`
	Active      *bool  `json:"active,omitempty" jsonschema:"Filter the list by active or inactive accounts."`
	Limit       int    `json:"limit,omitempty" jsonschema:"Page size (default 50, maximum 200)."`
	Offset      int    `json:"offset,omitempty" jsonschema:"Number of list results to skip."`
}

func registerDebugAccounts(t *mcpserver.DebugTools, accounts *service.AccountService) {
	registerAccountActions(t, accounts)
	mcpserver.AddDebugTool(t, "offbook_accounts",
		"List your Offbook accounts, or read one account with current balances, positions where available, and balance and sync provenance.",
		func(ctx context.Context, userID int64, in debugAccountInput) (mcpserver.DebugResult, error) {
			if in.AccountID < 0 || in.Offset < 0 || in.Limit < 0 {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Account ID, offset and limit cannot be negative.")
			}
			if in.AccountID != 0 {
				account, err := accounts.GetResponse(ctx, userID, in.AccountID)
				if errors.Is(err, service.ErrAccountNotFound) {
					err = mcpserver.DebugError("No account with that ID is available.")
				}
				return mcpserver.DebugResult{Data: account}, err
			}
			rows, total, err := accounts.ListResponse(ctx, userID, repository.AccountFilter{
				AccountType: in.AccountType, InstitutionSlug: in.Institution, IsActive: in.Active,
				Limit: in.Limit, Offset: in.Offset,
			})
			return mcpserver.DebugResult{Data: rows, Total: &total}, err
		})
}
