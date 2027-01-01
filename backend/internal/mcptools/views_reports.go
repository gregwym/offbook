package mcptools

import (
	"context"
	"math"
	"time"

	"github.com/gregwym/offbook/backend/internal/mcpscope"
	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

type periodInput struct {
	scope
	Period string `json:"period,omitempty" jsonschema:"current_month (the default), last_30d or ytd."`
}

type monthsInput struct {
	scope
	Months int           `json:"months,omitempty" jsonschema:"How many calendar months, up to 36."`
	To     mcpserver.Day `json:"to,omitzero" jsonschema:"A day in the last month. Today when left out."`
}

func (in monthsInput) count() int { return min(max(in.Months, 0), service.MaxDashboardTrendMonths) }

// cashFlowMonth is one month of reports.cash_flow. Month is its first day.
type cashFlowMonth struct {
	Complete      bool                   `json:"complete"`
	Month         string                 `json:"month"`
	Inflow        string                 `json:"inflow"`
	Outflow       string                 `json:"outflow"`
	OtherOutflows []service.OtherOutflow `json:"other_outflows"`
	Net           string                 `json:"net"`
}

type scopedDays struct {
	scope
	days
}

type merchantsInput struct {
	scopedDays
	Limit int `json:"limit,omitempty" jsonschema:"How many merchants, up to 50. The default is 10."`
}

func (in merchantsInput) count() int {
	if in.Limit <= 0 {
		return 10
	}
	return min(in.Limit, 50)
}

// scope picks the book a report or plan is about.
type scope struct {
	Shared bool `json:"shared,omitempty" jsonschema:"What your household shares instead of your own."`
}

func (src Sources) book(ctx context.Context, userID int64, in scope) (repository.Book, error) {
	if in.Shared {
		return src.Household.Book(ctx, userID)
	}
	return repository.PersonalBook(userID), nil
}

type scoped interface{ pick() scope }

func (s scope) pick() scope { return s }

// report defines a view of one book. The household book is shared:true.
func report[I scoped, T any](src Sources, name, about, category string, read func(ctx context.Context, book repository.Book, in I) (T, error)) View {
	return sharedView(name, about, category, func(ctx context.Context, userID int64, in I) (Result, error) {
		book, err := src.book(ctx, userID, in.pick())
		if err != nil {
			return Result{}, err
		}
		return one(read(ctx, book, in))
	})
}

func (src Sources) reportViews() []View {
	return []View{
		report(src, "reports.summary", "Net worth, income and spending.", "totals", func(ctx context.Context, book repository.Book, in periodInput) (*service.DashboardSummary, error) {
			bookName := mcpscope.Personal
			if in.Shared {
				bookName = mcpscope.Household
			}
			onlyCash := !AccessFrom(ctx).Can(bookName, mcpscope.Investments)
			return src.Dashboard.Summarize(ctx, book, in.Period, onlyCash)
		}),
		report(src, "reports.accounts", "Accounts with their balances and who owns them.", "accounts", func(ctx context.Context, book repository.Book, _ scope) ([]service.AccountBalance, error) {
			return src.Dashboard.Accounts(ctx, book)
		}),
		report(src, "reports.allocation", "Value by asset class.", "totals", func(ctx context.Context, book repository.Book, _ scope) ([]service.KindValue, error) {
			return src.Dashboard.Allocation(ctx, book)
		}),
		report(src, "reports.net_worth", "Net worth at each month end. joined is what accounts already held when their history starts, which a change between points can include as newly counted balances. One without a value never had a price.", "totals", func(ctx context.Context, book repository.Book, in struct {
			scope
			Months int `json:"months,omitempty" jsonschema:"How many months, up to 36."`
		}) ([]service.NetWorthPoint, error) {
			return src.Dashboard.NetWorth(ctx, book, src.Dashboard.LastMonths(time.Time{}, monthsInput{Months: in.Months}.count()))
		}),
		report(src, "reports.cash_flow", "Income, spending and other outflows by month. Other outflows are cash into fixed assets, such as mortgage principal, and debt repaid: not spending, but net subtracts them.", "totals", func(ctx context.Context, book repository.Book, in monthsInput) ([]cashFlowMonth, error) {
			steps, err := src.Dashboard.CashFlow(ctx, book, src.Dashboard.LastMonths(day(in.To), in.count()))
			months := make([]cashFlowMonth, 0, len(steps))
			for _, s := range steps {
				months = append(months, cashFlowMonth{Complete: s.Complete, Month: s.From, Inflow: s.Inflow, Outflow: s.Outflow, OtherOutflows: s.OtherOutflows, Net: s.Net})
			}
			return months, err
		}),
		report(src, "reports.spending", "Spending by category. This month when no days are given.", "spending", func(ctx context.Context, book repository.Book, in scopedDays) ([]service.SpendByCategoryItem, error) {
			from, until, err := in.period()
			if err != nil {
				return nil, err
			}
			return src.Dashboard.SpendByCategory(ctx, book, from, until)
		}),
		report(src, "reports.category_trend", "Spending by category and month.", "spending", func(ctx context.Context, book repository.Book, in monthsInput) ([]service.CategoryTrendItem, error) {
			return src.Dashboard.CategoryTrend(ctx, book, day(in.To), in.count())
		}),
		report(src, "reports.merchants", "The merchants with the most spending. This month when no days are given.", "spending", func(ctx context.Context, book repository.Book, in merchantsInput) ([]service.MerchantSpendItem, error) {
			from, until, err := in.period()
			if err != nil {
				return nil, err
			}
			return src.Dashboard.TopMerchants(ctx, book, from, until, in.count())
		}),
		report(src, "reports.recurring", "Charges that repeat.", "spending", func(ctx context.Context, book repository.Book, _ scope) ([]service.RecurringItem, error) {
			return src.Dashboard.Recurring(ctx, book)
		}),
		report(src, "reports.trades", "What was bought and sold. This month when no days are given.", "investments", func(ctx context.Context, book repository.Book, in scopedDays) (*service.TradeSummary, error) {
			from, until, err := in.period()
			if err != nil {
				return nil, err
			}
			return src.Dashboard.Trades(ctx, book, from, until)
		}),
		report(src, "reports.portfolio", "What investment and crypto accounts are worth and earned: start + net deposits + gain = end, with holdings, income, a time-weighted return and what is missing. The last twelve months when no days are given. joined names accounts whose records start within those days; what they already held counts from then and is no gain.", "investments", func(ctx context.Context, book repository.Book, in portfolioInput) (*service.Portfolio, error) {
			query, err := in.query(src)
			if err != nil {
				return nil, err
			}
			return src.Dashboard.Portfolio(ctx, book, query)
		}),
		sharedView("reports.portfolio_activity", "Purchases, sales, income, deposits and withdrawals of investment accounts, newest first. The days are those of reports.portfolio.", "investments", func(ctx context.Context, userID int64, in struct {
			portfolioInput
			AssetID mcpserver.ID `json:"asset_id,omitempty"`
			Kind    string       `json:"kind,omitempty" jsonschema:"income, deposits (all that counts as a net deposit), or one kind such as buy, sell or fee."`
			mcpserver.Page
		}) (Result, error) {
			book, err := src.book(ctx, userID, in.scope)
			if err != nil {
				return Result{}, err
			}
			query, err := in.query(src)
			if err != nil {
				return Result{}, err
			}
			rows, _, err := src.Dashboard.PortfolioActivity(ctx, book, service.PortfolioActivityQuery{PortfolioQuery: query, AssetID: int64(in.AssetID), Kind: in.Kind, Limit: math.MaxInt32})
			if err != nil {
				return Result{}, err
			}
			return page(rows, in.Page, nil)
		}),
	}
}

type portfolioInput struct {
	scopedDays
	AccountID mcpserver.ID `json:"account_id,omitempty" jsonschema:"One account. All investment accounts when left out."`
}

func (in portfolioInput) query(src Sources) (service.PortfolioQuery, error) {
	from, to, err := in.bounds()
	if err != nil {
		return service.PortfolioQuery{}, err
	}
	span := src.Dashboard.LastMonths(time.Time{}, 12)
	if to != nil {
		span = src.Dashboard.LastMonths(*to, 12)
		span.To = to.AddDate(0, 0, 1)
	}
	if from != nil {
		span.From = *from
	}
	span.Every = ""
	return service.PortfolioQuery{Span: span, AccountID: int64(in.AccountID)}, nil
}

func (src Sources) householdViews() []View {
	return []View{
		eitherView("household", "Your household, its members and what each may do.", "accounts", func(ctx context.Context, userID int64, _ none) (Result, error) {
			return one(src.Household.Get(ctx, userID))
		}),
		view("account_shares", "Who can see one of your accounts.", "accounts", func(ctx context.Context, userID int64, in accountID) (Result, error) {
			return one(src.Household.ListShares(ctx, userID, int64(in.AccountID)))
		}),
	}
}
