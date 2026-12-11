package router

import (
	"context"
	"errors"
	"time"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

type mcpReports struct {
	dashboard *service.DashboardService
	budgets   *service.BudgetService
	accounts  *service.AccountService
	household *household.Aggregator
	positions repository.DashboardRepository
	users     repository.UserRepository
	assets    repository.AssetRepository
	valuation *valuation.Service
}

type overviewReport struct {
	Book             string    `json:"book"`
	Currency         string    `json:"currency"`
	From             time.Time `json:"from"`
	To               time.Time `json:"to_exclusive"`
	AsOf             time.Time `json:"as_of"`
	NetWorth         string    `json:"net_worth"`
	NetWorthComplete bool      `json:"net_worth_complete"`
	MissingPrices    []string  `json:"missing_prices"`
	Income           string    `json:"income"`
	Spending         string    `json:"spending"`
	FlowComplete     bool      `json:"flow_complete"`
	Accounts         int64     `json:"account_count"`
}

func (r mcpReports) Overview(ctx context.Context, l mcpserver.Ledger) (*overviewReport, error) {
	out := &overviewReport{Book: model.ScopePersonal, AsOf: time.Now().UTC(), MissingPrices: []string{}}
	if l.IsHousehold() {
		s, err := r.household.Dashboard(ctx, l.HouseholdID, household.PeriodCurrentMonth)
		if err != nil {
			return nil, err
		}
		out.Book = model.ScopeHousehold
		out.From, out.To = s.Period.From, s.Period.To
		out.Currency, out.NetWorth, out.NetWorthComplete = s.NetWorthCurrency, s.NetWorth, s.NetWorthComplete
		out.Income, out.Spending, out.FlowComplete, out.Accounts = s.Income, s.Spending, s.FlowComplete, int64(s.AccountCount)
		for _, asset := range s.NetWorthUnpriced {
			out.MissingPrices = append(out.MissingPrices, asset.Symbol)
		}
		return out, nil
	}
	s, err := r.dashboard.Summarize(ctx, l.UserID, service.PeriodCurrentMonth)
	if err != nil {
		return nil, err
	}
	out.From, out.To = s.Period.From, s.Period.To
	out.Currency, out.NetWorth, out.NetWorthComplete = s.NetWorthCurrency, s.NetWorth, s.NetWorthComplete
	out.Income, out.Spending, out.FlowComplete, out.Accounts = s.Income, s.Spending, s.FlowComplete, s.AccountCount
	for _, asset := range s.NetWorthUnpriced {
		out.MissingPrices = append(out.MissingPrices, asset.Symbol)
	}
	return out, nil
}

type budgetReport struct {
	Month          string `json:"month"`
	Currency       string `json:"currency"`
	BudgetCount    int    `json:"budget_count"`
	Budgeted       string `json:"budgeted"`
	Carryover      string `json:"carryover"`
	SpentInBudgets string `json:"spent_in_budgets"`
	Remaining      string `json:"remaining"`
	TotalSpending  string `json:"total_spending"`
	Complete       bool   `json:"spending_complete"`
}

func (r mcpReports) Budgets(ctx context.Context, l mcpserver.Ledger, month string) (*budgetReport, error) {
	now := time.Now().UTC()
	on := now
	if month != "" && month != now.Format("2006-01") {
		start, err := time.Parse("2006-01", month)
		if err != nil {
			return nil, err
		}
		if start.After(now) {
			return nil, service.ErrBudgetDateInFuture
		}
		on = start.AddDate(0, 1, -1)
	}
	if l.IsHousehold() {
		b, err := r.household.BudgetSummaryOn(ctx, l.HouseholdID, on)
		if err != nil {
			return nil, err
		}
		return &budgetReport{Month: b.Month, Currency: b.Currency, BudgetCount: b.BudgetCount, Budgeted: b.Budgeted, Carryover: b.Carryover, SpentInBudgets: b.SpentInBudgets, Remaining: b.Remaining, TotalSpending: b.TotalSpending, Complete: b.SpendingComplete}, nil
	}
	b, err := r.budgets.MonthSummary(ctx, l.UserID, on)
	if err != nil {
		return nil, err
	}
	return &budgetReport{Month: b.Month, Currency: b.Currency, BudgetCount: b.BudgetCount, Budgeted: b.Budgeted.String(), Carryover: b.Carryover.String(), SpentInBudgets: b.SpentInBudgets.String(), Remaining: b.Remaining.String(), TotalSpending: b.TotalSpending.String(), Complete: b.SpendingComplete}, nil
}

type holding struct {
	Kind     string  `json:"kind"`
	Symbol   string  `json:"symbol,omitempty"`
	Quantity string  `json:"quantity,omitempty"`
	Value    *string `json:"value"`
	Complete bool    `json:"complete"`
}
type holdingsReport struct {
	Currency string    `json:"currency"`
	AsOf     time.Time `json:"as_of"`
	Rows     []holding `json:"holdings"`
}

func (r mcpReports) Holdings(ctx context.Context, l mcpserver.Ledger) (*holdingsReport, error) {
	out := &holdingsReport{Rows: []holding{}, AsOf: time.Now().UTC()}
	if l.IsHousehold() {
		rows, quote, err := r.household.AllocationWithCurrency(ctx, l.HouseholdID)
		if err != nil {
			return nil, err
		}
		out.Currency = quote
		for _, row := range rows {
			out.Rows = append(out.Rows, holding{Kind: row.Kind, Value: &row.Value, Complete: row.Complete})
		}
		return out, nil
	}
	user, err := r.users.GetByID(ctx, l.UserID)
	if err != nil {
		return nil, err
	}
	quote, err := r.assets.GetByID(ctx, user.PrimaryCurrencyAssetID)
	if err != nil {
		return nil, err
	}
	out.Currency = quote.Symbol
	positions, err := r.positions.ListPositionsForAllocation(ctx, l.UserID)
	if err != nil {
		return nil, err
	}
	for _, p := range positions {
		asset, err := r.assets.GetByID(ctx, p.AssetID)
		if err != nil {
			return nil, err
		}
		val, err := r.valuation.Value(ctx, model.Position{AssetID: p.AssetID, Quantity: p.Quantity}, out.AsOf, quote.ID)
		row := holding{Kind: p.Kind, Symbol: asset.Symbol, Quantity: p.Quantity.String()}
		switch {
		case err == nil:
			value := val.String()
			row.Value, row.Complete = &value, true
		case !errors.Is(err, valuation.ErrStalePrice):
			return nil, err
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

type accountHealth struct {
	Name             string  `json:"name"`
	Currency         string  `json:"currency"`
	BalanceComplete  bool    `json:"balance_complete"`
	LastObservedOn   *string `json:"last_observed_on"`
	HoldingsPending  bool    `json:"holdings_pending,omitempty"`
	SyncStatus       *string `json:"sync_status,omitempty"`
	NeedsAttention   *bool   `json:"needs_attention,omitempty"`
	AdjustmentAmount *string `json:"adjustment_amount,omitempty"`
}
type healthReport struct {
	AsOf               time.Time       `json:"as_of"`
	AccountCount       int             `json:"account_count"`
	PartialBalances    int             `json:"partial_balances"`
	SharedWithoutCheck *int            `json:"shared_without_balance_check,omitempty"`
	OldestSharedCheck  *string         `json:"oldest_shared_balance_check,omitempty"`
	Accounts           []accountHealth `json:"personal_accounts,omitempty"`
}

func (r mcpReports) DataHealth(ctx context.Context, l mcpserver.Ledger) (*healthReport, error) {
	out := &healthReport{AsOf: time.Now().UTC(), Accounts: []accountHealth{}}
	if l.IsHousehold() {
		rows, err := r.household.AccountSummaries(ctx, l.HouseholdID)
		if err != nil {
			return nil, err
		}
		out.AccountCount = len(rows)
		unchecked := 0
		for _, row := range rows {
			if !row.Complete {
				out.PartialBalances++
			}
			if row.BalanceCheckedOn == nil {
				unchecked++
			} else if out.OldestSharedCheck == nil || *row.BalanceCheckedOn < *out.OldestSharedCheck {
				out.OldestSharedCheck = row.BalanceCheckedOn
			}
		}
		out.SharedWithoutCheck = &unchecked
		return out, nil
	}
	for offset := 0; ; {
		rows, total, err := r.accounts.ListResponse(ctx, l.UserID, repository.AccountFilter{Offset: offset})
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			a := accountHealth{Name: row.Name, Currency: row.Currency, BalanceComplete: row.BalanceComplete, SyncStatus: row.LastSyncStatus, NeedsAttention: &row.NeedsAttention, HoldingsPending: row.HoldingsPending}
			if row.LastObservedAt != nil {
				day := row.LastObservedAt.UTC().Format(time.DateOnly)
				a.LastObservedOn = &day
			}
			if row.AttentionAmount != nil {
				amount := row.AttentionAmount.String()
				a.AdjustmentAmount = &amount
			}
			out.Accounts = append(out.Accounts, a)
			out.AccountCount++
			if !a.BalanceComplete {
				out.PartialBalances++
			}
		}
		offset += len(rows)
		if len(rows) == 0 || int64(offset) >= total {
			return out, nil
		}
	}
}
