package service_test

import (
	"context"
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func reportSummaryGroup(t *testing.T, sum *service.ReportSummary, key string) service.ReportGroup {
	t.Helper()
	for _, g := range sum.Groups {
		if g.Key == key {
			return g
		}
	}
	t.Fatalf("summary has no group %q; groups: %v", key, reportKeys(sum))
	return service.ReportGroup{}
}

// collectReportTransactions reads every page of one detail selection with the
// given page size, checks the page envelope, and returns the rows and their sum.
func collectReportTransactions(t *testing.T, dash *service.DashboardService, book repository.Book, q service.ReportDetailQuery, pageSize int) ([]service.ReportTransaction, service.ReportDetails, decimal.Decimal) {
	t.Helper()
	ctx := context.Background()
	var all []service.ReportTransaction
	var first service.ReportDetails
	sum := decimal.Zero
	q.Limit = pageSize
	for offset, pages := 0, 0; ; pages++ {
		if pages > 100 {
			t.Fatalf("pagination did not finish: %d rows of %d", len(all), first.Total)
		}
		q.Offset = offset
		page, err := dash.ReportsTransactions(ctx, book, q)
		if err != nil {
			t.Fatalf("ReportsTransactions offset %d: %v", offset, err)
		}
		if page.Limit != pageSize || page.Offset != offset || len(page.Data) > pageSize {
			t.Errorf("page envelope limit %d offset %d rows %d, want limit %d offset %d", page.Limit, page.Offset, len(page.Data), pageSize, offset)
		}
		if offset == 0 {
			first = *page
		} else if page.Total != first.Total || page.AmountTotal != first.AmountTotal {
			t.Errorf("page at offset %d changed totals: total %d/%d amount %s/%s", offset, page.Total, first.Total, page.AmountTotal, first.AmountTotal)
		}
		for _, row := range page.Data {
			value, err := decimal.NewFromString(row.Amount)
			if err != nil {
				t.Fatalf("row amount %q: %v", row.Amount, err)
			}
			sum = sum.Add(value)
			all = append(all, row)
		}
		offset += len(page.Data)
		if len(page.Data) == 0 || int64(offset) >= page.Total {
			break
		}
	}
	if int64(len(all)) != first.Total {
		t.Errorf("collected %d rows, total says %d", len(all), first.Total)
	}
	wantAmount(t, "sum of page amounts vs amount_total", sum.String(), first.AmountTotal)
	return all, first, sum
}

func serviceDate(t *testing.T, value string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, value)
	if err != nil {
		t.Fatalf("bad date %q: %v", value, err)
	}
	return d
}

func reportRowsByMerchant(rows []service.ReportTransaction) map[string]service.ReportTransaction {
	out := make(map[string]service.ReportTransaction, len(rows))
	for _, row := range rows {
		out[row.Merchant] = row
	}
	return out
}

// TestReportsTransactions_MatchesSummarySelectionAcrossPages walks income,
// spending and net detail over several pages and checks that the same filter,
// direction and group key yield exactly the selected summary value. A split's
// other category never comes along.
func TestReportsTransactions_MatchesSummarySelectionAcrossPages(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	second := reportAccount(t, g, userID, "Second checking", "checking", "USD")
	groceries := reportCategory(t, g, "Detail Groceries", "detail-groceries", "#6599ed")
	dining := reportCategory(t, g, "Detail Dining", "detail-dining", "#f6a451")
	shopping := reportCategory(t, g, "Detail Shopping", "detail-shopping", "#df79a1")
	salary := reportIncomeCategory(t, g, "Detail Salary", "detail-salary", "#20b59b")
	transfer := categorySlugID(t, g, "transfer")
	from, to := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	day := func(d int) time.Time { return time.Date(2026, 5, d, 0, 0, 0, 0, time.UTC) }
	seed := func(account int64, category *int64, merchant string, d int, amount string, tags ...string) *model.Transaction {
		return reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: account, CategoryID: category,
			MerchantName: &merchant, Amount: decimal.RequireFromString(amount), TransactionDate: day(d), Tags: model.Tags(tags)})
	}
	green := seed(checkingID, &groceries.ID, "Green Market", 6, "-400", "trip")
	seed(checkingID, &groceries.ID, "Fresh Farm", 12, "-240")
	seed(second.ID, &groceries.ID, "Corner Market", 14, "-100", "trip")
	seed(checkingID, &dining.ID, "Nori House", 8, "-180", "weekend")
	seed(checkingID, &shopping.ID, "Shop A", 16, "-80")
	seed(checkingID, &shopping.ID, "Shop B", 17, "-300")
	seed(checkingID, &shopping.ID, "Shop Refund", 20, "750")
	seed(checkingID, &salary.ID, "Payroll", 1, "3400")
	seed(checkingID, &salary.ID, "Payroll correction", 7, "-200")
	seed(checkingID, nil, "Bank credit", 3, "850", "trip")
	seed(checkingID, &transfer, "Savings move", 5, "-1200")
	hidden := seed(checkingID, &groceries.ID, "Hidden shop", 9, "-999")
	if err := g.Model(&model.Transaction{}).Where("id = ?", hidden.ID).Update("hidden_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	txRepo := repository.NewTransactionRepository(g)
	if err := txRepo.ReplaceSplits(ctx, userID, green.ID, []model.TransactionSplit{
		{CategoryID: &groceries.ID, Amount: decimal.NewFromInt(-320)},
		{CategoryID: &dining.ID, Amount: decimal.NewFromInt(-80)},
	}); err != nil {
		t.Fatal(err)
	}
	base := service.ReportQuery{From: from, To: to, Every: service.EveryMonth}
	sum, err := dash.ReportsSummary(ctx, book, base)
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "summary income", sum.Income, "4250")
	wantAmount(t, "summary spending", sum.Spending, "750")
	wantAmount(t, "summary net", sum.Net, "3500")
	groceriesKey, diningKey := "category:"+decimal.NewFromInt(groceries.ID).String(), "category:"+decimal.NewFromInt(dining.ID).String()
	shoppingKey, salaryKey := "category:"+decimal.NewFromInt(shopping.ID).String(), "category:"+decimal.NewFromInt(salary.ID).String()
	accountKey := "account:" + decimal.NewFromInt(second.ID).String()

	t.Run("whole spending over several pages", func(t *testing.T) {
		rows, first, total := collectReportTransactions(t, dash, book, service.ReportDetailQuery{From: from, To: to, Direction: service.ReportSpending}, 2)
		if first.Direction != service.ReportSpending || first.GroupBy != service.ReportByCategory || first.Currency != "USD" || first.From != "2026-05-01" || first.To != "2026-06-01" {
			t.Errorf("detail header = %+v", first)
		}
		if first.Total != 8 {
			t.Errorf("spending detail total = %d, want 8 (split original once, hidden and transfer excluded)", first.Total)
		}
		wantAmount(t, "spending pages sum", total.String(), sum.Spending)
		wantAmount(t, "spending amount_total", first.AmountTotal, sum.Spending)
		seen := map[int64]bool{}
		for _, row := range rows {
			if seen[row.TransactionID] {
				t.Errorf("transaction %d appears on two pages", row.TransactionID)
			}
			seen[row.TransactionID] = true
			if row.Merchant == "Hidden shop" || row.Merchant == "Savings move" {
				t.Errorf("excluded transaction %q is in detail", row.Merchant)
			}
		}
		for i := 1; i < len(rows); i++ {
			if rows[i-1].Date < rows[i].Date || rows[i-1].Date == rows[i].Date && rows[i-1].TransactionID < rows[i].TransactionID {
				t.Errorf("rows not newest first at %d: %+v then %+v", i, rows[i-1], rows[i])
			}
		}
		byMerchant := reportRowsByMerchant(rows)
		refund := byMerchant["Shop Refund"]
		wantAmount(t, "refund spending amount", refund.Amount, "-750")
		if !refund.Refund || refund.Split || len(refund.Categories) != 1 || refund.Categories[0] != "Detail Shopping" {
			t.Errorf("refund row = %+v, want refund, unsplit, Shopping", refund)
		}
		if rows[0].Merchant != "Shop Refund" {
			t.Errorf("newest spending row = %q, want Shop Refund on May 20", rows[0].Merchant)
		}
		wantAmount(t, "Shop A spending amount", byMerchant["Shop A"].Amount, "80")
		wantAmount(t, "Payroll correction counts as spending", byMerchant["Payroll correction"].Amount, "200")
		if byMerchant["Payroll correction"].Refund || byMerchant["Shop A"].Refund {
			t.Errorf("outflows marked refund")
		}
		if _, ok := byMerchant["Payroll"]; ok {
			t.Errorf("income row Payroll appeared in spending detail")
		}
	})

	t.Run("whole income over page size one", func(t *testing.T) {
		rows, first, total := collectReportTransactions(t, dash, book, service.ReportDetailQuery{From: from, To: to, Direction: service.ReportIncome}, 1)
		if first.Total != 2 {
			t.Errorf("income detail total = %d, want 2", first.Total)
		}
		wantAmount(t, "income pages sum", total.String(), sum.Income)
		wantAmount(t, "income amount_total", first.AmountTotal, sum.Income)
		byMerchant := reportRowsByMerchant(rows)
		wantAmount(t, "Payroll income amount", byMerchant["Payroll"].Amount, "3400")
		wantAmount(t, "Bank credit income amount", byMerchant["Bank credit"].Amount, "850")
		if byMerchant["Bank credit"].Categories[0] != "Uncategorized" {
			t.Errorf("Bank credit categories = %v, want Uncategorized", byMerchant["Bank credit"].Categories)
		}
		if _, ok := byMerchant["Payroll correction"]; ok {
			t.Errorf("negative Salary row appeared in income detail")
		}
	})

	t.Run("whole net over pages of four", func(t *testing.T) {
		rows, first, total := collectReportTransactions(t, dash, book, service.ReportDetailQuery{From: from, To: to, Direction: service.ReportNet}, 4)
		if first.Total != 10 {
			t.Errorf("net detail total = %d, want 10 distinct priced transactions", first.Total)
		}
		wantAmount(t, "net pages sum", total.String(), sum.Net)
		wantAmount(t, "net amount_total", first.AmountTotal, sum.Net)
		byMerchant := reportRowsByMerchant(rows)
		wantAmount(t, "net Payroll", byMerchant["Payroll"].Amount, "3400")
		wantAmount(t, "net Payroll correction", byMerchant["Payroll correction"].Amount, "-200")
		wantAmount(t, "net refund", byMerchant["Shop Refund"].Amount, "750")
		wantAmount(t, "net Shop B", byMerchant["Shop B"].Amount, "-300")
		if !byMerchant["Shop Refund"].Refund || byMerchant["Shop B"].Refund {
			t.Errorf("net refund flags wrong: refund %v, Shop B %v", byMerchant["Shop Refund"].Refund, byMerchant["Shop B"].Refund)
		}
	})

	t.Run("selected groceries counts only its split", func(t *testing.T) {
		rows, first, total := collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: from, To: to, Direction: service.ReportSpending, GroupKey: groceriesKey,
		}, 2)
		group := reportSummaryGroup(t, sum, groceriesKey)
		if first.Total != 3 {
			t.Errorf("Groceries detail total = %d, want 3", first.Total)
		}
		wantAmount(t, "Groceries pages sum", total.String(), group.Spending)
		wantAmount(t, "Groceries amount_total", first.AmountTotal, group.Spending)
		byMerchant := reportRowsByMerchant(rows)
		green := byMerchant["Green Market"]
		wantAmount(t, "Green Market Groceries part only", green.Amount, "320")
		if !green.Split || len(green.Categories) != 1 || green.Categories[0] != "Detail Groceries" {
			t.Errorf("Green Market row = %+v, want split Groceries 320 only", green)
		}
		if _, ok := byMerchant["Nori House"]; ok {
			t.Errorf("Dining merchant appeared under Groceries selection")
		}
	})

	t.Run("categories union keeps other split only when it matches", func(t *testing.T) {
		filtered, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth,
			Filter: service.ReportFilter{CategoryIDs: []int64{groceries.ID, dining.ID}}})
		if err != nil {
			t.Fatal(err)
		}
		// Selecting Groceries inside the filter still excludes the Dining part.
		rows, _, total := collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: from, To: to, Direction: service.ReportSpending, GroupKey: groceriesKey,
			Filter: service.ReportFilter{CategoryIDs: []int64{groceries.ID, dining.ID}},
		}, 10)
		wantAmount(t, "filtered Groceries pages sum", total.String(), reportSummaryGroup(t, filtered, groceriesKey).Spending)
		if len(rows) != 3 {
			t.Errorf("filtered Groceries rows = %d, want 3", len(rows))
		}
		// Without a group key both allocations of Green Market match once.
		rows, first, total := collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: from, To: to, Direction: service.ReportSpending,
			Filter: service.ReportFilter{CategoryIDs: []int64{groceries.ID, dining.ID}},
		}, 3)
		if first.Total != 4 {
			t.Errorf("filtered union total = %d, want 4 originals", first.Total)
		}
		wantAmount(t, "filtered union pages sum", total.String(), filtered.Spending)
		wantAmount(t, "filtered union amount_total", first.AmountTotal, filtered.Spending)
		green := reportRowsByMerchant(rows)["Green Market"]
		wantAmount(t, "Green Market both splits", green.Amount, "400")
		if got := append([]string(nil), green.Categories...); len(got) != 2 || got[0] != "Detail Dining" || got[1] != "Detail Groceries" || !green.Split {
			t.Errorf("Green Market categories = %v split %v, want Dining and Groceries", got, green.Split)
		}
	})

	t.Run("category and tag filter excludes the other split", func(t *testing.T) {
		filtered, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth,
			Filter: service.ReportFilter{CategoryIDs: []int64{groceries.ID}, Tags: []string{"trip"}}})
		if err != nil {
			t.Fatal(err)
		}
		rows, first, total := collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: from, To: to, Direction: service.ReportSpending,
			Filter: service.ReportFilter{CategoryIDs: []int64{groceries.ID}, Tags: []string{"trip"}},
		}, 10)
		if first.Total != 2 {
			t.Errorf("Groceries + trip total = %d, want 2", first.Total)
		}
		wantAmount(t, "Groceries + trip sum", total.String(), filtered.Spending)
		byMerchant := reportRowsByMerchant(rows)
		wantAmount(t, "Green Market Groceries + trip", byMerchant["Green Market"].Amount, "320")
		wantAmount(t, "Corner Market Groceries + trip", byMerchant["Corner Market"].Amount, "100")
		if _, ok := byMerchant["Nori House"]; ok {
			t.Errorf("Nori House appeared without the trip tag")
		}
	})

	t.Run("merchant and account selections", func(t *testing.T) {
		byMerchantSum, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth, GroupBy: service.ReportByMerchant})
		if err != nil {
			t.Fatal(err)
		}
		rows, first, total := collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: from, To: to, Direction: service.ReportSpending, GroupBy: service.ReportByMerchant, GroupKey: "merchant:Green Market",
		}, 10)
		if len(rows) != 1 || first.Total != 1 || rows[0].Merchant != "Green Market" {
			t.Fatalf("merchant selection rows = %+v", rows)
		}
		wantAmount(t, "merchant selection sum", total.String(), reportSummaryGroup(t, byMerchantSum, "merchant:Green Market").Spending)
		wantAmount(t, "Green Market both splits under merchant key", rows[0].Amount, "400")
		if !rows[0].Split || len(rows[0].Categories) != 2 {
			t.Errorf("Green Market row = %+v", rows[0])
		}

		byAccountSum, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth, GroupBy: service.ReportByAccount})
		if err != nil {
			t.Fatal(err)
		}
		rows, first, total = collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: from, To: to, Direction: service.ReportSpending, GroupBy: service.ReportByAccount, GroupKey: accountKey,
		}, 10)
		if len(rows) != 1 || first.Total != 1 || rows[0].Merchant != "Corner Market" || rows[0].AccountID != second.ID || rows[0].AccountName != "Second checking" {
			t.Fatalf("account selection rows = %+v", rows)
		}
		wantAmount(t, "account selection sum", total.String(), reportSummaryGroup(t, byAccountSum, accountKey).Spending)
		wantAmount(t, "Corner Market amount", rows[0].Amount, "100")
	})

	t.Run("salary income spending and net differ", func(t *testing.T) {
		salaryGroup := reportSummaryGroup(t, sum, salaryKey)
		incomeRows, incomeFirst, incomeTotal := collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: from, To: to, Direction: service.ReportIncome, GroupKey: salaryKey,
		}, 10)
		if len(incomeRows) != 1 || incomeFirst.Total != 1 || incomeRows[0].Merchant != "Payroll" {
			t.Errorf("Salary income rows = %+v", incomeRows)
		}
		wantAmount(t, "Salary income sum", incomeTotal.String(), salaryGroup.Income)
		wantAmount(t, "Salary income amount_total", incomeFirst.AmountTotal, salaryGroup.Income)

		spendRows, spendFirst, spendTotal := collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: from, To: to, Direction: service.ReportSpending, GroupKey: salaryKey,
		}, 10)
		if len(spendRows) != 1 || spendFirst.Total != 1 || spendRows[0].Merchant != "Payroll correction" {
			t.Errorf("Salary spending rows = %+v", spendRows)
		}
		wantAmount(t, "Salary spending sum", spendTotal.String(), salaryGroup.Spending)
		wantAmount(t, "Salary spending amount_total", spendFirst.AmountTotal, salaryGroup.Spending)

		netRows, netFirst, netTotal := collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: from, To: to, Direction: service.ReportNet, GroupKey: salaryKey,
		}, 1)
		if len(netRows) != 2 || netFirst.Total != 2 {
			t.Errorf("Salary net rows = %+v", netRows)
		}
		netWant := decimal.RequireFromString(salaryGroup.Income).Sub(decimal.RequireFromString(salaryGroup.Spending))
		wantAmount(t, "Salary net sum", netTotal.String(), netWant.String())
		wantAmount(t, "Salary net amount_total", netFirst.AmountTotal, netWant.String())
		byMerchant := reportRowsByMerchant(netRows)
		wantAmount(t, "Salary net Payroll", byMerchant["Payroll"].Amount, "3400")
		wantAmount(t, "Salary net correction", byMerchant["Payroll correction"].Amount, "-200")
	})

	t.Run("net refund shopping and uncategorized income", func(t *testing.T) {
		rows, first, total := collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: from, To: to, Direction: service.ReportSpending, GroupKey: shoppingKey,
		}, 2)
		if len(rows) != 3 || first.Total != 3 {
			t.Errorf("Shopping rows = %+v", rows)
		}
		wantAmount(t, "Shopping spending sum", total.String(), reportSummaryGroup(t, sum, shoppingKey).Spending)
		wantAmount(t, "Shopping spending amount_total", first.AmountTotal, "-370")
		refund := reportRowsByMerchant(rows)["Shop Refund"]
		wantAmount(t, "Shopping refund amount", refund.Amount, "-750")
		if !refund.Refund {
			t.Errorf("Shopping refund row not marked refund")
		}

		rows, first, total = collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: from, To: to, Direction: service.ReportIncome, GroupKey: "category:none",
		}, 10)
		if len(rows) != 1 || first.Total != 1 || rows[0].Merchant != "Bank credit" || rows[0].Categories[0] != "Uncategorized" {
			t.Errorf("Uncategorized income rows = %+v", rows)
		}
		wantAmount(t, "Uncategorized income sum", total.String(), "850")
		_ = diningKey
	})

	t.Run("trend bucket range and part add up", func(t *testing.T) {
		daily, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryDay})
		if err != nil {
			t.Fatal(err)
		}
		var bucket *service.ReportTrendBucket
		for i := range daily.Trend {
			if daily.Trend[i].From == "2026-05-06" {
				bucket = &daily.Trend[i]
				break
			}
		}
		if bucket == nil || bucket.To != "2026-05-07" {
			t.Fatalf("May 6 bucket = %+v (found %v)", bucket, bucket != nil)
		}
		wantAmount(t, "May 6 bucket spending", bucket.Spending, "400")
		rows, first, total := collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: serviceDate(t, bucket.From), To: serviceDate(t, bucket.To), Direction: service.ReportSpending,
		}, 1)
		if first.Total != 1 || len(rows) != 1 || rows[0].Merchant != "Green Market" {
			t.Errorf("May 6 bucket detail = %+v", rows)
		}
		wantAmount(t, "May 6 bucket detail sum", total.String(), bucket.Spending)
		var groceriesPart service.ReportTrendPart
		for _, p := range bucket.Parts {
			if p.Key == groceriesKey {
				groceriesPart = p
			}
		}
		rows, first, total = collectReportTransactions(t, dash, book, service.ReportDetailQuery{
			From: serviceDate(t, bucket.From), To: serviceDate(t, bucket.To), Direction: service.ReportSpending, GroupKey: groceriesKey,
		}, 1)
		if first.Total != 1 || len(rows) != 1 || rows[0].Merchant != "Green Market" {
			t.Errorf("May 6 Groceries part detail = %+v", rows)
		}
		wantAmount(t, "May 6 Groceries part detail sum", total.String(), groceriesPart.Spending)
		wantAmount(t, "May 6 Groceries part", groceriesPart.Spending, "320")
	})

	t.Run("offset past the end is an empty page", func(t *testing.T) {
		page, err := dash.ReportsTransactions(ctx, book, service.ReportDetailQuery{
			From: from, To: to, Direction: service.ReportSpending, Limit: 2, Offset: 100,
		})
		if err != nil {
			t.Fatal(err)
		}
		if page.Total != 8 || page.AmountTotal != "750" || len(page.Data) != 0 || page.Offset != 100 || page.Limit != 2 {
			t.Errorf("page past end = %+v", page)
		}
	})
}

// TestReportsTransactions_MissingRateLeavesUnpricedOutOfMatchedTotal checks
// that detail pages add up to the converted summary value: lines without an
// exchange rate for their trade day are not in the matched detail amounts.
func TestReportsTransactions_MissingRateLeavesUnpricedOutOfMatchedTotal(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	euro := reportAccount(t, g, userID, "Euro checking", "checking", "EUR")
	eurID := testutil.LookupAssetID(t, g, "EUR", "fiat")
	usdID := testutil.LookupUSDAssetID(t, g)
	dining := reportCategory(t, g, "Detail missing Dining", "detail-missing-dining", "#f6a451")
	seed := func(account int64, merchant string, d int, amount string) {
		reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: account, CategoryID: &dining.ID,
			MerchantName: &merchant, Amount: decimal.RequireFromString(amount), TransactionDate: time.Date(2026, 8, d, 0, 0, 0, 0, time.UTC)})
	}
	seed(euro.ID, "Le Jardin", 5, "-68")
	seed(euro.ID, "Bistro", 15, "-100")
	seed(checkingID, "Cafe", 15, "-50")
	insertNetWorthPrice(t, g, eurID, usdID, "1.2", time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC))
	from, to := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	sum, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth})
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "summary converted spending", sum.Spending, "170")
	rows, first, total := collectReportTransactions(t, dash, book, service.ReportDetailQuery{From: from, To: to, Direction: service.ReportSpending}, 1)
	if first.Total != 2 || len(rows) != 2 {
		t.Errorf("priced detail rows = %+v, want 2", rows)
	}
	wantAmount(t, "priced detail pages sum", total.String(), sum.Spending)
	wantAmount(t, "priced detail amount_total", first.AmountTotal, sum.Spending)
	if _, ok := reportRowsByMerchant(rows)["Le Jardin"]; ok {
		t.Errorf("unpriced Le Jardin row appeared in converted detail")
	}
	wantAmount(t, "Bistro converted amount", reportRowsByMerchant(rows)["Bistro"].Amount, "120")
	wantAmount(t, "Cafe amount", reportRowsByMerchant(rows)["Cafe"].Amount, "50")
}

func TestReportsTransactions_Validation(t *testing.T) {
	dash, userID, checkingID, _ := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	from, to := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	bad := []service.ReportDetailQuery{
		{From: from, To: to, Direction: ""},
		{From: from, To: to, Direction: "all"},
		{From: from, To: to, Direction: service.ReportSpending, GroupBy: "tag"},
		{From: from, To: to, Direction: service.ReportSpending, GroupKey: "category:abc"},
		{From: from, To: to, Direction: service.ReportSpending, GroupKey: "category:0"},
		{From: from, To: to, Direction: service.ReportSpending, GroupKey: "category:01"},
		{From: from, To: to, Direction: service.ReportSpending, GroupKey: "account:1"},
		{From: from, To: to, Direction: service.ReportSpending, GroupBy: service.ReportByMerchant, GroupKey: "category:none"},
		{From: from, To: to, Direction: service.ReportSpending, GroupBy: service.ReportByMerchant, GroupKey: "merchant:"},
		{From: from, To: to, Direction: service.ReportSpending, GroupBy: service.ReportByAccount, GroupKey: "account:x"},
		{From: to, To: from, Direction: service.ReportSpending},
		{From: from, To: from, Direction: service.ReportSpending},
		{From: time.Time{}, To: to, Direction: service.ReportSpending},
		{From: from, To: time.Time{}, Direction: service.ReportSpending},
		{From: time.Time{}, To: time.Time{}, Direction: service.ReportSpending},
		{From: from, To: to, Direction: service.ReportSpending, Offset: -1},
	}
	for _, q := range bad {
		_, err := dash.ReportsTransactions(ctx, book, q)
		if _, ok := errors.AsType[*service.InputError](err); !ok {
			t.Errorf("query %+v: err = %v, want InputError", q, err)
		}
	}
	// Defaults and clamps keep the route usable without page params.
	page, err := dash.ReportsTransactions(ctx, book, service.ReportDetailQuery{From: from, To: to, Direction: service.ReportNet})
	if err != nil {
		t.Fatal(err)
	}
	if page.Limit != 50 || page.Offset != 0 || page.GroupBy != service.ReportByCategory || page.Total != 0 || page.AmountTotal != "0" || len(page.Data) != 0 {
		t.Errorf("defaults page = %+v", page)
	}
	page, err = dash.ReportsTransactions(ctx, book, service.ReportDetailQuery{From: from, To: to, Direction: service.ReportSpending, Limit: 999})
	if err != nil {
		t.Fatal(err)
	}
	if page.Limit != 200 {
		t.Errorf("limit 999 resolved to %d, want 200", page.Limit)
	}
	// A shared book reads detail only with its own category filter and
	// category or merchant grouping. A forged account filter, merchant/tag
	// filter or account grouping is refused before any row is read.
	shared := repository.Book{CurrencyOf: userID, Balances: repository.Accounts(checkingID), Flows: repository.Accounts(checkingID), Shared: true}
	for _, q := range []service.ReportDetailQuery{
		{From: from, To: to, Direction: service.ReportNet, GroupBy: service.ReportByAccount, GroupKey: "account:999"},
		{From: from, To: to, Direction: service.ReportSpending, Filter: service.ReportFilter{AccountIDs: []int64{checkingID}}},
		{From: from, To: to, Direction: service.ReportSpending, Filter: service.ReportFilter{Merchants: []string{"Payee"}}},
		{From: from, To: to, Direction: service.ReportSpending, Filter: service.ReportFilter{Tags: []string{"trip"}}},
	} {
		_, err := dash.ReportsTransactions(ctx, shared, q)
		if _, ok := errors.AsType[*service.InputError](err); !ok {
			t.Errorf("shared detail %+v: err = %v, want InputError", q, err)
		}
	}
	for _, q := range []service.ReportDetailQuery{
		{From: from, To: to, Direction: service.ReportSpending},
		{From: from, To: to, Direction: service.ReportNet, GroupBy: service.ReportByMerchant, GroupKey: "merchant:Shop"},
		{From: from, To: to, Direction: "bogus"},
	} {
		_, err := dash.ReportsTransactions(ctx, shared, q)
		if err == nil {
			continue
		}
		if q.Direction == "bogus" {
			if _, ok := errors.AsType[*service.InputError](err); !ok {
				t.Errorf("shared bogus direction: err = %v, want InputError", err)
			}
			continue
		}
		t.Errorf("shared detail %+v: unexpected err %v", q, err)
	}
}

// TestReportsTransactions_MerchantGroupKeyKeepsTrailingSpace checks that a
// merchant name stored with a trailing space round-trips through its summary
// group key unchanged, so that group's detail matches its summary amount.
func TestReportsTransactions_MerchantGroupKeyKeepsTrailingSpace(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	groceries := reportCategory(t, g, "Space Groceries", "space-groceries", "#6599ed")
	from, to := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	merchant := "Space Shop "
	reportTxn(t, g, &model.Transaction{UserID: userID, AccountID: checkingID, CategoryID: &groceries.ID,
		MerchantName: &merchant, Amount: decimal.RequireFromString("-120"),
		TransactionDate: time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC)})

	sum, err := dash.ReportsSummary(ctx, book, service.ReportQuery{From: from, To: to, Every: service.EveryMonth, GroupBy: service.ReportByMerchant})
	if err != nil {
		t.Fatal(err)
	}
	key := "merchant:" + merchant
	group := reportSummaryGroup(t, sum, key)
	wantAmount(t, "trailing-space merchant summary", group.Spending, "120")

	rows, first, total := collectReportTransactions(t, dash, book, service.ReportDetailQuery{
		From: from, To: to, Direction: service.ReportSpending, GroupBy: service.ReportByMerchant, GroupKey: key,
	}, 10)
	if first.Total != 1 || len(rows) != 1 || rows[0].Merchant != merchant {
		t.Fatalf("trailing-space merchant detail = %+v (total %d)", rows, first.Total)
	}
	wantAmount(t, "trailing-space detail amount vs summary", total.String(), group.Spending)

	trimmed, err := dash.ReportsTransactions(ctx, book, service.ReportDetailQuery{
		From: from, To: to, Direction: service.ReportSpending, GroupBy: service.ReportByMerchant, GroupKey: "merchant:Space Shop",
	})
	if err != nil {
		t.Fatal(err)
	}
	if trimmed.Total != 0 || len(trimmed.Data) != 0 {
		t.Errorf("trimmed merchant key = %+v, want no match for the distinct name without its space", trimmed)
	}
}

// TestReportsOptions_VisibleValuesOnly checks that the selectable filter
// values come from the book's visible report lines only: no transfer, hidden
// row, hidden account, another user's data or internal row appears.
func TestReportsOptions_VisibleValuesOnly(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()
	book := repository.PersonalBook(userID)
	second := reportAccount(t, g, userID, "Second checking", "checking", "USD")
	hiddenAcct := reportAccount(t, g, userID, "Hidden checking", "checking", "USD")
	if err := g.Model(&model.Account{}).Where("id = ?", hiddenAcct.ID).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	otherUser := seedTestUser(t, g)
	otherAcct := reportAccount(t, g, otherUser, "Other checking", "checking", "USD")
	groceries := reportCategory(t, g, "Option Groceries", "option-groceries", "#6599ed")
	dining := reportCategory(t, g, "Option Dining", "option-dining", "#f6a451")
	salary := reportIncomeCategory(t, g, "Option Salary", "option-salary", "#20b59b")
	transfer := categorySlugID(t, g, "transfer")
	day := time.Date(2026, 5, 6, 0, 0, 0, 0, time.UTC)
	seed := func(user, account int64, category *int64, merchant, amount string, tags ...string) *model.Transaction {
		return reportTxn(t, g, &model.Transaction{UserID: user, AccountID: account, CategoryID: category,
			MerchantName: &merchant, Amount: decimal.RequireFromString(amount), TransactionDate: day, Tags: model.Tags(tags)})
	}
	seed(userID, checkingID, &groceries.ID, "Green Market", "-100", "trip")
	seed(userID, checkingID, &dining.ID, "Nori House", "-50", "weekend")
	seed(userID, checkingID, &salary.ID, "Payroll", "3400")
	seed(userID, checkingID, &transfer, "Savings move", "-500", "xfer")
	seed(userID, checkingID, nil, "Bank credit", "850", "trip")
	seed(userID, second.ID, &groceries.ID, "Corner Market", "-40", "trip")
	seed(otherUser, otherAcct.ID, &groceries.ID, "Other Mart", "-777")
	hiddenRow := seed(userID, checkingID, &groceries.ID, "Hidden Mart", "-999", "secret")
	if err := g.Model(&model.Transaction{}).Where("id = ?", hiddenRow.ID).Update("hidden_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}
	seed(userID, hiddenAcct.ID, &groceries.ID, "Hidden Account Mart", "-25", "hidden-acct")

	options, err := dash.ReportsOptions(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	if options.Currency != "USD" {
		t.Errorf("currency = %q, want USD", options.Currency)
	}
	if options.HistoryFrom == nil || *options.HistoryFrom != "2026-05-06" || options.FlowsFrom == nil || *options.FlowsFrom != "2026-05-06" {
		t.Errorf("personal coverage = %v / %v, want 2026-05-06", options.HistoryFrom, options.FlowsFrom)
	}
	var accountIDs []int64
	for _, a := range options.Accounts {
		accountIDs = append(accountIDs, a.ID)
	}
	sort.Slice(accountIDs, func(i, j int) bool { return accountIDs[i] < accountIDs[j] })
	wantIDs := []int64{checkingID, second.ID}
	sort.Slice(wantIDs, func(i, j int) bool { return wantIDs[i] < wantIDs[j] })
	if len(accountIDs) != len(wantIDs) || accountIDs[0] != wantIDs[0] || accountIDs[1] != wantIDs[1] {
		t.Errorf("account options = %+v, want checking and second only", options.Accounts)
	}
	if len(options.Merchants) != 5 || options.Merchants[0] != "Bank credit" || options.Merchants[1] != "Corner Market" || options.Merchants[2] != "Green Market" || options.Merchants[3] != "Nori House" || options.Merchants[4] != "Payroll" {
		t.Errorf("merchant options = %v", options.Merchants)
	}
	if len(options.Tags) != 2 || options.Tags[0] != "trip" || options.Tags[1] != "weekend" {
		t.Errorf("tag options = %v, want trip and weekend only", options.Tags)
	}
	catKeys := map[string]service.ReportCategoryOption{}
	for _, c := range options.Categories {
		catKeys[c.Key] = c
		if c.Name == "Transfer" || c.Name == "Savings" {
			t.Errorf("uncounted category offered: %+v", c)
		}
	}
	if len(catKeys) != 4 {
		t.Errorf("category options = %+v, want Groceries, Dining, Salary, Uncategorized", options.Categories)
	}
	for _, c := range []*model.Category{groceries, dining, salary} {
		opt, ok := catKeys["category:"+decimal.NewFromInt(c.ID).String()]
		if !ok || opt.ID == nil || *opt.ID != c.ID || opt.Name != c.Name || opt.Color != *c.Color || opt.Uncategorized {
			t.Errorf("category option %s = %+v (found %v)", c.Name, opt, ok)
		}
	}
	if none, ok := catKeys["category:none"]; !ok || !none.Uncategorized || none.ID != nil || none.Name != "Uncategorized" {
		t.Errorf("uncategorized option = %+v (found %v)", none, ok)
	}

	// Hiding the second account removes its account and merchant; showing it
	// again brings both back.
	if err := g.Model(&model.Account{}).Where("id = ?", second.ID).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	hidden, err := dash.ReportsOptions(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden.Accounts) != 1 || hidden.Accounts[0].ID != checkingID {
		t.Errorf("accounts after hiding second = %+v", hidden.Accounts)
	}
	for _, m := range hidden.Merchants {
		if m == "Corner Market" {
			t.Errorf("Corner Market still offered after hiding its account")
		}
	}
	if err := g.Model(&model.Account{}).Where("id = ?", second.ID).Update("is_active", true).Error; err != nil {
		t.Fatal(err)
	}
	restored, err := dash.ReportsOptions(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	if len(restored.Accounts) != 2 || len(restored.Merchants) != 5 {
		t.Errorf("options after showing second again = %+v", restored)
	}

	// A book without visible flows offers no values, and categories are still
	// an empty list rather than null.
	emptyUser := seedTestUser(t, g)
	empty, err := dash.ReportsOptions(ctx, repository.PersonalBook(emptyUser))
	if err != nil {
		t.Fatal(err)
	}
	if len(empty.Categories) != 0 || len(empty.Accounts) != 0 || len(empty.Merchants) != 0 || len(empty.Tags) != 0 || empty.HistoryFrom != nil || empty.FlowsFrom != nil {
		t.Errorf("empty options = %+v", empty)
	}
	// A shared book carries categories and shared coverage only.
	shared := repository.Book{CurrencyOf: userID, Balances: repository.Accounts(checkingID, second.ID), Flows: repository.Accounts(checkingID, second.ID), Shared: true}
	sharedOptions, err := dash.ReportsOptions(ctx, shared)
	if err != nil {
		t.Fatal(err)
	}
	if len(sharedOptions.Accounts) != 0 || len(sharedOptions.Merchants) != 0 || len(sharedOptions.Tags) != 0 {
		t.Errorf("shared options leaked personal fields: %+v", sharedOptions)
	}
	if len(sharedOptions.Categories) != 4 {
		t.Errorf("shared category options = %+v, want the 4 visible categories", sharedOptions.Categories)
	}
	if sharedOptions.HistoryFrom == nil || *sharedOptions.HistoryFrom != "2026-05-06" || sharedOptions.FlowsFrom == nil || *sharedOptions.FlowsFrom != "2026-05-06" {
		t.Errorf("shared coverage = %v / %v, want 2026-05-06", sharedOptions.HistoryFrom, sharedOptions.FlowsFrom)
	}
	// Shared coverage follows the shared accounts only: another user's rows
	// and hidden rows cannot move it.
	onlySharedBook := repository.Book{CurrencyOf: userID, Balances: repository.Accounts(checkingID), Flows: repository.Accounts(checkingID), Shared: true}
	onlyShared, err := dash.ReportsOptions(ctx, onlySharedBook)
	if err != nil {
		t.Fatal(err)
	}
	if onlyShared.HistoryFrom == nil || *onlyShared.HistoryFrom != "2026-05-06" || onlyShared.FlowsFrom == nil || *onlyShared.FlowsFrom != "2026-05-06" {
		t.Errorf("single shared account coverage = %v / %v, want 2026-05-06", onlyShared.HistoryFrom, onlyShared.FlowsFrom)
	}
}
