package router

import (
	"context"
	"time"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/service"
)

type debugDashboardInput struct {
	debugDateRange
	View   string `json:"view" jsonschema:"Select summary, allocation, net_worth, cash_flow, spend_by_category, category_trend, top_merchants, recurring, or trades."`
	Period string `json:"period,omitempty" jsonschema:"Relative month period for summary."`
	Months int    `json:"months,omitempty" jsonschema:"Number of calendar months included in a trend, capped at the dashboard limit of 36."`
}

func registerDebugDashboard(t *mcpserver.DebugTools, svc *service.DashboardService) {
	mcpserver.AddDebugTool(t, "offbook_dashboard", "Read your personal financial summaries and trends from Offbook.",
		func(ctx context.Context, userID int64, in debugDashboardInput) (mcpserver.DebugResult, error) {
			from, to, err := in.parse()
			if err != nil {
				return mcpserver.DebugResult{}, err
			}
			if in.Months < 0 {
				return mcpserver.DebugResult{}, mcpserver.DebugError("Provide a positive number of months, or omit it for the default.")
			}
			months := min(in.Months, service.MaxDashboardTrendMonths)
			start, through, end := debugDashboardDates(from, to)
			switch in.View {
			case "summary":
				return debugRecord(svc.Summarize(ctx, userID, in.Period))
			case "allocation":
				return debugRecord(svc.Allocation(ctx, userID))
			case "net_worth":
				return debugRecord(svc.NetWorth(ctx, userID, months))
			case "cash_flow":
				return debugRecord(svc.CashFlowThrough(ctx, userID, through, months))
			case "spend_by_category":
				return debugRecord(svc.SpendByCategory(ctx, userID, start, end))
			case "category_trend":
				return debugRecord(svc.CategoryTrendThrough(ctx, userID, through, months))
			case "top_merchants":
				return debugRecord(svc.TopMerchants(ctx, userID, start, end, 0))
			case "recurring":
				return debugRecord(svc.Recurring(ctx, userID))
			case "trades":
				return debugRecord(svc.Trades(ctx, userID, start, end))
			default:
				return mcpserver.DebugResult{}, mcpserver.DebugError("Choose one of the dashboard views listed by this tool.")
			}
		})
}

func debugDashboardDates(from, to *time.Time) (start, through, end time.Time) {
	through = time.Now().UTC()
	if to != nil {
		through = *to
	}
	start = time.Date(through.Year(), through.Month(), 1, 0, 0, 0, 0, time.UTC)
	end = start.AddDate(0, 1, 0)
	if to != nil {
		end = through.AddDate(0, 0, 1)
	}
	if from != nil {
		start = *from
	}
	return start, through, end
}
