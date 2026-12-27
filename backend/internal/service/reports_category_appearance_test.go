package service_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// #1164: Reports and Insights read the same automatic color for an uncolored
// category, while an explicit color wins and Uncategorized stays neutral.
func TestReportsCategoryColorFallsBackToStableDefault(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	stamp := time.Now().UnixNano()

	uncolored := &model.Category{Name: fmt.Sprintf("Report Auto %d", stamp), Slug: fmt.Sprintf("report-auto-%d", stamp)}
	if err := g.Create(uncolored).Error; err != nil {
		t.Fatal(err)
	}
	id := uncolored.ID
	t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, id) })
	blank := reportCategory(t, g, "Report Blank", fmt.Sprintf("report-blank-%d", stamp), "")
	explicit := reportCategory(t, g, "Report Explicit", fmt.Sprintf("report-explicit-%d", stamp), "#123abc")

	day := func(d int) time.Time { return time.Date(2026, 5, d, 0, 0, 0, 0, time.UTC) }
	cat := func(c *model.Category) *int64 { return &c.ID }
	spend := func(category *int64, merchant, amount string) {
		reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: checkingID, CategoryID: category,
			MerchantName: new(merchant), Amount: decimal.RequireFromString(amount), TransactionDate: day(10)})
	}
	spend(cat(uncolored), "Auto Shop", "-40")
	spend(cat(blank), "Blank Shop", "-30")
	spend(cat(explicit), "Explicit Shop", "-20")
	spend(nil, "No Category Shop", "-10")

	from, to := day(1), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	sum, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth, GroupBy: service.ReportByCategory})
	if err != nil {
		t.Fatalf("ReportsSummary: %v", err)
	}
	groups := reportGroups(sum)
	want := map[string]string{
		fmt.Sprintf("category:%d", uncolored.ID): model.DefaultCategoryColor(uncolored.ID),
		fmt.Sprintf("category:%d", blank.ID):     model.DefaultCategoryColor(blank.ID),
		fmt.Sprintf("category:%d", explicit.ID):  "#123abc",
		"category:none":                          "",
	}
	for key, color := range want {
		group, ok := groups[key]
		if !ok {
			t.Errorf("summary missing group %s", key)
			continue
		}
		if group.Color != color {
			t.Errorf("summary group %s color = %q, want %q", key, group.Color, color)
		}
	}

	options, err := dash.ReportsOptions(ctx, book)
	if err != nil {
		t.Fatalf("ReportsOptions: %v", err)
	}
	optionColors := map[string]string{}
	for _, option := range options.Categories {
		optionColors[option.Key] = option.Color
	}
	for key, color := range want {
		if got := optionColors[key]; got != color {
			t.Errorf("filter option %s color = %q, want %q", key, got, color)
		}
	}

	spending, err := dash.SpendByCategory(ctx, book, from, to)
	if err != nil {
		t.Fatalf("SpendByCategory: %v", err)
	}
	insightColors := map[int64]string{}
	var uncategorizedColor string
	sawUncategorized := false
	for _, row := range spending {
		if row.CategoryID == nil {
			uncategorizedColor, sawUncategorized = row.Color, true
			continue
		}
		insightColors[*row.CategoryID] = row.Color
	}
	if !sawUncategorized || uncategorizedColor != "" {
		t.Errorf("insight Uncategorized color = %q (seen %v), want empty", uncategorizedColor, sawUncategorized)
	}
	for _, c := range []*model.Category{uncolored, blank, explicit} {
		if got := insightColors[c.ID]; got != want[fmt.Sprintf("category:%d", c.ID)] {
			t.Errorf("insight category %d color = %q, want %q", c.ID, got, want[fmt.Sprintf("category:%d", c.ID)])
		}
	}
}
