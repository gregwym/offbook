package router

import (
	"context"
	"errors"
	"time"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

func debugRecord(data any, err error) (mcpserver.DebugResult, error) {
	if errors.Is(err, repository.ErrNotFound) ||
		errors.Is(err, service.ErrBudgetNotFound) ||
		errors.Is(err, service.ErrSavingsGoalNotFound) ||
		errors.Is(err, service.ErrCategoryNotFound) ||
		errors.Is(err, service.ErrRuleNotFound) ||
		errors.Is(err, service.ErrRuleApplyRunNotFound) {
		return mcpserver.DebugResult{}, mcpserver.DebugError("No matching record is available.")
	}
	return mcpserver.DebugResult{Data: data}, err
}

type debugBudgetInput struct {
	debugPage
	View     string `json:"view" jsonschema:"One of list, detail, limit_history, spend, summary, or alerts."`
	BudgetID int64  `json:"budget_id,omitempty" jsonschema:"Budget ID for detail or spend."`
	On       string `json:"on,omitempty" jsonschema:"Date (YYYY-MM-DD) in the period for spend or summary. Defaults to today."`
}

type debugGoalInput struct {
	debugPage
	GoalID        int64 `json:"goal_id,omitempty" jsonschema:"Goal ID; omit to list personal goals."`
	Contributions bool  `json:"contributions,omitempty" jsonschema:"Only list contributions for the given goal."`
}

func registerDebugPlans(t *mcpserver.DebugTools, budgets *service.BudgetService, goals *service.SavingsGoalService) {
	mcpserver.AddDebugTool(t, "offbook_budgets", "Read personal budget definitions, actual spending by period, a monthly summary, or current alerts.",
		func(ctx context.Context, userID int64, in debugBudgetInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			on := time.Now().UTC()
			if in.On != "" {
				var err error
				on, err = time.Parse(time.DateOnly, in.On)
				if err != nil {
					return mcpserver.DebugResult{}, mcpserver.DebugError("Dates must use YYYY-MM-DD.")
				}
			}
			owner := repository.UserOwner(userID)
			switch in.View {
			case "list":
				rows, err := budgets.List(ctx, owner)
				return debugListPage(rows, in.debugPage), err
			case "detail":
				return debugRecord(budgets.Get(ctx, owner, in.BudgetID))
			case "limit_history":
				rows, err := budgets.LimitHistory(ctx, owner, in.BudgetID)
				if err != nil {
					return debugRecord(nil, err)
				}
				return debugListPage(rows, in.debugPage), nil
			case "spend":
				return debugRecord(budgets.SpendOn(ctx, userID, in.BudgetID, on))
			case "summary":
				return debugRecord(budgets.MonthSummary(ctx, userID, on))
			case "alerts":
				rows, err := budgets.Alerts(ctx, userID)
				return debugListPage(rows, in.debugPage), err
			default:
				return mcpserver.DebugResult{}, mcpserver.DebugError("Choose list, detail, limit_history, spend, summary, or alerts.")
			}
		})
	mcpserver.AddDebugTool(t, "offbook_savings_goals", "Read personal savings goals and progress, or the contributions to one goal.",
		func(ctx context.Context, userID int64, in debugGoalInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.GoalID < 0 || (in.Contributions && in.GoalID == 0) {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Contributions require a positive goal ID.")
			}
			owner := repository.UserOwner(userID)
			if in.Contributions {
				rows, err := goals.Contributions(ctx, owner, in.GoalID)
				if err != nil {
					return debugRecord(nil, err)
				}
				return debugListPage(rows, in.debugPage), nil
			}
			if in.GoalID != 0 {
				row, err := goals.Get(ctx, owner, in.GoalID)
				if err != nil {
					return debugRecord(nil, err)
				}
				return debugRecord(service.View(row), nil)
			}
			rows, err := goals.List(ctx, owner)
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			views := make([]service.GoalView, 0, len(rows))
			for i := range rows {
				views = append(views, service.View(&rows[i]))
			}
			return debugListPage(views, in.debugPage), nil
		})
}

type debugCategoryInput struct {
	debugPage
	CategoryID int64 `json:"category_id,omitempty" jsonschema:"Read your own usage of this category. Omit to list the shared catalog."`
}

type debugRuleInput struct {
	debugPage
	View   string `json:"view" jsonschema:"One of list, detail, latest_run, and verdicts."`
	RuleID int64  `json:"rule_id,omitempty" jsonschema:"Rule ID for detail."`
}

func registerDebugCategories(t *mcpserver.DebugTools, categories *service.CategoryService, rules *service.CategorizationRuleService, verdicts *service.AICategorizationVerdictService) {
	mcpserver.AddDebugTool(t, "offbook_categories", "Read the shared category catalog, or your own usage of one category.",
		func(ctx context.Context, userID int64, in debugCategoryInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.CategoryID != 0 {
				return debugRecord(categories.UserUsage(ctx, userID, in.CategoryID))
			}
			rows, err := categories.List(ctx, userID)
			return debugListPage(rows, in.debugPage), err
		})
	mcpserver.AddDebugTool(t, "offbook_categorization", "Read personal categorization rules, the most recent rule run, or stored AI categorization verdicts.",
		func(ctx context.Context, userID int64, in debugRuleInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			switch in.View {
			case "list":
				rows, err := rules.List(ctx, userID)
				return debugListPage(rows, in.debugPage), err
			case "detail":
				return debugRecord(rules.Get(ctx, userID, in.RuleID))
			case "latest_run":
				return debugRecord(rules.LatestApplyRun(ctx, userID))
			case "verdicts":
				rows, err := verdicts.List(ctx, userID)
				return debugListPage(rows, in.debugPage), err
			default:
				return mcpserver.DebugResult{}, mcpserver.DebugError("Choose list, detail, latest_run, or verdicts.")
			}
		})
}
