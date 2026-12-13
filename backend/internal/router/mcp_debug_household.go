package router

import (
	"context"
	"errors"
	"slices"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/household"
)

func debugHouseholdID(ctx context.Context, members repository.HouseholdMemberRepository, userID int64) (int64, error) {
	membership, err := members.GetMembershipForUser(ctx, userID)
	if errors.Is(err, repository.ErrNotFound) || (err == nil && membership.LeftAt != nil) {
		return 0, mcpserver.DebugError("No active household membership is available.")
	}
	if err != nil {
		return 0, err
	}
	return membership.HouseholdID, nil
}

type debugHouseholdInput struct {
	debugDateRange
	View           string `json:"view" jsonschema:"Select details, members, accounts, dashboard, budget_pace, budget_summary, shared_budgets, goal_progress, shared_goals, contributions, allocation, net_worth, spend_by_category, category_trend, top_merchants, cash_flow, or advisor_context."`
	Period         string `json:"period,omitempty" jsonschema:"Period for dashboard or budget pace: current_month, last_30d, or ytd."`
	IncludeInGrace bool   `json:"include_in_grace,omitempty" jsonschema:"For members, include members in the existing grace period."`
	GoalID         int64  `json:"goal_id,omitempty" jsonschema:"Shared goal ID for contributions."`
	Months         int    `json:"months,omitempty" jsonschema:"Household trend months. Net worth accepts up to 60. Other trends cap at 36."`
}

type householdQuery struct {
	debugHouseholdInput
	Limit *int `json:"limit,omitempty" jsonschema:"Number of top merchants. Defaults to 10 and caps at 50."`
}

func registerDebugHousehold(t *mcpserver.DebugTools, members repository.HouseholdMemberRepository, householdSvc *household.Service, aggregate *household.Aggregator) {
	mcpserver.AddFilteredRead(t, "offbook_household", "Read existing shared household views under your current membership and account-sharing rules.",
		func(old debugHouseholdInput) householdQuery { return householdQuery{debugHouseholdInput: old} },
		func(ctx context.Context, userID int64, in householdQuery) (mcpserver.DebugResult, error) {
			hhID, err := debugHouseholdID(ctx, members, userID)
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			from, to, err := in.parse()
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.Months < 0 {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Provide a positive number of months, or omit it for the default.")
			}
			start, through, end := debugDashboardDates(from, to)
			switch in.View {
			case "details":
				return debugRecord(householdSvc.Get(ctx, userID, hhID))
			case "members":
				return debugRecord(householdSvc.ListMembers(ctx, userID, hhID, in.IncludeInGrace))
			case "accounts":
				return debugRecord(aggregate.AccountSummaries(ctx, hhID))
			case "dashboard":
				return debugRecord(aggregate.Dashboard(ctx, hhID, in.Period))
			case "budget_pace":
				return debugRecord(aggregate.BudgetPace(ctx, hhID, in.Period))
			case "budget_summary":
				return debugRecord(aggregate.BudgetSummaryOn(ctx, hhID, through))
			case "shared_budgets":
				return debugRecord(householdSvc.ListSharedBudgets(ctx, userID, hhID))
			case "goal_progress":
				return debugRecord(aggregate.GoalProgress(ctx, hhID))
			case "shared_goals":
				return debugRecord(householdSvc.ListSharedGoals(ctx, userID, hhID))
			case "contributions":
				return debugRecord(householdSvc.SharedGoalContributions(ctx, userID, hhID, in.GoalID))
			case "allocation":
				return debugRecord(aggregate.Allocation(ctx, hhID))
			case "net_worth":
				if in.Months > household.MaxNetWorthTrendMonths {
					return mcpserver.DebugResult{}, mcpserver.DebugError("Household net worth accepts between 1 and 60 months.")
				}
				return debugRecord(aggregate.NetWorthTrend(ctx, hhID, in.Months))
			case "spend_by_category":
				return debugRecord(aggregate.SpendByCategory(ctx, hhID, start, end))
			case "category_trend":
				return debugRecord(aggregate.CategoryTrendThrough(ctx, hhID, through, min(in.Months, service.MaxDashboardTrendMonths)))
			case "top_merchants":
				limit, err := merchantLimit(in.Limit)
				if err != nil {
					return mcpserver.DebugResult{}, err
				}
				return debugRecord(aggregate.TopMerchants(ctx, hhID, start, end, limit))
			case "cash_flow":
				return debugRecord(aggregate.CashFlowThrough(ctx, hhID, through, min(in.Months, service.MaxDashboardTrendMonths)))
			case "advisor_context":
				return debugRecord(aggregate.AIContext(ctx, hhID, userID))
			default:
				return mcpserver.DebugResult{}, mcpserver.DebugError("Choose one of the household views listed by this tool.")
			}
		})
}

type debugAdvisorInput struct {
	debugPage
	Shared   bool  `json:"shared,omitempty" jsonschema:"Read threads shared into your current household."`
	ThreadID int64 `json:"thread_id,omitempty" jsonschema:"Read messages in this thread. Omit to list threads."`
}

func registerDebugAdvisor(t *mcpserver.DebugTools, members repository.HouseholdMemberRepository, advisor *ai.Service) {
	listShared := advisor.ListSharedMessages
	if t.IsUnified() {
		listShared = advisor.ListHouseholdMessages
	}
	mcpserver.AddDebugTool(t, "offbook_advisor", "Read your saved advisor threads and messages, including threads shared into your current household.",
		func(ctx context.Context, userID int64, in debugAdvisorInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.ThreadID < 0 {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Provide a positive thread ID, or omit it.")
			}
			var hhID int64
			if in.Shared {
				var err error
				hhID, err = debugHouseholdID(ctx, members, userID)
				if err != nil {
					return mcpserver.DebugResult{}, err
				}
			}
			if in.ThreadID == 0 {
				var threads []model.AIThread
				var err error
				if in.Shared {
					threads, err = advisor.ListSharedThreads(ctx, userID, hhID)
				} else {
					threads, err = advisor.ListThreads(ctx, userID)
					threads = slices.DeleteFunc(threads, func(row model.AIThread) bool { return row.SharedWithHousehold })
				}
				return debugListPage(threads, in.debugPage), err
			}
			var rows []model.AIMessage
			var err error
			if in.Shared {
				rows, err = listShared(ctx, userID, hhID, in.ThreadID)
			} else {
				thread, check := advisor.GetThread(ctx, userID, in.ThreadID)
				if check == nil && !thread.SharedWithHousehold {
					rows, err = advisor.ListMessages(ctx, userID, in.ThreadID)
				} else if check != nil {
					err = check
				} else {
					err = ai.ErrThreadNotFound
				}
			}
			// Saved context can contain stale shares or fields outside the MCP views.
			for i := range rows {
				rows[i].ContextSnapshot = nil
			}
			if errors.Is(err, ai.ErrThreadNotFound) {
				err = mcpserver.DebugError("No thread with that ID is available.")
			}
			return debugListPage(rows, in.debugPage), err
		})
}
