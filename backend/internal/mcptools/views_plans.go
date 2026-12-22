package mcptools

import (
	"context"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

type categoryID struct {
	CategoryID mcpserver.ID `json:"category_id"`
}

type budgetID struct {
	BudgetID mcpserver.ID `json:"budget_id"`
}

type goalID struct {
	GoalID mcpserver.ID `json:"goal_id"`
}

type assetFilter struct {
	mcpserver.Page
	Kind string `json:"kind,omitempty"`
}

func (src Sources) planViews() []View {
	return []View{
		view("categories", "The category list.", func(ctx context.Context, userID int64, _ none) (Result, error) {
			return one(src.Categories.List(ctx, userID))
		}),
		view("category_usage", "How many of your records use a category.", func(ctx context.Context, userID int64, in categoryID) (Result, error) {
			return one(src.Categories.UserUsage(ctx, userID, int64(in.CategoryID)))
		}),
		view("rules", "Your categorization rules in the order they run.", func(ctx context.Context, userID int64, _ none) (Result, error) {
			return one(src.Rules.List(ctx, userID))
		}),
		view("rules.latest_run", "What the last rules run on past entries did.", func(ctx context.Context, userID int64, _ none) (Result, error) {
			return one(src.Rules.LatestApplyRun(ctx, userID))
		}),
		view("suggestions", "Suggested categories, grouped by merchant, that wait for your decision.", func(ctx context.Context, userID int64, in mcpserver.Page) (Result, error) {
			v, err := src.Organize.View(ctx, userID)
			if err != nil {
				return Result{}, err
			}
			return page(v.Groups, in, nil)
		}),
		view("budgets", "Your personal budgets.", func(ctx context.Context, userID int64, _ none) (Result, error) {
			return one(src.Budgets.List(ctx, repository.UserOwner(userID)))
		}),
		view("budgets.limits", "How a budget's amount changed over time.", func(ctx context.Context, userID int64, in budgetID) (Result, error) {
			return one(src.Budgets.LimitHistory(ctx, repository.UserOwner(userID), int64(in.BudgetID)))
		}),
		view("budgets.spend", "What a budget spent and has left in one period.", func(ctx context.Context, userID int64, in struct {
			budgetID
			On mcpserver.Day `json:"on,omitzero" jsonschema:"Any day in the period. Today when left out."`
		}) (Result, error) {
			return one(src.Budgets.SpendOn(ctx, userID, int64(in.BudgetID), day(in.On)))
		}),
		view("budgets.month", "All monthly budgets and total spending for one month.", func(ctx context.Context, userID int64, in struct {
			On mcpserver.Day `json:"on,omitzero" jsonschema:"Any day in the month. Today when left out."`
		}) (Result, error) {
			return one(src.Budgets.MonthSummary(ctx, userID, day(in.On)))
		}),
		view("savings_goals", "Your personal savings goals and progress.", func(ctx context.Context, userID int64, _ none) (Result, error) {
			rows, err := src.Goals.List(ctx, repository.UserOwner(userID))
			views := make([]service.GoalView, 0, len(rows))
			for i := range rows {
				views = append(views, service.View(&rows[i]))
			}
			return one(views, err)
		}),
		view("savings_goals.contributions", "What was put into or taken out of a goal.", func(ctx context.Context, userID int64, in goalID) (Result, error) {
			return one(src.Goals.Contributions(ctx, repository.UserOwner(userID), int64(in.GoalID)))
		}),
		view("assets", "Currencies, stocks, funds and coins Offbook knows, with their IDs.", func(ctx context.Context, _ int64, in assetFilter) (Result, error) {
			var rows []model.Asset
			var err error
			if in.Kind == "" {
				rows, err = src.Assets.List(ctx)
			} else {
				rows, err = src.Assets.ListByKind(ctx, in.Kind)
			}
			return page(rows, in.Page, err)
		}),
		view("settings", "Your primary currency, default scope and preferences.", func(ctx context.Context, userID int64, _ none) (Result, error) {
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
		view("advisor.threads", "Your saved advisor conversations.", func(ctx context.Context, userID int64, in struct {
			mcpserver.Page
			Shared bool `json:"shared,omitempty" jsonschema:"The ones shared in your household."`
		}) (Result, error) {
			if !in.Shared {
				rows, err := src.Advisor.ListThreads(ctx, userID)
				return page(rows, in.Page, err)
			}
			householdID, err := src.householdOf(ctx, userID)
			if err != nil {
				return Result{}, err
			}
			rows, err := src.Advisor.ListSharedThreads(ctx, userID, householdID)
			return page(rows, in.Page, err)
		}),
		view("advisor.messages", "The messages of one advisor conversation.", src.advisorMessages),
	}
}

func (src Sources) advisorMessages(ctx context.Context, userID int64, in struct {
	mcpserver.Page
	ThreadID mcpserver.ID `json:"thread_id"`
	Shared   bool         `json:"shared,omitempty" jsonschema:"The conversation is shared in your household."`
}) (Result, error) {
	var rows []model.AIMessage
	var err error
	if in.Shared {
		var householdID int64
		if householdID, err = src.householdOf(ctx, userID); err != nil {
			return Result{}, err
		}
		rows, err = src.Advisor.ListSharedMessages(ctx, userID, householdID, int64(in.ThreadID))
	} else {
		rows, err = src.Advisor.ListMessages(ctx, userID, int64(in.ThreadID))
	}
	// The saved prompt context can hold figures of accounts no longer shared.
	for i := range rows {
		rows[i].ContextSnapshot = nil
	}
	return page(rows, in.Page, err)
}
