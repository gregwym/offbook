package service_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func reportCategory(t *testing.T, g *gorm.DB, name, slug, color string) *model.Category {
	t.Helper()
	c := &model.Category{Name: name, Slug: slug + "-" + fmt.Sprint(time.Now().UnixNano()), Color: &color}
	if err := g.Create(c).Error; err != nil {
		t.Fatalf("seed category %s: %v", name, err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(c) })
	return c
}

// reportIncomeCategory makes a category under the system Income tree, so its
// positive rows count as income like Salary in the design.
func reportIncomeCategory(t *testing.T, g *gorm.DB, name, slug, color string) *model.Category {
	t.Helper()
	c := reportCategory(t, g, name, slug, color)
	parent := categorySlugID(t, g, "income")
	if err := g.Model(&model.Category{}).Where("id = ?", c.ID).Update("parent_id", parent).Error; err != nil {
		t.Fatalf("parent income category: %v", err)
	}
	c.ParentID = &parent
	return c
}

func reportAccount(t *testing.T, g *gorm.DB, userID int64, name, accountType, currency string) *model.Account {
	t.Helper()
	a := &model.Account{UserID: userID, Name: name, InstitutionSlug: "fixture", AccountType: accountType, Currency: currency}
	if err := g.Create(a).Error; err != nil {
		t.Fatalf("seed account %s: %v", name, err)
	}
	return a
}

func reportTxn(t *testing.T, g *gorm.DB, tx *model.Transaction) *model.Transaction {
	t.Helper()
	if tx.Kind == "" {
		tx.Kind = model.KindFlow
	}
	if tx.Source == "" {
		tx.Source = "manual"
	}
	if err := g.Create(tx).Error; err != nil {
		t.Fatalf("seed transaction: %v", err)
	}
	return tx
}

func wantAmount(t *testing.T, what, got, want string) {
	t.Helper()
	g, err := decimal.NewFromString(got)
	if err != nil {
		t.Errorf("%s = %q, not a decimal", what, got)
		return
	}
	w, err := decimal.NewFromString(want)
	if err != nil {
		t.Errorf("%s: bad wanted amount %q", what, want)
		return
	}
	if !g.Equal(w) {
		t.Errorf("%s = %s, want %s", what, got, want)
	}
}

func reportGroups(s *service.ReportSummary) map[string]service.ReportGroup {
	out := make(map[string]service.ReportGroup, len(s.Groups))
	for _, g := range s.Groups {
		out[g.Key] = g
	}
	return out
}

func reportPart(b service.ReportTrendBucket, key string) (service.ReportTrendPart, bool) {
	for _, p := range b.Parts {
		if p.Key == key {
			return p, true
		}
	}
	return service.ReportTrendPart{}, false
}

func reportKeys(s *service.ReportSummary) []string {
	keys := make([]string, 0, len(s.Groups))
	for _, g := range s.Groups {
		keys = append(keys, g.Key)
	}
	slices.Sort(keys)
	return keys
}

// TestReportsSummary_AlignsWithInsightsOnSyntheticMonth checks that Reports
// reads the same lines as Insights: totals, category and merchant groups and
// every trend interval agree with the same Insights figures for the same days.
func TestReportsSummary_AlignsWithInsightsOnSyntheticMonth(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)

	groceries := reportCategory(t, g, "Report Groceries", "report-groceries", "#6599ed")
	dining := reportCategory(t, g, "Report Dining", "report-dining", "#f6a451")
	shopping := reportCategory(t, g, "Report Shopping", "report-shopping", "#df79a1")
	salary := reportIncomeCategory(t, g, "Report Salary", "report-salary", "#20b59b")
	freelance := reportIncomeCategory(t, g, "Report Freelance", "report-freelance", "#52c5c3")
	dividends := categorySlugID(t, g, "dividends")
	transfer := categorySlugID(t, g, "transfer")
	buys := categorySlugID(t, g, "investment-buys")
	sells := categorySlugID(t, g, "investment-sells")

	day := func(d int) time.Time { return time.Date(2026, 5, d, 0, 0, 0, 0, time.UTC) }
	may1, jun1 := day(1), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	cat := func(c *model.Category) *int64 { return &c.ID }
	id := func(v int64) *int64 { return &v }
	spend := func(d int, category *int64, merchant, amount string) *model.Transaction {
		return reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: checkingID, CategoryID: category,
			MerchantName: &merchant, Amount: decimal.RequireFromString(amount), TransactionDate: day(d)})
	}
	spend(1, cat(salary), "Alder Studio", "3400")
	spend(18, cat(salary), "Alder Studio", "3400")
	spend(11, cat(freelance), "Elm & Co", "500")
	spend(23, id(dividends), "Maple Fund", "300")
	spend(3, nil, "Bank credit", "850")
	green := spend(6, cat(groceries), "Green Market", "-400")
	spend(12, cat(groceries), "Fresh Farm", "-240")
	spend(8, cat(dining), "Nori House", "-180")
	spend(10, cat(shopping), "Stone Goods", "-460")
	spend(20, cat(shopping), "Stone Goods", "120")
	spend(5, id(transfer), "Savings", "-1200")
	spend(24, id(buys), "Maple Fund", "-900")
	spend(25, id(sells), "Maple Fund", "450")
	hidden := spend(9, cat(groceries), "Hidden Mart", "-999")
	now := time.Now().UTC()
	if err := g.Model(&model.Transaction{}).Where("id = ?", hidden.ID).Update("hidden_at", now).Error; err != nil {
		t.Fatal(err)
	}
	deleted := spend(9, cat(groceries), "Deleted Mart", "-888")
	if err := g.Delete(&model.Transaction{}, deleted.ID).Error; err != nil {
		t.Fatal(err)
	}
	// The upper bound is exclusive: this June 1 charge stays out of May.
	reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: checkingID, CategoryID: &groceries.ID,
		MerchantName: ptrStr("June Market"), Amount: decimal.NewFromInt(-123), TransactionDate: jun1})
	// The $400 Green Market charge is split: $320 Groceries and $80 Dining.
	txRepo := repository.NewTransactionRepository(g)
	split := []model.TransactionSplit{
		{CategoryID: &groceries.ID, Amount: decimal.NewFromInt(-320)},
		{CategoryID: &dining.ID, Amount: decimal.NewFromInt(-80)},
	}
	if err := txRepo.ReplaceSplits(ctx, userID, green.ID, split); err != nil {
		t.Fatalf("split: %v", err)
	}

	// The same lines summed straight from the database.
	var inflow, outflow string
	if err := g.Raw(`SELECT COALESCE(SUM(amount) FILTER (WHERE amount > 0 AND NOT is_refund), 0)::text,
			COALESCE(SUM(-amount) FILTER (WHERE amount < 0 OR is_refund), 0)::text
		FROM spend_lines WHERE user_id = ? AND account_id = ? AND deleted_at IS NULL
			AND kind = 'flow' AND NOT is_transfer AND transaction_date >= ? AND transaction_date < ?`,
		userID, checkingID, may1, jun1).Row().Scan(&inflow, &outflow); err != nil {
		t.Fatalf("direct sum: %v", err)
	}
	wantAmount(t, "database income", inflow, "8450")
	wantAmount(t, "database spending", outflow, "1160")

	q := service.ReportQuery{From: may1, To: jun1, Every: service.EveryMonth, GroupBy: service.ReportByCategory}
	sum, err := dash.ReportsSummary(ctx, book, q)
	if err != nil {
		t.Fatalf("ReportsSummary: %v", err)
	}
	if sum.From != "2026-05-01" || sum.To != "2026-06-01" || sum.Every != "month" || sum.GroupBy != "category" || sum.Currency != "USD" {
		t.Errorf("header = %+v", sum)
	}
	wantAmount(t, "income", sum.Income, "8450")
	wantAmount(t, "spending", sum.Spending, "1160")
	wantAmount(t, "net", sum.Net, "7290")
	if !sum.Complete || !sum.IncomeComplete || !sum.SpendingComplete {
		t.Errorf("complete flags = %v/%v/%v, want all true", sum.Complete, sum.IncomeComplete, sum.SpendingComplete)
	}
	if sum.Count != 10 {
		t.Errorf("count = %d, want 10 distinct priced transactions", sum.Count)
	}
	if sum.HistoryFrom == nil || *sum.HistoryFrom != "2026-05-01" || sum.FlowsFrom == nil || *sum.FlowsFrom != "2026-05-01" {
		t.Errorf("coverage = history %v flows %v, want 2026-05-01", sum.HistoryFrom, sum.FlowsFrom)
	}

	groups := reportGroups(sum)
	type expected struct {
		name, color, income, spending string
		count                         int64
	}
	want := map[string]expected{
		fmt.Sprintf("category:%d", groceries.ID): {"Report Groceries", "#6599ed", "0", "560", 2},
		fmt.Sprintf("category:%d", dining.ID):    {"Report Dining", "#f6a451", "0", "260", 2},
		fmt.Sprintf("category:%d", shopping.ID):  {"Report Shopping", "#df79a1", "0", "340", 2},
		fmt.Sprintf("category:%d", salary.ID):    {"Report Salary", "#20b59b", "6800", "0", 2},
		fmt.Sprintf("category:%d", freelance.ID): {"Report Freelance", "#52c5c3", "500", "0", 1},
		fmt.Sprintf("category:%d", dividends):    {"Dividends", "#16A34A", "300", "0", 1},
		"category:none":                          {"Uncategorized", "", "850", "0", 1},
	}
	if len(groups) != len(want) {
		t.Errorf("groups = %v, want %d groups", reportKeys(sum), len(want))
	}
	for key, w := range want {
		got, ok := groups[key]
		if !ok {
			t.Errorf("missing group %s", key)
			continue
		}
		if got.Name != w.name || got.Color != w.color || got.Count != w.count || !got.IncomeComplete || !got.SpendingComplete {
			t.Errorf("group %s = %+v, want name %q color %q count %d complete", key, got, w.name, w.color, w.count)
		}
		wantAmount(t, key+" income", got.Income, w.income)
		wantAmount(t, key+" spending", got.Spending, w.spending)
	}

	// Insights headline, category pie and top merchants for the same days.
	insights, err := dash.Summarize(ctx, book, service.PeriodCurrentMonth)
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "Insights income", insights.Income, sum.Income)
	wantAmount(t, "Insights spending", insights.Spending, sum.Spending)
	if insights.FlowComplete != sum.Complete {
		t.Errorf("Insights complete = %v, Reports complete = %v", insights.FlowComplete, sum.Complete)
	}
	pie, err := dash.SpendByCategory(ctx, book, may1, jun1)
	if err != nil {
		t.Fatal(err)
	}
	spendingGroups := 0
	for _, g := range sum.Groups {
		if d, _ := decimal.NewFromString(g.Spending); !d.IsZero() {
			spendingGroups++
		}
	}
	if len(pie) != 3 || spendingGroups != 3 {
		t.Errorf("category groups with spending = %d, Insights pie = %d, want 3 each", spendingGroups, len(pie))
	}
	for _, item := range pie {
		key := "category:none"
		if item.CategoryID != nil {
			key = fmt.Sprintf("category:%d", *item.CategoryID)
		}
		got, ok := groups[key]
		if !ok {
			t.Errorf("Insights pie category %s is not a Reports group", key)
			continue
		}
		wantAmount(t, "group spending vs Insights pie "+item.Name, got.Spending, item.Amount)
	}
	merchants, err := dash.TopMerchants(ctx, book, may1, jun1, 50)
	if err != nil {
		t.Fatal(err)
	}
	byMerchant, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: may1, To: jun1, Every: service.EveryMonth, GroupBy: service.ReportByMerchant})
	if err != nil {
		t.Fatal(err)
	}
	merchantGroups := reportGroups(byMerchant)
	for _, m := range merchants {
		got, ok := merchantGroups["merchant:"+m.Merchant]
		if !ok {
			t.Errorf("Insights top merchant %q is not a Reports group", m.Merchant)
			continue
		}
		wantAmount(t, "merchant "+m.Merchant+" spending", got.Spending, m.Amount)
		if got.Count != m.Count {
			t.Errorf("merchant %s count = %d, Insights = %d", m.Merchant, got.Count, m.Count)
		}
	}
	byAccount, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: may1, To: jun1, Every: service.EveryMonth, GroupBy: service.ReportByAccount})
	if err != nil {
		t.Fatal(err)
	}
	if len(byAccount.Groups) != 1 || byAccount.Groups[0].Key != fmt.Sprintf("account:%d", checkingID) {
		t.Fatalf("account groups = %+v, want only the checking account", byAccount.Groups)
	}
	wantAmount(t, "account income", byAccount.Groups[0].Income, "8450")
	wantAmount(t, "account spending", byAccount.Groups[0].Spending, "1160")
	if byAccount.Groups[0].Count != 10 {
		t.Errorf("account count = %d, want 10", byAccount.Groups[0].Count)
	}

	// Trend buckets agree with Insights cash flow for every interval.
	spans := []service.Span{
		{From: may1, To: jun1, Every: service.EveryDay},
		{From: may1, To: day(15), Every: service.EveryWeek},
		{From: may1, To: jun1, Every: service.EveryMonth},
		{From: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), To: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), Every: service.EveryQuarter},
	}
	for _, span := range spans {
		steps, err := dash.CashFlow(ctx, book, span)
		if err != nil {
			t.Fatalf("%s cash flow: %v", span.Every, err)
		}
		got, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: span.From, To: span.To, Every: span.Every})
		if err != nil {
			t.Fatalf("%s summary: %v", span.Every, err)
		}
		if len(got.Trend) != len(steps) {
			t.Fatalf("%s: %d buckets, Insights has %d", span.Every, len(got.Trend), len(steps))
		}
		for i, step := range steps {
			b := got.Trend[i]
			if b.From != step.From || b.To != step.To {
				t.Errorf("%s bucket %d days = %s..%s, Insights = %s..%s", span.Every, i, b.From, b.To, step.From, step.To)
			}
			wantAmount(t, span.Every+" bucket income", b.Income, step.Inflow)
			wantAmount(t, span.Every+" bucket spending", b.Spending, step.Outflow)
			wantAmount(t, span.Every+" bucket net", b.Net, step.Net)
			if b.IncomeComplete && b.SpendingComplete != step.Complete {
				t.Errorf("%s bucket %d complete = %v/%v, Insights = %v", span.Every, i, b.IncomeComplete, b.SpendingComplete, step.Complete)
			}
		}
	}
	// The next day belongs to the next range only.
	june, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: jun1, To: time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC), Every: service.EveryMonth})
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "June spending", june.Spending, "123")
	if june.Count != 1 || len(june.Groups) != 1 || june.Groups[0].Name != "Report Groceries" {
		t.Errorf("June summary = %+v, want only the June 1 Groceries charge", june)
	}
	// A week starts on Sunday even when the span starts on a Friday.
	week, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: may1, To: day(15), Every: service.EveryWeek})
	if err != nil {
		t.Fatal(err)
	}
	if week.Trend[0].From != "2026-05-01" || week.Trend[0].To != "2026-05-03" || week.Trend[1].From != "2026-05-03" || week.Trend[1].To != "2026-05-10" {
		t.Errorf("week buckets = %s..%s, %s..%s; want Sunday May 3 split", week.Trend[0].From, week.Trend[0].To, week.Trend[1].From, week.Trend[1].To)
	}
	// One daily bucket carries only that day's split lines, and one monthly
	// bucket's parts add up to its groups.
	daily, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: may1, To: jun1, Every: service.EveryDay})
	if err != nil {
		t.Fatal(err)
	}
	if len(daily.Trend) != 31 {
		t.Fatalf("daily buckets = %d, want 31", len(daily.Trend))
	}
	may6 := daily.Trend[5]
	if may6.From != "2026-05-06" || may6.To != "2026-05-07" {
		t.Errorf("May 6 bucket = %s..%s", may6.From, may6.To)
	}
	wantAmount(t, "May 6 spending", may6.Spending, "400")
	wantAmount(t, "May 6 net", may6.Net, "-400")
	if p, ok := reportPart(may6, fmt.Sprintf("category:%d", groceries.ID)); !ok {
		t.Errorf("May 6 has no Groceries part")
	} else {
		wantAmount(t, "May 6 Groceries part", p.Spending, "320")
	}
	if p, ok := reportPart(may6, fmt.Sprintf("category:%d", dining.ID)); !ok {
		t.Errorf("May 6 has no Dining part")
	} else {
		wantAmount(t, "May 6 Dining part", p.Spending, "80")
	}
	month := sum.Trend[0]
	for _, g := range sum.Groups {
		p, ok := reportPart(month, g.Key)
		if !ok {
			t.Errorf("monthly bucket has no part for group %s", g.Key)
			continue
		}
		wantAmount(t, "part "+g.Key+" income", p.Income, g.Income)
		wantAmount(t, "part "+g.Key+" spending", p.Spending, g.Spending)
	}
	if len(month.Parts) != len(sum.Groups) {
		t.Errorf("monthly parts = %d, groups = %d", len(month.Parts), len(sum.Groups))
	}
}

// TestReportsSummary_FiltersUnionWithinAndIntersectAcross checks category,
// account, merchant and tag filters. A split's other allocation never comes
// along, and an original transaction with two matched splits counts once.
func TestReportsSummary_FiltersUnionWithinAndIntersectAcross(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	second := reportAccount(t, g, userID, "Second checking", "checking", "USD")
	otherUser := seedTestUser(t, g)
	other := reportAccount(t, g, otherUser, "Other checking", "checking", "USD")

	groceries := reportCategory(t, g, "Filter Groceries", "filter-groceries", "#6599ed")
	dining := reportCategory(t, g, "Filter Dining", "filter-dining", "#f6a451")
	shopping := reportCategory(t, g, "Filter Shopping", "filter-shopping", "#df79a1")

	day := time.Date(2026, 5, 6, 0, 0, 0, 0, time.UTC)
	from, to := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	seed := func(user, account int64, category *int64, merchant string, amount string, tags ...string) *model.Transaction {
		return reportTxn(t, g, &model.Transaction{UserID: user, AccountID: account, CategoryID: category,
			MerchantName: &merchant, Amount: decimal.RequireFromString(amount), TransactionDate: day, Tags: model.Tags(tags)})
	}
	green := seed(userID, checkingID, &groceries.ID, "Green Market", "-400", "trip")
	fresh := seed(userID, checkingID, &groceries.ID, "Fresh Farm", "-240")
	corner := seed(userID, second.ID, &groceries.ID, "Corner Market", "-100", "trip")
	nori := seed(userID, checkingID, &dining.ID, "Nori House", "-180", "weekend")
	bank := seed(userID, checkingID, nil, "Bank credit", "850")
	stone := seed(userID, checkingID, &shopping.ID, "Stone Goods", "-460", "trip")
	seed(otherUser, other.ID, &groceries.ID, "Other Mart", "-777", "trip")
	txRepo := repository.NewTransactionRepository(g)
	if err := txRepo.ReplaceSplits(ctx, userID, green.ID, []model.TransactionSplit{
		{CategoryID: &groceries.ID, Amount: decimal.NewFromInt(-320)},
		{CategoryID: &dining.ID, Amount: decimal.NewFromInt(-80)},
	}); err != nil {
		t.Fatal(err)
	}
	_ = fresh
	_ = corner
	_ = nori
	_ = bank
	_ = stone

	cases := []struct {
		name          string
		filter        service.ReportFilter
		income, spend string
		count         int64
		keys          []string
		spendingByKey map[string]string
	}{
		{name: "no filter", filter: service.ReportFilter{}, income: "850", spend: "1380", count: 6,
			keys: []string{fmt.Sprintf("category:%d", dining.ID), fmt.Sprintf("category:%d", groceries.ID), "category:none", fmt.Sprintf("category:%d", shopping.ID)}},
		{name: "categories union", filter: service.ReportFilter{CategoryIDs: []int64{groceries.ID, dining.ID}}, income: "0", spend: "920", count: 4,
			keys:          []string{fmt.Sprintf("category:%d", dining.ID), fmt.Sprintf("category:%d", groceries.ID)},
			spendingByKey: map[string]string{fmt.Sprintf("category:%d", groceries.ID): "660", fmt.Sprintf("category:%d", dining.ID): "260"}},
		{name: "groceries only", filter: service.ReportFilter{CategoryIDs: []int64{groceries.ID}}, income: "0", spend: "660", count: 3,
			keys: []string{fmt.Sprintf("category:%d", groceries.ID)}},
		{name: "dining only", filter: service.ReportFilter{CategoryIDs: []int64{dining.ID}}, income: "0", spend: "260", count: 2,
			keys: []string{fmt.Sprintf("category:%d", dining.ID)}},
		{name: "uncategorized only", filter: service.ReportFilter{Uncategorized: true}, income: "850", spend: "0", count: 1,
			keys: []string{"category:none"}},
		{name: "category union uncategorized", filter: service.ReportFilter{CategoryIDs: []int64{groceries.ID}, Uncategorized: true}, income: "850", spend: "660", count: 4,
			keys: []string{fmt.Sprintf("category:%d", groceries.ID), "category:none"}},
		{name: "merchant split lines", filter: service.ReportFilter{Merchants: []string{"Green Market"}}, income: "0", spend: "400", count: 1,
			keys:          []string{fmt.Sprintf("category:%d", dining.ID), fmt.Sprintf("category:%d", groceries.ID)},
			spendingByKey: map[string]string{fmt.Sprintf("category:%d", groceries.ID): "320", fmt.Sprintf("category:%d", dining.ID): "80"}},
		{name: "merchant intersects category without other split", filter: service.ReportFilter{Merchants: []string{"Green Market"}, CategoryIDs: []int64{groceries.ID}}, income: "0", spend: "320", count: 1,
			keys:          []string{fmt.Sprintf("category:%d", groceries.ID)},
			spendingByKey: map[string]string{fmt.Sprintf("category:%d", groceries.ID): "320"}},
		{name: "merchants union", filter: service.ReportFilter{Merchants: []string{"Green Market", "Nori House"}}, income: "0", spend: "580", count: 2,
			keys: []string{fmt.Sprintf("category:%d", dining.ID), fmt.Sprintf("category:%d", groceries.ID)}},
		{name: "one tag", filter: service.ReportFilter{Tags: []string{"trip"}}, income: "0", spend: "960", count: 3,
			keys: []string{fmt.Sprintf("category:%d", dining.ID), fmt.Sprintf("category:%d", groceries.ID), fmt.Sprintf("category:%d", shopping.ID)}},
		{name: "tags union", filter: service.ReportFilter{Tags: []string{"trip", "weekend"}}, income: "0", spend: "1140", count: 4,
			keys: []string{fmt.Sprintf("category:%d", dining.ID), fmt.Sprintf("category:%d", groceries.ID), fmt.Sprintf("category:%d", shopping.ID)}},
		{name: "tag intersects category", filter: service.ReportFilter{Tags: []string{"trip"}, CategoryIDs: []int64{groceries.ID}}, income: "0", spend: "420", count: 2,
			keys: []string{fmt.Sprintf("category:%d", groceries.ID)}},
		{name: "tag intersects dining part", filter: service.ReportFilter{Tags: []string{"trip"}, CategoryIDs: []int64{dining.ID}}, income: "0", spend: "80", count: 1,
			keys: []string{fmt.Sprintf("category:%d", dining.ID)}},
		{name: "tag intersects merchant", filter: service.ReportFilter{Tags: []string{"weekend"}, Merchants: []string{"Green Market"}}, income: "0", spend: "0", count: 0, keys: []string{}},
		{name: "second account", filter: service.ReportFilter{AccountIDs: []int64{second.ID}}, income: "0", spend: "100", count: 1,
			keys: []string{fmt.Sprintf("category:%d", groceries.ID)}},
		{name: "accounts union", filter: service.ReportFilter{AccountIDs: []int64{checkingID, second.ID}}, income: "850", spend: "1380", count: 6,
			keys: []string{fmt.Sprintf("category:%d", dining.ID), fmt.Sprintf("category:%d", groceries.ID), "category:none", fmt.Sprintf("category:%d", shopping.ID)}},
		{name: "another user's account matches nothing", filter: service.ReportFilter{AccountIDs: []int64{other.ID}}, income: "0", spend: "0", count: 0, keys: []string{}},
		{name: "another user's merchant matches nothing", filter: service.ReportFilter{Merchants: []string{"Other Mart"}}, income: "0", spend: "0", count: 0, keys: []string{}},
		{name: "account intersects category intersects tag", filter: service.ReportFilter{AccountIDs: []int64{checkingID}, CategoryIDs: []int64{groceries.ID}, Tags: []string{"trip"}}, income: "0", spend: "320", count: 1,
			keys: []string{fmt.Sprintf("category:%d", groceries.ID)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sum, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth, Filter: tc.filter})
			if err != nil {
				t.Fatalf("ReportsSummary: %v", err)
			}
			wantAmount(t, "income", sum.Income, tc.income)
			wantAmount(t, "spending", sum.Spending, tc.spend)
			wantAmount(t, "net", sum.Net, decimal.RequireFromString(tc.income).Sub(decimal.RequireFromString(tc.spend)).String())
			if sum.Count != tc.count {
				t.Errorf("count = %d, want %d", sum.Count, tc.count)
			}
			wantKeys := slices.Clone(tc.keys)
			slices.Sort(wantKeys)
			if got := reportKeys(sum); !slices.Equal(got, wantKeys) {
				t.Errorf("group keys = %v, want %v", got, wantKeys)
			}
			sumSpend, sumIncome := decimal.Zero, decimal.Zero
			for _, g := range sum.Groups {
				sumSpend = sumSpend.Add(decimal.RequireFromString(g.Spending))
				sumIncome = sumIncome.Add(decimal.RequireFromString(g.Income))
				if w, ok := tc.spendingByKey[g.Key]; ok {
					wantAmount(t, g.Key+" spending", g.Spending, w)
				}
			}
			if !sumSpend.Equal(decimal.RequireFromString(tc.spend)) || !sumIncome.Equal(decimal.RequireFromString(tc.income)) {
				t.Errorf("groups add up to income %s spending %s, want %s / %s", sumIncome, sumSpend, tc.income, tc.spend)
			}
			if len(sum.Trend) != 1 {
				t.Fatalf("trend buckets = %d, want 1", len(sum.Trend))
			}
			if len(sum.Trend[0].Parts) != len(tc.keys) {
				t.Errorf("trend parts = %d, groups = %d", len(sum.Trend[0].Parts), len(tc.keys))
			}
		})
	}
	// Both split allocations of one original belong to the matched categories
	// yet the original counts as one transaction in the summary, while each
	// group counts it once.
	both, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth,
		Filter: service.ReportFilter{CategoryIDs: []int64{groceries.ID, dining.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	groups := reportGroups(both)
	var groupCounts int64
	for _, g := range both.Groups {
		groupCounts += g.Count
	}
	if both.Count != 4 || groupCounts != 5 {
		t.Errorf("summary count = %d, group counts sum = %d; want 4 distinct originals and 5 group lines", both.Count, groupCounts)
	}
	if g := groups[fmt.Sprintf("category:%d", groceries.ID)]; g.Count != 3 {
		t.Errorf("Groceries count = %d, want 3 (split original + Fresh Farm + Corner Market)", g.Count)
	}
	if g := groups[fmt.Sprintf("category:%d", dining.ID)]; g.Count != 2 {
		t.Errorf("Dining count = %d, want 2 (split original + Nori House)", g.Count)
	}
}

// TestReportsSummary_RefundsSignsAndExclusions covers the rules of the
// shared spend_lines view: refunds net against spending, a negative salary
// lowers income, uncounted categories and non-flow rows are left out, card and
// loan unfiled credits do not count as income, and hiding is reversible.
func TestReportsSummary_RefundsSignsAndExclusions(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	card := reportAccount(t, g, userID, "Everyday Card", "credit_card", "USD")
	loan := reportAccount(t, g, userID, "Loan", "loan", "USD")
	shopping := reportCategory(t, g, "Refund Shopping", "refund-shopping", "#df79a1")
	dining := reportCategory(t, g, "Refund Dining", "refund-dining", "#f6a451")
	salary := reportIncomeCategory(t, g, "Refund Salary", "refund-salary", "#20b59b")
	transfer := categorySlugID(t, g, "transfer")
	transferChild := reportCategory(t, g, "Transfer sub", "refund-transfer-sub", "")
	if err := g.Model(&model.Category{}).Where("id = ?", transferChild.ID).Update("parent_id", transfer).Error; err != nil {
		t.Fatal(err)
	}
	buys := categorySlugID(t, g, "investment-buys")
	sells := categorySlugID(t, g, "investment-sells")
	dividends := categorySlugID(t, g, "dividends")

	from, to := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	day := func(d int) time.Time { return time.Date(2026, 9, d, 0, 0, 0, 0, time.UTC) }
	seed := func(account, category int64, merchant string, date time.Time, amount string, kind string) *model.Transaction {
		cat := category
		return reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: account, CategoryID: &cat,
			MerchantName: &merchant, Amount: decimal.RequireFromString(amount), TransactionDate: date, Kind: kind})
	}
	seed(checkingID, dining.ID, "Big dinner", day(5), "-4774", model.KindFlow)
	seed(checkingID, shopping.ID, "Shop A", day(6), "-80", model.KindFlow)
	seed(checkingID, shopping.ID, "Shop B", day(7), "-300", model.KindFlow)
	seed(checkingID, shopping.ID, "Refund", day(20), "750", model.KindFlow)
	seed(checkingID, salary.ID, "Payroll", day(1), "3400", model.KindFlow)
	seed(checkingID, salary.ID, "Payroll correction", day(7), "-200", model.KindFlow)
	seed(checkingID, transfer, "Savings", day(5), "-1200", model.KindFlow)
	seed(checkingID, transferChild.ID, "Moved to savings", day(6), "-333", model.KindFlow)
	seed(checkingID, buys, "Buy", day(24), "-900", model.KindFlow)
	seed(checkingID, sells, "Sell", day(25), "450", model.KindFlow)
	seed(checkingID, dividends, "Dividend", day(23), "300", model.KindFlow)
	seed(checkingID, shopping.ID, "Opening", day(1), "-5000", model.KindOpeningBalance)
	// Unfiled positive rows on a card and a loan are neither income nor spending.
	reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: card.ID, MerchantName: ptrStr("Card credit"),
		Amount: decimal.NewFromInt(75), TransactionDate: day(5)})
	reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: loan.ID, MerchantName: ptrStr("Loan credit"),
		Amount: decimal.NewFromInt(40), TransactionDate: day(5)})
	hidden := seed(checkingID, shopping.ID, "Hidden shop", day(8), "-999", model.KindFlow)
	now := time.Now().UTC()
	if err := g.Model(&model.Transaction{}).Where("id = ?", hidden.ID).Update("hidden_at", now).Error; err != nil {
		t.Fatal(err)
	}
	deleted := seed(checkingID, shopping.ID, "Deleted shop", day(9), "-888", model.KindFlow)
	if err := g.Delete(&model.Transaction{}, deleted.ID).Error; err != nil {
		t.Fatal(err)
	}

	q := service.ReportQuery{From: from, To: to, Every: service.EveryMonth}
	sum, err := dash.ReportsSummary(ctx, book, q)
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "income", sum.Income, "3500")
	wantAmount(t, "spending", sum.Spending, "4404")
	wantAmount(t, "net", sum.Net, "-904")
	if !sum.Complete || sum.Count != 7 {
		t.Errorf("complete = %v count = %d, want true and 7", sum.Complete, sum.Count)
	}
	// Insights reads the same lines by the same rule.
	flow, err := dash.CashFlow(ctx, book, service.Span{From: from, To: to, Every: service.EveryMonth})
	if err != nil || len(flow) != 1 {
		t.Fatalf("cash flow = %+v, %v; want one month", flow, err)
	}
	wantAmount(t, "Insights income", flow[0].Inflow, sum.Income)
	wantAmount(t, "Insights spending", flow[0].Outflow, sum.Spending)
	spent, err := dash.SpendByCategory(ctx, book, from, to)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range spent {
		if item.CategoryID != nil && *item.CategoryID == salary.ID {
			t.Errorf("Insights lists Salary as spending: %+v", item)
		}
	}
	groups := reportGroups(sum)
	if len(groups) != 4 {
		t.Errorf("groups = %v, want Dining, Shopping, Salary, Dividends only", reportKeys(sum))
	}
	shoppingGroup := groups[fmt.Sprintf("category:%d", shopping.ID)]
	wantAmount(t, "Shopping net refund", shoppingGroup.Spending, "-370")
	wantAmount(t, "Shopping refund income side", shoppingGroup.Income, "0")
	if shoppingGroup.Count != 3 {
		t.Errorf("Shopping count = %d, want 3", shoppingGroup.Count)
	}
	salaryGroup := groups[fmt.Sprintf("category:%d", salary.ID)]
	wantAmount(t, "Salary income", salaryGroup.Income, "3200")
	wantAmount(t, "Salary correction is no spending", salaryGroup.Spending, "0")
	if salaryGroup.Count != 2 {
		t.Errorf("Salary count = %d, want 2", salaryGroup.Count)
	}
	wantAmount(t, "Dividends income", groups[fmt.Sprintf("category:%d", dividends)].Income, "300")
	wantAmount(t, "Dining spending", groups[fmt.Sprintf("category:%d", dining.ID)].Spending, "4774")
	if _, ok := groups["category:none"]; ok {
		t.Errorf("unfiled card and loan credits must not create an Uncategorized group")
	}

	// Only Shopping: the pie would be all refund, so the signed amount stays.
	only, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth, Filter: service.ReportFilter{CategoryIDs: []int64{shopping.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "Shopping only spending", only.Spending, "-370")
	wantAmount(t, "Shopping only net", only.Net, "370")
	if len(only.Groups) != 1 || only.Groups[0].Key != fmt.Sprintf("category:%d", shopping.ID) || only.Count != 3 {
		t.Errorf("Shopping only = %+v", only)
	}

	// Hiding and unhiding the row moves the figures and restores them.
	if err := g.Model(&model.Transaction{}).Where("id = ?", hidden.ID).Update("hidden_at", nil).Error; err != nil {
		t.Fatal(err)
	}
	shown, err := dash.ReportsSummary(ctx, book, q)
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "unhidden spending", shown.Spending, "5403")
	wantAmount(t, "unhidden Shopping", reportGroups(shown)[fmt.Sprintf("category:%d", shopping.ID)].Spending, "629")
	if shown.Count != 8 {
		t.Errorf("unhidden count = %d, want 8", shown.Count)
	}
	if err := g.Model(&model.Transaction{}).Where("id = ?", hidden.ID).Update("hidden_at", now).Error; err != nil {
		t.Fatal(err)
	}
	restored, err := dash.ReportsSummary(ctx, book, q)
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "re-hidden spending", restored.Spending, "4404")
}

// TestReportsSummary_MissingExchangeRate checks that a line without the rate
// of its trade day is left out of converted totals, marks its side partial,
// and is listed in its own currency for a personal book.
func TestReportsSummary_MissingExchangeRate(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	euro := reportAccount(t, g, userID, "Euro checking", "checking", "EUR")
	eurID := testutil.LookupAssetID(t, g, "EUR", "fiat")
	usdID := testutil.LookupUSDAssetID(t, g)
	dining := reportCategory(t, g, "Missing Dining", "missing-dining", "#f6a451")

	from, to := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	seed := func(account int64, merchant string, d int, amount string) {
		reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: account, CategoryID: &dining.ID,
			MerchantName: &merchant, Amount: decimal.RequireFromString(amount), TransactionDate: time.Date(2026, 8, d, 0, 0, 0, 0, time.UTC)})
	}
	seed(euro.ID, "Le Jardin", 5, "-68") // no rate yet
	seed(euro.ID, "Bistro", 15, "-100")  // rate 1.2 on or after Aug 10
	seed(checkingID, "Cafe", 15, "-50")  // USD book currency
	insertNetWorthPrice(t, g, eurID, usdID, "1.2", time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC))

	q := service.ReportQuery{From: from, To: to, Every: service.EveryMonth}
	sum, err := dash.ReportsSummary(ctx, book, q)
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "income", sum.Income, "0")
	wantAmount(t, "converted spending excludes unpriced", sum.Spending, "170")
	wantAmount(t, "net", sum.Net, "-170")
	if !sum.IncomeComplete || sum.SpendingComplete || sum.Complete {
		t.Errorf("complete flags = %v/%v/%v, want true/false/false", sum.IncomeComplete, sum.SpendingComplete, sum.Complete)
	}
	if sum.Count != 2 {
		t.Errorf("count = %d, want 2 priced transactions", sum.Count)
	}
	if len(sum.Missing) != 1 {
		t.Fatalf("missing = %+v, want one currency", sum.Missing)
	}
	m := sum.Missing[0]
	if m.Currency != "EUR" || m.Count != 1 {
		t.Errorf("missing = %+v, want EUR count 1", m)
	}
	wantAmount(t, "missing original income", m.Income, "0")
	wantAmount(t, "missing original spending", m.Spending, "68")
	group := reportGroups(sum)[fmt.Sprintf("category:%d", dining.ID)]
	wantAmount(t, "Dining converted spending", group.Spending, "170")
	if group.SpendingComplete || !group.IncomeComplete || group.Count != 2 {
		t.Errorf("Dining group = %+v, want partial spending and count 2", group)
	}
	b := sum.Trend[0]
	if !b.IncomeComplete || b.SpendingComplete {
		t.Errorf("trend flags = %v/%v, want true/false", b.IncomeComplete, b.SpendingComplete)
	}
	wantAmount(t, "trend spending", b.Spending, "170")
	if p, ok := reportPart(b, group.Key); !ok || p.SpendingComplete {
		t.Errorf("Dining trend part = %+v (found %v), want partial", p, ok)
	}

	// Once the rate exists on the trade day too, everything is converted.
	insertNetWorthPrice(t, g, eurID, usdID, "1.25", time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC))
	full, err := dash.ReportsSummary(ctx, book, q)
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "fully converted spending", full.Spending, "255") // 68*1.25 + 100*1.2 + 50
	if !full.Complete || !full.IncomeComplete || !full.SpendingComplete || len(full.Missing) != 0 || full.Count != 3 {
		t.Errorf("fully priced summary: complete %v/%v/%v missing %+v count %d", full.Complete, full.IncomeComplete, full.SpendingComplete, full.Missing, full.Count)
	}
}

func TestReportsSummary_Validation(t *testing.T) {
	dash, userID, _, _ := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	from, to := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	bad := []service.ReportQuery{
		{From: from, To: to, Every: ""},
		{From: from, To: to, Every: "year"},
		{From: from, To: to, Every: service.EveryTotal},
		{From: from, To: to, Every: service.EveryMonth, GroupBy: "tag"},
		{From: to, To: from, Every: service.EveryMonth},
		{From: from, To: from, Every: service.EveryDay},
		{From: time.Time{}, To: to, Every: service.EveryMonth},
		{From: from, To: time.Time{}, Every: service.EveryMonth},
		{From: time.Time{}, To: time.Time{}, Every: service.EveryDay},
	}
	for _, q := range bad {
		_, err := dash.ReportsSummary(ctx, book, q)
		if _, ok := errors.AsType[*service.InputError](err); !ok {
			t.Errorf("query %+v: err = %v, want InputError", q, err)
		}
	}
	ok, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth})
	if err != nil {
		t.Fatal(err)
	}
	if ok.GroupBy != service.ReportByCategory {
		t.Errorf("default group_by = %q, want category", ok.GroupBy)
	}
	// Empty books still have a complete zero summary and the full bucket list.
	if ok.Income != "0" || ok.Spending != "0" || ok.Net != "0" || !ok.Complete || ok.Count != 0 || len(ok.Groups) != 0 || len(ok.Trend) != 1 || ok.HistoryFrom != nil || ok.FlowsFrom != nil {
		t.Errorf("empty summary = %+v", ok)
	}
}

// TestReportsSummary_ThreeYearsByDayKeepsRangeAndGranularity is the
// regression for a 3Y range switched by hand to Day: more buckets than the
// Insights cap must still return the whole summary in the chosen steps.
func TestReportsSummary_ThreeYearsByDayKeepsRangeAndGranularity(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	groceries := reportCategory(t, g, "Three Year Groceries", "three-year-groceries", "#6599ed")
	transfer := categorySlugID(t, g, "transfer")
	seed := func(date time.Time, category *int64, merchant, amount string) {
		reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: checkingID, CategoryID: category,
			MerchantName: &merchant, Amount: decimal.RequireFromString(amount), TransactionDate: date})
	}
	seed(time.Date(2024, 3, 10, 0, 0, 0, 0, time.UTC), &groceries.ID, "Early shop", "-100")
	seed(time.Date(2025, 6, 15, 0, 0, 0, 0, time.UTC), nil, "Bank credit", "250")
	seed(time.Date(2025, 6, 16, 0, 0, 0, 0, time.UTC), &transfer, "Savings", "-500")
	seed(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC), &groceries.ID, "Late shop", "-50")

	// The days of 3Y in December 2026: 2024-01-01 up to 2026-12-28 (exclusive).
	from, to := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	days := int(to.Sub(from) / (24 * time.Hour))
	if days <= 500 {
		t.Fatalf("fixture bug: 3Y has %d days, want more than the Insights cap of 500", days)
	}
	sum, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryDay})
	if err != nil {
		t.Fatalf("3Y by day: %v", err)
	}
	if sum.From != "2024-01-01" || sum.To != "2026-12-28" || sum.Every != "day" || len(sum.Trend) != days {
		t.Errorf("3Y by day header = %s..%s every %s with %d buckets, want %d day buckets", sum.From, sum.To, sum.Every, len(sum.Trend), days)
	}
	wantAmount(t, "3Y income", sum.Income, "250")
	wantAmount(t, "3Y spending", sum.Spending, "150")
	wantAmount(t, "3Y net", sum.Net, "100")
	if !sum.Complete || sum.Count != 3 {
		t.Errorf("3Y complete = %v count = %d, want true and 3 priced transactions", sum.Complete, sum.Count)
	}
	if got := sum.Trend[0]; got.From != "2024-01-01" || got.To != "2024-01-02" {
		t.Errorf("first day bucket = %s..%s", got.From, got.To)
	}
	if got := sum.Trend[len(sum.Trend)-1]; got.From != "2026-12-27" || got.To != "2026-12-28" {
		t.Errorf("last day bucket = %s..%s", got.From, got.To)
	}
	byDay := map[string]service.ReportTrendBucket{}
	for _, b := range sum.Trend {
		byDay[b.From] = b
	}
	if b, ok := byDay["2024-03-10"]; !ok {
		t.Errorf("no bucket for 2024-03-10")
	} else {
		wantAmount(t, "2024-03-10 spending", b.Spending, "100")
	}
	if b, ok := byDay["2025-06-15"]; !ok {
		t.Errorf("no bucket for 2025-06-15")
	} else {
		wantAmount(t, "2025-06-15 income", b.Income, "250")
	}
	if b, ok := byDay["2025-06-16"]; !ok || b.Income != "0" || b.Spending != "0" {
		t.Errorf("transfer-only day bucket = %+v (found %v), want zero", b, ok)
	}
	if b, ok := byDay["2026-12-20"]; !ok {
		t.Errorf("no bucket for 2026-12-20")
	} else {
		wantAmount(t, "2026-12-20 spending", b.Spending, "50")
	}
	// Insights keeps its own chart cap; only Reports lifts it.
	if _, err := dash.CashFlow(ctx, book, service.Span{From: from, To: to, Every: service.EveryDay}); err == nil {
		t.Errorf("Insights CashFlow accepted %d day buckets, want its existing cap kept", days)
	} else if _, ok := errors.AsType[*service.InputError](err); !ok {
		t.Errorf("Insights CashFlow err = %v, want InputError", err)
	}
}

// TestReportsSummary_MissingDatesAreRejected checks that a missing day never
// stands for the year 1, before any bucket or query work.
func TestReportsSummary_MissingDatesAreRejected(t *testing.T) {
	dash, userID, _, _ := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	to := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	from := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, q := range []service.ReportQuery{
		{From: time.Time{}, To: to, Every: service.EveryQuarter},
		{From: from, To: time.Time{}, Every: service.EveryQuarter},
		{From: time.Time{}, To: time.Time{}, Every: service.EveryQuarter},
		{From: time.Time{}, To: to, Every: service.EveryDay},
	} {
		if _, err := dash.ReportsSummary(ctx, book, q); err == nil {
			t.Errorf("query %+v: accepted, want InputError", q)
		} else if _, ok := errors.AsType[*service.InputError](err); !ok {
			t.Errorf("query %+v: err = %v, want InputError", q, err)
		}
	}
}

// TestReportsSummary_CustomLongRangeDayFallsBackToWeek reproduces Custom
// 2015-01-01 to 2026-12-31 chosen by Day: the response succeeds, keeps the
// full range, reports the actual weekly interval, has no gap or overlap, and
// matches a direct weekly query for totals, groups and trend. Shortening the
// range lets Day be honored again.
func TestReportsSummary_CustomLongRangeDayFallsBackToWeek(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	groceries := reportCategory(t, g, "Long Groceries", "long-groceries", "#6599ed")
	salary := reportIncomeCategory(t, g, "Long Salary", "long-salary", "#20b59b")
	from, to := time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	seed := func(date time.Time, category *int64, merchant, amount string) {
		reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: checkingID, CategoryID: category,
			MerchantName: &merchant, Amount: decimal.RequireFromString(amount), TransactionDate: date})
	}
	seed(time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC), &salary.ID, "First Payroll", "2500")
	seed(time.Date(2020, 6, 14, 0, 0, 0, 0, time.UTC), &groceries.ID, "Mid Market", "-150")
	seed(time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC), &groceries.ID, "New Year Shop", "-400")

	sum, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryDay})
	if err != nil {
		t.Fatalf("Custom 2015..2026 by day: %v", err)
	}
	if sum.From != "2015-01-01" || sum.To != "2027-01-01" || sum.Every != service.EveryWeek {
		t.Fatalf("Custom long range header = %s..%s every %s, want full range every week", sum.From, sum.To, sum.Every)
	}
	wantAmount(t, "long income", sum.Income, "2500")
	wantAmount(t, "long spending", sum.Spending, "550")
	wantAmount(t, "long net", sum.Net, "1950")
	if sum.Count != 3 || len(sum.Groups) != 2 {
		t.Errorf("long summary count %d groups %+v", sum.Count, sum.Groups)
	}
	if len(sum.Trend) == 0 || len(sum.Trend) > 4000 {
		t.Fatalf("long trend has %d buckets, want 1..4000", len(sum.Trend))
	}
	if b := sum.Trend[0]; b.From != "2015-01-01" || b.To != "2015-01-04" {
		t.Errorf("first week bucket = %s..%s, want the partial week 2015-01-01..2015-01-04", b.From, b.To)
	}
	if b := sum.Trend[len(sum.Trend)-1]; b.From != "2026-12-27" || b.To != "2027-01-01" {
		t.Errorf("last week bucket = %s..%s, want the partial week 2026-12-27..2027-01-01", b.From, b.To)
	}
	trendIncome, trendSpending := decimal.Zero, decimal.Zero
	for i, b := range sum.Trend {
		if i > 0 && b.From != sum.Trend[i-1].To {
			t.Errorf("week buckets %d and %d are not contiguous: %s then %s..%s", i-1, i, sum.Trend[i-1].To, b.From, b.To)
		}
		partIncome, partSpending := decimal.Zero, decimal.Zero
		for _, p := range b.Parts {
			partIncome = partIncome.Add(decimal.RequireFromString(p.Income))
			partSpending = partSpending.Add(decimal.RequireFromString(p.Spending))
		}
		if !partIncome.Equal(decimal.RequireFromString(b.Income)) || !partSpending.Equal(decimal.RequireFromString(b.Spending)) {
			t.Errorf("bucket %s..%s parts do not add up: %+v", b.From, b.To, b.Parts)
		}
		trendIncome = trendIncome.Add(decimal.RequireFromString(b.Income))
		trendSpending = trendSpending.Add(decimal.RequireFromString(b.Spending))
	}
	wantAmount(t, "trend income sum", trendIncome.String(), sum.Income)
	wantAmount(t, "trend spending sum", trendSpending.String(), sum.Spending)

	direct, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryWeek})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sum, direct) {
		t.Errorf("day fallback differs from direct weekly query:\nfallback %+v\ndirect   %+v", sum, direct)
	}

	// A filter keeps working with the coarser interval and full range.
	filter := service.ReportFilter{CategoryIDs: []int64{groceries.ID}}
	filtered, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryDay, Filter: filter})
	if err != nil {
		t.Fatalf("filtered Custom long range by day: %v", err)
	}
	if filtered.From != "2015-01-01" || filtered.To != "2027-01-01" || filtered.Every != service.EveryWeek || len(filtered.Groups) != 1 {
		t.Errorf("filtered long range header = %s..%s every %s groups %+v", filtered.From, filtered.To, filtered.Every, filtered.Groups)
	}
	wantAmount(t, "filtered long income", filtered.Income, "0")
	wantAmount(t, "filtered long spending", filtered.Spending, "550")
	filteredWeek, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryWeek, Filter: filter})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(filtered, filteredWeek) {
		t.Errorf("filtered day fallback differs from filtered direct weekly query:\nfallback %+v\ndirect   %+v", filtered, filteredWeek)
	}

	shortFrom, shortTo := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	short, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: shortFrom, To: shortTo, Every: service.EveryDay})
	if err != nil {
		t.Fatalf("short range by day: %v", err)
	}
	if short.Every != service.EveryDay || short.From != "2026-10-01" || short.To != "2027-01-01" || len(short.Trend) != 92 {
		t.Errorf("short range header = %s..%s every %s with %d buckets, want 92 day buckets", short.From, short.To, short.Every, len(short.Trend))
	}
}

// TestReportsSummary_ExtremeRangeBecomesWholeRangeTotal checks that even a
// range too long for quarterly buckets stays bounded, keeps its totals and
// groups, and marks the single trend bucket as the whole range. A 27-year
// range chosen by Day still picks weekly (the finest coarser interval that
// fits), and All time at quarterly stays quarterly.
func TestReportsSummary_ExtremeRangeBecomesWholeRangeTotal(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	groceries := reportCategory(t, g, "Extreme Groceries", "extreme-groceries", "#6599ed")
	salary := reportIncomeCategory(t, g, "Extreme Salary", "extreme-salary", "#20b59b")
	seed := func(date time.Time, category *int64, merchant, amount string) {
		reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: checkingID, CategoryID: category,
			MerchantName: &merchant, Amount: decimal.RequireFromString(amount), TransactionDate: date})
	}
	from, to := time.Date(1000, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(3000, 1, 1, 0, 0, 0, 0, time.UTC)
	seed(time.Date(1000, 1, 1, 0, 0, 0, 0, time.UTC), &salary.ID, "Ancient Payroll", "300")
	seed(time.Date(2999, 12, 31, 0, 0, 0, 0, time.UTC), &groceries.ID, "Future Shop", "-120")

	for _, every := range []string{service.EveryDay, service.EveryWeek, service.EveryMonth, service.EveryQuarter} {
		sum, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: every})
		if err != nil {
			t.Fatalf("extreme range by %s: %v", every, err)
		}
		if sum.From != "1000-01-01" || sum.To != "3000-01-01" || sum.Every != service.EveryTotal {
			t.Errorf("%s extreme header = %s..%s every %s, want full range every %s", every, sum.From, sum.To, sum.Every, service.EveryTotal)
		}
		wantAmount(t, every+" extreme income", sum.Income, "300")
		wantAmount(t, every+" extreme spending", sum.Spending, "120")
		wantAmount(t, every+" extreme net", sum.Net, "180")
		if sum.Count != 2 || len(sum.Groups) != 2 || len(sum.Trend) != 1 {
			t.Fatalf("%s extreme summary count %d groups %d trend %d, want 2, 2 and one whole-range bucket", every, sum.Count, len(sum.Groups), len(sum.Trend))
		}
		b := sum.Trend[0]
		if b.From != "1000-01-01" || b.To != "3000-01-01" {
			t.Errorf("%s whole-range bucket = %s..%s, want 1000-01-01..3000-01-01", every, b.From, b.To)
		}
		wantAmount(t, every+" bucket income", b.Income, "300")
		wantAmount(t, every+" bucket spending", b.Spending, "120")
		wantAmount(t, every+" bucket net", b.Net, "180")
		if len(b.Parts) != 2 {
			t.Errorf("%s whole-range bucket parts = %+v, want both groups", every, b.Parts)
		}
	}

	// 27 years by day: weekly is the finest coarser interval under 4000 points.
	longFrom, longTo := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	auto, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: longFrom, To: longTo, Every: service.EveryDay})
	if err != nil {
		t.Fatal(err)
	}
	if auto.From != "2000-01-01" || auto.To != "2026-12-28" || auto.Every != service.EveryWeek || len(auto.Trend) == 0 || len(auto.Trend) > 4000 {
		t.Errorf("27 years by day header = %s..%s every %s buckets %d, want >=1 <=4000 weekly buckets", auto.From, auto.To, auto.Every, len(auto.Trend))
	}
	allTime, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: longFrom, To: longTo, Every: service.EveryQuarter})
	if err != nil {
		t.Fatalf("All time quarterly: %v", err)
	}
	if allTime.From != "2000-01-01" || allTime.To != "2026-12-28" || allTime.Every != service.EveryQuarter || len(allTime.Trend) == 0 {
		t.Errorf("All time quarterly header = %s..%s every %s buckets %d", allTime.From, allTime.To, allTime.Every, len(allTime.Trend))
	}
}

// TestReportsSummary_CoverageFollowsReportRules checks that flows_from starts
// at the first visible income or spending line of the summary (not a transfer
// or zero row) and history_from at the first visible ledger entry, while
// Insights keeps its earlier raw dates.
func TestReportsSummary_CoverageFollowsReportRules(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	groceries := reportCategory(t, g, "Coverage Groceries", "coverage-groceries", "#6599ed")
	transfer := categorySlugID(t, g, "transfer")
	on := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	seed := func(date time.Time, category *int64, merchant, amount string) *model.Transaction {
		return reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: checkingID, CategoryID: category,
			MerchantName: &merchant, Amount: decimal.RequireFromString(amount), TransactionDate: date})
	}
	now := time.Now().UTC()
	hiddenEarly := seed(on(2025, time.December, 20), &groceries.ID, "Hidden early", "-10")
	if err := g.Model(&model.Transaction{}).Where("id = ?", hiddenEarly.ID).Update("hidden_at", now).Error; err != nil {
		t.Fatal(err)
	}
	seed(on(2026, time.January, 5), &groceries.ID, "Zero row", "0")
	seed(on(2026, time.January, 15), &transfer, "Savings move", "-500")
	firstSpend := seed(on(2026, time.February, 5), &groceries.ID, "First shop", "-40")
	seed(on(2026, time.February, 10), nil, "First income", "100")

	q := service.ReportQuery{From: on(2026, time.January, 1), To: on(2026, time.March, 1), Every: service.EveryMonth}
	sum, err := dash.ReportsSummary(ctx, book, q)
	if err != nil {
		t.Fatal(err)
	}
	if sum.FlowsFrom == nil || *sum.FlowsFrom != "2026-02-05" {
		t.Errorf("flows_from = %v, want 2026-02-05 (not hidden Dec, zero Jan 5 or transfer Jan 15)", sum.FlowsFrom)
	}
	if sum.HistoryFrom == nil || *sum.HistoryFrom != "2026-01-05" {
		t.Errorf("history_from = %v, want 2026-01-05 (hidden Dec excluded, visible zero ledger row kept)", sum.HistoryFrom)
	}
	wantAmount(t, "income", sum.Income, "100")
	wantAmount(t, "spending", sum.Spending, "40")
	wantAmount(t, "net", sum.Net, "60")

	// Hiding the first visible spending row moves flows_from to the next one;
	// the ledger still starts at the visible zero row.
	if err := g.Model(&model.Transaction{}).Where("id = ?", firstSpend.ID).Update("hidden_at", now).Error; err != nil {
		t.Fatal(err)
	}
	hiddenFirst, err := dash.ReportsSummary(ctx, book, q)
	if err != nil {
		t.Fatal(err)
	}
	if hiddenFirst.FlowsFrom == nil || *hiddenFirst.FlowsFrom != "2026-02-10" {
		t.Errorf("flows_from after hiding first spend = %v, want 2026-02-10", hiddenFirst.FlowsFrom)
	}
	if hiddenFirst.HistoryFrom == nil || *hiddenFirst.HistoryFrom != "2026-01-05" {
		t.Errorf("history_from after hiding first spend = %v, want 2026-01-05", hiddenFirst.HistoryFrom)
	}
	if err := g.Model(&model.Transaction{}).Where("id = ?", firstSpend.ID).Update("hidden_at", nil).Error; err != nil {
		t.Fatal(err)
	}

	// Insights is untouched: the hidden December flow still starts both dates.
	dash.SetClock(func() time.Time { return on(2026, time.February, 15).Add(12 * time.Hour) })
	insights, err := dash.Summarize(ctx, book, service.PeriodCurrentMonth)
	if err != nil {
		t.Fatal(err)
	}
	if insights.FlowsFrom == nil || *insights.FlowsFrom != "2025-12-20" {
		t.Errorf("Insights flows_from = %v, want its existing 2025-12-20", insights.FlowsFrom)
	}
	if insights.HistoryFrom == nil || *insights.HistoryFrom != "2025-12-20" {
		t.Errorf("Insights history_from = %v, want its existing 2025-12-20", insights.HistoryFrom)
	}
}
