package router

import (
	"context"
	"errors"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

type debugBalanceAtInput struct {
	AccountID int64  `json:"account_id" jsonschema:"Your Offbook account ID."`
	On        string `json:"on" jsonschema:"Reconstruct positions and value at the end of this YYYY-MM-DD date."`
}

type debugHistoricalPosition struct {
	AssetID  int64            `json:"asset_id"`
	Quantity decimal.Decimal  `json:"quantity"`
	Value    *decimal.Decimal `json:"value"`
}

type debugBalanceAt struct {
	AccountID      int64                     `json:"account_id"`
	Currency       string                    `json:"currency"`
	AsOf           string                    `json:"as_of"`
	Balance        *decimal.Decimal          `json:"balance"`
	PricesComplete bool                      `json:"prices_complete"`
	Positions      []debugHistoricalPosition `json:"positions"`
}

func registerDebugBalanceAt(t *mcpserver.DebugTools, accounts *service.AccountService, ledger repository.HouseholdAggregatorRepository,
	transactions *service.TransactionService, values *valuation.Service) {
	mcpserver.AddDebugTool(t, "offbook_balance_at",
		"Reconstruct your account's holdings and balance at the end of a past date using saved ledger entries and historical prices. A null balance means Offbook has no ledger history for that date.",
		func(ctx context.Context, userID int64, in debugBalanceAtInput) (mcpserver.DebugResult, error) {
			day, err := time.Parse(time.DateOnly, in.On)
			if in.AccountID <= 0 || err != nil {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Provide a positive account ID and a date in YYYY-MM-DD format.")
			}
			if day.Format(time.DateOnly) >= time.Now().UTC().Format(time.DateOnly) {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Choose a past date. Use offbook_accounts for the current balance.")
			}
			account, err := accounts.Get(ctx, userID, in.AccountID)
			if errors.Is(err, service.ErrAccountNotFound) {
				err = mcpserver.DebugError("No account with that ID is available.")
			}
			if err != nil {
				return mcpserver.DebugResult{}, err
			}

			asOf := day.AddDate(0, 0, 1).Add(-time.Microsecond)
			positions, err := ledger.FoldByAccountSetAsOf(ctx, []int64{account.ID}, asOf)
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			rows := make([]debugHistoricalPosition, 0, len(positions))
			result := debugBalanceAt{AccountID: account.ID, Currency: account.Currency, AsOf: in.On, Positions: rows}
			if len(positions) == 0 {
				// An empty fold can belong to an account that had no history
				// yet or to a known account whose positions netted to zero.
				_, n, err := transactions.List(ctx, userID, repository.TransactionFilter{AccountID: &account.ID, To: &day, Limit: 1})
				if err != nil {
					return mcpserver.DebugResult{}, err
				}
				if n != 0 {
					zero := decimal.Zero
					result.Balance, result.PricesComplete = &zero, true
				}
			} else {
				value, each, err := values.ValuePositionsWithDetails(ctx, positions, asOf, account.PrimaryQuoteAssetID)
				if err != nil {
					return mcpserver.DebugResult{}, err
				}
				for i, p := range positions {
					row := debugHistoricalPosition{AssetID: p.AssetID, Quantity: p.Quantity}
					if each[i] != nil {
						row.Value = &each[i].Value
					}
					result.Positions = append(result.Positions, row)
				}
				result.Balance, result.PricesComplete = &value.Value, value.Complete()
			}
			return mcpserver.DebugResult{Source: "offbook_ledger_reconstruction", Data: result}, nil
		})
}
