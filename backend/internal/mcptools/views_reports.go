package mcptools

import (
	"context"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

type periodInput struct {
	Period string `json:"period,omitempty" jsonschema:"current_month (the default), last_30d or ytd."`
}

type monthsInput struct {
	Months int           `json:"months,omitempty" jsonschema:"How many calendar months, up to 36."`
	To     mcpserver.Day `json:"to,omitzero" jsonschema:"A day in the last month. Today when left out."`
}

func (in monthsInput) count() int { return min(max(in.Months, 0), service.MaxDashboardTrendMonths) }

type merchantsInput struct {
	days
	Limit int `json:"limit,omitempty" jsonschema:"How many merchants, up to 50. The default is 10."`
}

func (in merchantsInput) count() int {
	if in.Limit <= 0 {
		return 10
	}
	return min(in.Limit, 50)
}

func (src Sources) reportViews() []View {
	return []View{
		view("reports.summary", "Net worth, income and spending of your own accounts.", func(ctx context.Context, userID int64, in periodInput) (Result, error) {
			return one(src.Dashboard.Summarize(ctx, userID, in.Period))
		}),
		view("reports.allocation", "Value by asset class.", func(ctx context.Context, userID int64, _ none) (Result, error) {
			return one(src.Dashboard.Allocation(ctx, userID))
		}),
		view("reports.net_worth", "Net worth at each month end.", func(ctx context.Context, userID int64, in struct {
			Months int `json:"months,omitempty" jsonschema:"How many months, up to 36."`
		}) (Result, error) {
			return one(src.Dashboard.NetWorth(ctx, userID, monthsInput{Months: in.Months}.count()))
		}),
		view("reports.cash_flow", "Income and spending by month.", func(ctx context.Context, userID int64, in monthsInput) (Result, error) {
			return one(src.Dashboard.CashFlowThrough(ctx, userID, day(in.To), in.count()))
		}),
		view("reports.spending", "Spending by category. This month when no days are given.", func(ctx context.Context, userID int64, in days) (Result, error) {
			from, until, err := in.period()
			if err != nil {
				return Result{}, err
			}
			return one(src.Dashboard.SpendByCategory(ctx, userID, from, until))
		}),
		view("reports.category_trend", "Spending by category and month.", func(ctx context.Context, userID int64, in monthsInput) (Result, error) {
			return one(src.Dashboard.CategoryTrendThrough(ctx, userID, day(in.To), in.count()))
		}),
		view("reports.merchants", "The merchants you spent most at. This month when no days are given.", func(ctx context.Context, userID int64, in merchantsInput) (Result, error) {
			from, until, err := in.period()
			if err != nil {
				return Result{}, err
			}
			return one(src.Dashboard.TopMerchants(ctx, userID, from, until, in.count()))
		}),
		view("reports.recurring", "Charges that repeat.", func(ctx context.Context, userID int64, _ none) (Result, error) {
			return one(src.Dashboard.Recurring(ctx, userID))
		}),
		view("reports.trades", "What you bought and sold. This month when no days are given.", func(ctx context.Context, userID int64, in days) (Result, error) {
			from, until, err := in.period()
			if err != nil {
				return Result{}, err
			}
			return one(src.Dashboard.Trades(ctx, userID, from, until))
		}),
	}
}

// householdOf finds the household the user belongs to now.
func (src Sources) householdOf(ctx context.Context, userID int64) (int64, error) {
	membership, err := src.Members.GetMembershipForUser(ctx, userID)
	if err == nil && membership.LeftAt != nil {
		err = repository.ErrNotFound
	}
	if err != nil {
		return 0, err
	}
	return membership.HouseholdID, nil
}

// shared defines a view of the user's household.
func shared[I, T any](src Sources, name, about string, read func(ctx context.Context, userID, householdID int64, in I) (T, error)) View {
	return view("household."+name, about, func(ctx context.Context, userID int64, in I) (Result, error) {
		householdID, err := src.householdOf(ctx, userID)
		if err != nil {
			return Result{}, err
		}
		return one(read(ctx, userID, householdID, in))
	})
}

func (src Sources) householdViews() []View {
	return []View{
		view("household", "Your household, its members and what each may do.", func(ctx context.Context, userID int64, _ none) (Result, error) {
			householdID, err := src.householdOf(ctx, userID)
			if err != nil {
				return Result{}, err
			}
			detail, err := src.Household.Get(ctx, userID, householdID)
			if err != nil {
				return Result{}, err
			}
			members, err := src.Household.ListMembers(ctx, userID, householdID, false)
			return one(map[string]any{"household": detail, "members": members}, err)
		}),
		view("account_shares", "Who can see one of your accounts.", func(ctx context.Context, userID int64, in accountID) (Result, error) {
			return one(src.Household.ListShares(ctx, userID, int64(in.AccountID)))
		}),
		shared(src, "accounts", "Accounts shared in the household, with balances.", func(ctx context.Context, _, id int64, _ none) (any, error) {
			return src.Shared.AccountSummaries(ctx, id)
		}),
		shared(src, "summary", "Shared net worth, income and spending.", func(ctx context.Context, _, id int64, in periodInput) (any, error) {
			return src.Shared.Dashboard(ctx, id, in.Period)
		}),
		shared(src, "allocation", "Shared value by asset class.", func(ctx context.Context, _, id int64, _ none) (any, error) {
			return src.Shared.Allocation(ctx, id)
		}),
		shared(src, "net_worth", "Shared net worth at each month end.", func(ctx context.Context, _, id int64, in struct {
			Months int `json:"months,omitempty" jsonschema:"How many months, up to 36."`
		}) (any, error) {
			return src.Shared.NetWorthTrend(ctx, id, monthsInput{Months: in.Months}.count())
		}),
		shared(src, "cash_flow", "Shared income and spending by month.", func(ctx context.Context, _, id int64, in monthsInput) (any, error) {
			return src.Shared.CashFlowThrough(ctx, id, day(in.To), in.count())
		}),
		shared(src, "spending", "Shared spending by category. This month when no days are given.", func(ctx context.Context, _, id int64, in days) (any, error) {
			from, until, err := in.period()
			if err != nil {
				return nil, err
			}
			return src.Shared.SpendByCategory(ctx, id, from, until)
		}),
		shared(src, "category_trend", "Shared spending by category and month.", func(ctx context.Context, _, id int64, in monthsInput) (any, error) {
			return src.Shared.CategoryTrendThrough(ctx, id, day(in.To), in.count())
		}),
		shared(src, "merchants", "The merchants the household spent most at. This month when no days are given.", func(ctx context.Context, _, id int64, in merchantsInput) (any, error) {
			from, until, err := in.period()
			if err != nil {
				return nil, err
			}
			return src.Shared.TopMerchants(ctx, id, from, until, in.count())
		}),
		shared(src, "budgets", "Shared budgets.", func(ctx context.Context, userID, id int64, _ none) (any, error) {
			return src.Household.ListSharedBudgets(ctx, userID, id)
		}),
		shared(src, "budgets.pace", "What shared budgets spent and have left.", func(ctx context.Context, _, id int64, in periodInput) (any, error) {
			return src.Shared.BudgetPace(ctx, id, in.Period)
		}),
		shared(src, "budgets.month", "All shared monthly budgets and total spending for one month.", func(ctx context.Context, _, id int64, in struct {
			On mcpserver.Day `json:"on,omitzero" jsonschema:"Any day in the month. Today when left out."`
		}) (any, error) {
			return src.Shared.BudgetSummaryOn(ctx, id, day(in.On))
		}),
		shared(src, "savings_goals", "Shared savings goals and progress.", func(ctx context.Context, _, id int64, _ none) (any, error) {
			return src.Shared.GoalProgress(ctx, id)
		}),
		shared(src, "savings_goals.contributions", "What members put into or took out of a shared goal.", func(ctx context.Context, userID, id int64, in goalID) (any, error) {
			return src.Household.SharedGoalContributions(ctx, userID, id, int64(in.GoalID))
		}),
	}
}
