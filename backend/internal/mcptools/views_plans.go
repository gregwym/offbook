package mcptools

import (
	"context"
	"errors"
	"slices"

	"github.com/gregwym/offbook/backend/internal/mcpscope"
	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/organize"
)

type categoryID struct {
	CategoryID mcpserver.ID `json:"category_id"`
}

type budgetID struct {
	scope
	BudgetID mcpserver.ID `json:"budget_id"`
}

type goalID struct {
	scope
	GoalID mcpserver.ID `json:"goal_id"`
}

type onDay struct {
	scope
	On mcpserver.Day `json:"on,omitzero" jsonschema:"Any day in the period. Today when left out."`
}

type assetFilter struct {
	mcpserver.Page
	Kind string `json:"kind,omitempty"`
}

func (src Sources) planViews() []View {
	return []View{
		view("categories", "The category list.", "always", func(ctx context.Context, userID int64, _ none) (Result, error) {
			return one(src.Categories.List(ctx, userID))
		}),
		view("category_usage", "How many of your records use a category.", "transactions", func(ctx context.Context, userID int64, in categoryID) (Result, error) {
			if allows(ctx, mcpscope.Investments) {
				return one(src.Categories.UserUsage(ctx, userID, int64(in.CategoryID)))
			}
			return one(src.Categories.UserUsageCash(ctx, userID, int64(in.CategoryID)))
		}),
		view("rules", "Your categorization rules in the order they run.", "transactions", func(ctx context.Context, userID int64, _ none) (Result, error) {
			return one(src.Rules.List(ctx, userID))
		}),
		view("suggestions", "Suggested categories, grouped by merchant, that wait for your decision.", "transactions", func(ctx context.Context, userID int64, in mcpserver.Page) (Result, error) {
			v, err := src.Organize.View(ctx, userID)
			if err != nil {
				return Result{}, err
			}
			groups := v.Groups
			if !allows(ctx, mcpscope.Investments) {
				ids := []int64{}
				for _, g := range groups {
					for _, t := range g.Transactions {
						ids = append(ids, t.ID)
					}
				}
				bad, err := src.investmentTransactionIDs(ctx, userID, ids)
				if err != nil {
					return Result{}, err
				}
				groups = slices.DeleteFunc(groups, func(g organize.Group) bool {
					for _, t := range g.Transactions {
						if bad[t.ID] {
							return true
						}
					}
					return false
				})
			}
			return page(groups, in, nil)
		}),
		view("improvements", "Changes to categories, tags and rules that the ledger gives a reason for, as Organize offers them. Offbook looks for new ones once a week.", "transactions", func(ctx context.Context, userID int64, in mcpserver.Page) (Result, error) {
			list, err := src.Organize.Improvements(ctx, userID)
			if err != nil {
				return Result{}, err
			}
			if !allows(ctx, mcpscope.Investments) {
				ids := []int64{}
				for _, imp := range list {
					for _, t := range imp.Transactions {
						ids = append(ids, t.ID)
					}
				}
				bad, err := src.investmentTransactionIDs(ctx, userID, ids)
				if err != nil {
					return Result{}, err
				}
				list = slices.DeleteFunc(list, func(imp organize.Improvement) bool {
					for _, t := range imp.Transactions {
						if bad[t.ID] {
							return true
						}
					}
					return false
				})
			}
			return page(list, in, nil)
		}),
		report(src, "budgets", "Budgets.", "budgets", func(ctx context.Context, book repository.Book, _ scope) ([]model.Budget, error) {
			return src.Budgets.List(ctx, book.Plans)
		}),
		report(src, "budgets.limits", "How a budget's amount changed over time.", "budgets", func(ctx context.Context, book repository.Book, in budgetID) ([]model.BudgetAmount, error) {
			return src.Budgets.LimitHistory(ctx, book.Plans, int64(in.BudgetID))
		}),
		report(src, "budgets.spend", "What each budget spent and has left in its week, month or year.", "budgets", func(ctx context.Context, book repository.Book, in onDay) ([]service.BudgetSpend, error) {
			return src.Budgets.Spend(ctx, book, day(in.On))
		}),
		report(src, "budgets.month", "All monthly budgets and total spending for one month.", "budgets", func(ctx context.Context, book repository.Book, in onDay) (*service.BudgetMonthSummary, error) {
			return src.Budgets.MonthSummary(ctx, book, day(in.On))
		}),
		report(src, "savings_goals", "Savings goals and progress.", "budgets", func(ctx context.Context, book repository.Book, _ scope) ([]service.GoalView, error) {
			rows, err := src.Goals.List(ctx, book.Plans)
			views := make([]service.GoalView, 0, len(rows))
			for i := range rows {
				views = append(views, service.View(&rows[i]))
			}
			return views, err
		}),
		report(src, "savings_goals.contributions", "What was put into or taken out of a goal.", "budgets", func(ctx context.Context, book repository.Book, in goalID) ([]model.SavingsGoalContribution, error) {
			return src.Goals.Contributions(ctx, book.Plans, int64(in.GoalID))
		}),
		view("assets", "Currencies, stocks, funds and coins Offbook knows, with their IDs.", "always", func(ctx context.Context, _ int64, in assetFilter) (Result, error) {
			var rows []model.Asset
			var err error
			if in.Kind == "" {
				rows, err = src.Assets.List(ctx)
			} else {
				rows, err = src.Assets.ListByKind(ctx, in.Kind)
			}
			return page(rows, in.Page, err)
		}),
		view("settings", "Your primary currency, default scope and preferences.", "always", func(ctx context.Context, userID int64, _ none) (Result, error) {
			user, err := src.Users.GetByID(ctx, userID)
			if err != nil {
				return Result{}, err
			}
			settings, err := src.Settings.Get(ctx, userID)
			return one(map[string]any{
				"user_id": user.ID, "primary_currency_asset_id": user.PrimaryCurrencyAssetID,
				"default_scope": user.DefaultScope, "preferences": settings,
			}, err)
		}),
		personalSharedView("advisor.threads", "Conversations with the assistant that earlier versions had.", "source_records", func(ctx context.Context, userID int64, in struct {
			mcpserver.Page
			scope
		}) (Result, error) {
			book, err := src.book(ctx, userID, in.scope)
			if err != nil {
				return Result{}, err
			}
			rows, err := src.Conversations.List(ctx, book.Plans)
			return page(rows, in.Page, err)
		}),
		view("advisor.messages", "The messages of one saved conversation.", "source_records", func(ctx context.Context, userID int64, in struct {
			mcpserver.Page
			ThreadID mcpserver.ID `json:"thread_id"`
		}) (Result, error) {
			rows, err := src.Conversations.Messages(ctx, userID, int64(in.ThreadID))
			if errors.Is(err, repository.ErrNotFound) {
				err = service.NewInputError("conversation not found")
			}
			return page(rows, in.Page, err)
		}),
	}
}
