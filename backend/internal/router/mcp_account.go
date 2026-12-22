package router

import (
	"context"
	"errors"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

func registerAccountActions(t *mcpserver.DebugTools, svc *service.AccountService) {
	accountResult := func(id int64, err error) (mcpserver.DebugResult, error) {
		if err != nil {
			return mcpserver.DebugResult{}, accountWriteError(err)
		}
		return mcpserver.DebugResult{Data: map[string]int64{"account_id": id}}, nil
	}

	mcpserver.AddWriteTool(t, "create_account", "Create a manual account with a display name and optional signed opening balance (USD by default). Check read_accounts before any retry.", false,
		func(ctx context.Context, userID int64, in struct {
			Name            string  `json:"name" jsonschema:"Account display label only. Keep private banking information in the web app."`
			InstitutionSlug string  `json:"institution_slug"`
			AccountType     string  `json:"account_type" jsonschema:"checking, savings, credit_card, loan, investment, crypto, cash or other."`
			Currency        string  `json:"currency,omitempty"`
			Balance         *string `json:"balance,omitempty"`
			LastFour        *string `json:"last_four,omitempty"`
			Active          *bool   `json:"is_active,omitempty"`
		}) (mcpserver.DebugResult, error) {
			req := service.CreateAccountInput{
				Name: in.Name, InstitutionSlug: in.InstitutionSlug, AccountType: in.AccountType,
				Currency: in.Currency, LastFour: in.LastFour, IsActive: in.Active,
			}
			if in.Balance != nil {
				v, err := ledgerInput(*in.Balance)
				if err != nil {
					return mcpserver.DebugResult{}, err
				}
				req.OpeningBalance = v
			}
			row, err := svc.Create(ctx, userID, req)
			if err != nil {
				return mcpserver.DebugResult{}, accountWriteError(err)
			}
			return accountResult(row.ID, nil)
		})

	mcpserver.AddWriteTool(t, "update_account", "Edit account details only. Use an empty last_four to clear the four-digit suffix. Check read_accounts after a lost response.", true,
		func(ctx context.Context, userID int64, in struct {
			AccountID       int64   `json:"account_id"`
			Name            *string `json:"name,omitempty"`
			InstitutionSlug *string `json:"institution_slug,omitempty"`
			AccountType     *string `json:"account_type,omitempty"`
			Currency        *string `json:"currency,omitempty"`
			LastFour        *string `json:"last_four,omitempty"`
			Active          *bool   `json:"is_active,omitempty"`
		}) (mcpserver.DebugResult, error) {
			if in.AccountID <= 0 {
				return mcpserver.DebugResult{}, badAccount
			}
			_, err := svc.Update(ctx, userID, in.AccountID, service.UpdateAccountInput{
				Name: in.Name, InstitutionSlug: in.InstitutionSlug, AccountType: in.AccountType,
				Currency: in.Currency, LastFour: in.LastFour, IsActive: in.Active,
			})
			return accountResult(in.AccountID, err)
		})

	mcpserver.AddWriteTool(t, "delete_account", "Soft-delete the specified account. Requires separate deletion approval.", true,
		func(ctx context.Context, userID int64, in struct {
			AccountID int64 `json:"account_id"`
		}) (mcpserver.DebugResult, error) {
			if in.AccountID <= 0 {
				return mcpserver.DebugResult{}, badAccount
			}
			return accountResult(in.AccountID, svc.SoftDelete(ctx, userID, in.AccountID))
		})

	mcpserver.AddWriteTool(t, "report_balance", "Record a signed manual balance as of YYYY-MM-DD (default today). The first report can establish the opening. Later differences need separate confirmation.", false,
		func(ctx context.Context, userID int64, in struct {
			AccountID int64  `json:"account_id"`
			Balance   string `json:"balance"`
			AsOf      string `json:"as_of,omitempty"`
		}) (mcpserver.DebugResult, error) {
			if in.AccountID <= 0 {
				return mcpserver.DebugResult{}, badAccount
			}
			amount, err := ledgerInput(in.Balance)
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			req := service.UpdateBalanceInput{Balance: amount}
			if in.AsOf != "" {
				day, err := time.Parse(time.DateOnly, in.AsOf)
				if err != nil {
					return mcpserver.DebugResult{}, mcpserver.DebugError("Provide an ISO calendar date.")
				}
				req.AsOf = &day
			}
			row, err := svc.UpdateBalance(ctx, userID, in.AccountID, req)
			if err != nil {
				return mcpserver.DebugResult{}, accountWriteError(err)
			}
			return mcpserver.DebugResult{Data: map[string]any{"account_id": in.AccountID, "recorded": row.Recorded}}, nil
		})

	mcpserver.AddWriteTool(t, "confirm_difference", "Copy asset_id, observation_id, current and difference from the latest can_confirm row of read_reconciliation. Posts an adjustment after rechecking the discrepancy.", false,
		func(ctx context.Context, userID int64, in struct {
			AccountID     int64  `json:"account_id"`
			AssetID       int64  `json:"asset_id"`
			ObservationID int64  `json:"observation_id"`
			Current       string `json:"current"`
			Difference    string `json:"difference"`
		}) (mcpserver.DebugResult, error) {
			if in.AccountID <= 0 || in.AssetID <= 0 || in.ObservationID <= 0 {
				return mcpserver.DebugResult{}, badAccount
			}
			current, err := ledgerInput(in.Current)
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			diff, err := ledgerInput(in.Difference)
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			row, err := svc.ConfirmDifference(ctx, userID, in.AccountID, service.DifferencePreview{
				AssetID: in.AssetID, ObservationID: in.ObservationID, Difference: &diff, Current: &current,
			})
			return mcpserver.DebugResult{Data: row}, accountWriteError(err)
		})
}

const badAccount = mcpserver.DebugError("Check the selected account and record IDs.")

func ledgerInput(text string) (decimal.Decimal, error) {
	amount, err := model.ParseLedgerAmount(text)
	if err != nil {
		return decimal.Zero, mcpserver.DebugError("Use plain decimal text with up to 12 integer and 18 fractional digits.")
	}
	return amount, nil
}

func accountWriteError(err error) error {
	switch {
	case errors.Is(err, service.ErrDifferenceChanged):
		return mcpserver.DebugError("Recheck the latest difference.")
	case errors.Is(err, service.ErrAccountNotFound):
		return mcpserver.DebugError("No account with that ID is available.")
	case errors.Is(err, service.ErrBalanceNeedsHoldings):
		return mcpserver.DebugError("An investment account's balance comes from its holdings.")
	case errors.Is(err, service.ErrBalanceAsOfInFuture):
		return mcpserver.DebugError("Choose a date no later than today.")
	case errors.Is(err, service.ErrEmptyInstitution), errors.Is(err, service.ErrEmptyName), errors.Is(err, service.ErrInvalidType),
		errors.Is(err, service.ErrInvalidCurrency), errors.Is(err, service.ErrInvalidLastFour):
		return mcpserver.DebugError("Check the account label, institution, type, currency and optional four-digit suffix.")
	}
	return err
}
