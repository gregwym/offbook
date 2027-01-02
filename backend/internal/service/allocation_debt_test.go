package service_test

import (
	"context"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

func allocationSum(rows []service.KindValue) decimal.Decimal {
	total := decimal.Zero
	for _, row := range rows {
		total = total.Add(fdec(row.Value))
	}
	return total
}

func wantKind(t *testing.T, rows []service.KindValue, kind, value string) {
	t.Helper()
	row, ok := kindOf(rows, kind)
	if !ok || !fdec(row.Value).Equal(fdec(value)) {
		t.Errorf("allocation %s = %+v (%v), want %s; all=%+v", kind, row, ok, value, rows)
	}
}

// Acceptance 1-4: Cash is what non-liability accounts hold, unlinked loans and
// credit cards are one negative Debt class at the end, the classes still add
// up to net worth, and linking or unlinking a loan moves it between Debt and
// Fixed assets without changing net worth (#1357).
func TestAllocationDebt_CashSeparateFromDebtAndFixedAssets(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	day := e.today.AddDate(0, 0, -20)

	e.checking("Checking", "USD", "10000", day)
	brokerage := e.create("Brokerage", "investment", "USD", "0", &day, nil)
	stock := &model.Asset{Symbol: "DEBTCO", Kind: model.AssetKindEquity}
	if err := e.g.Create(stock).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.g.Unscoped().Delete(stock) })
	insertNetWorthPrice(t, e.g, stock.ID, e.usd, "4000", day)
	seedAllocationPosition(t, e.g, e.uid, brokerage.ID, stock.ID, "10")
	e.create("Card", "credit_card", "USD", "-2000", &day, nil)
	loan := e.loan("Mortgage", "USD", "-300000", day, false, nil)

	book := repository.PersonalBook(e.uid)
	rows, err := e.dash.Allocation(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	wantKind(t, rows, "fiat", "10000")
	wantKind(t, rows, model.AssetKindEquity, "40000")
	wantKind(t, rows, model.AllocationKindDebt, "-302000")
	if _, ok := kindOf(rows, model.AllocationKindFixedAssets); ok {
		t.Errorf("Fixed assets shown without a fixed asset: %+v", rows)
	}
	if len(rows) == 0 || rows[len(rows)-1].Kind != model.AllocationKindDebt {
		t.Errorf("Debt is not last: %+v", rows)
	}
	if !allocationSum(rows).Equal(fdec("-252000")) {
		t.Errorf("allocation sum = %s, want -252000", allocationSum(rows))
	}
	summary, err := e.dash.Summarize(ctx, book, service.PeriodCurrentMonth)
	if err != nil {
		t.Fatal(err)
	}
	if summary.NetWorth != "-252000" {
		t.Errorf("net worth = %s, want -252000", summary.NetWorth)
	}

	// Acceptance 4: linking the loan moves it into Fixed assets; unlinking
	// puts it back into Debt. Net worth stays the same both times.
	home := e.asset("Home", "USD", "500000", day)
	if _, err := e.accounts.Update(ctx, e.uid, loan.ID, service.UpdateAccountInput{FixedAssetAccountID: &home.ID}); err != nil {
		t.Fatalf("link loan: %v", err)
	}
	linked, err := e.dash.Allocation(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	wantKind(t, linked, model.AllocationKindFixedAssets, "200000")
	wantKind(t, linked, "fiat", "10000")
	wantKind(t, linked, model.AssetKindEquity, "40000")
	wantKind(t, linked, model.AllocationKindDebt, "-2000")
	if !allocationSum(linked).Equal(fdec("248000")) {
		t.Errorf("linked allocation sum = %s, want 248000", allocationSum(linked))
	}
	if _, err := e.accounts.Update(ctx, e.uid, loan.ID, service.UpdateAccountInput{ClearFixedAssetAccountID: true}); err != nil {
		t.Fatalf("unlink loan: %v", err)
	}
	unlinked, err := e.dash.Allocation(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	wantKind(t, unlinked, model.AllocationKindFixedAssets, "500000")
	wantKind(t, unlinked, "fiat", "10000")
	wantKind(t, unlinked, model.AssetKindEquity, "40000")
	wantKind(t, unlinked, model.AllocationKindDebt, "-302000")
	if !allocationSum(unlinked).Equal(fdec("248000")) {
		t.Errorf("unlinked allocation sum = %s, want 248000", allocationSum(unlinked))
	}
}

// Acceptance 2 and overlap: a paid-off card leaves only the loan in Debt, and
// an overpaid card stays in Debt as a positive balance that offsets debt
// instead of counting as Cash (#1357).
func TestAllocationDebt_CardPaidOffAndOverpaid(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	day := e.today.AddDate(0, 0, -10)
	e.checking("Checking", "USD", "5000", day)
	card := e.create("Card", "credit_card", "USD", "-1000", &day, nil)
	e.loan("Student Loan", "USD", "-5000", day, true, nil)
	book := repository.PersonalBook(e.uid)

	rows, err := e.dash.Allocation(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	wantKind(t, rows, "fiat", "5000")
	wantKind(t, rows, model.AllocationKindDebt, "-6000")

	e.flow(card, day.AddDate(0, 0, 1), "1000")
	paid, err := e.dash.Allocation(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	wantKind(t, paid, "fiat", "5000")
	wantKind(t, paid, model.AllocationKindDebt, "-5000")

	e.flow(card, day.AddDate(0, 0, 2), "300")
	overpaid, err := e.dash.Allocation(ctx, book)
	if err != nil {
		t.Fatal(err)
	}
	wantKind(t, overpaid, "fiat", "5000")
	wantKind(t, overpaid, model.AllocationKindDebt, "-4700")
	if !allocationSum(overpaid).Equal(fdec("300")) {
		t.Errorf("allocation sum = %s, want 300", allocationSum(overpaid))
	}
}

// Acceptance 6: an overdrawn checking account lowers Cash truthfully.
func TestAllocationDebt_OverdrawnCheckingMakesCashNegative(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	day := e.today.AddDate(0, 0, -5)
	e.create("Checking", "checking", "USD", "-500", &day, nil)
	e.create("Card", "credit_card", "USD", "-2000", &day, nil)

	rows, err := e.dash.Allocation(ctx, repository.PersonalBook(e.uid))
	if err != nil {
		t.Fatal(err)
	}
	wantKind(t, rows, "fiat", "-500")
	wantKind(t, rows, model.AllocationKindDebt, "-2000")
}

// Acceptance 5 and old data: past net worth points classify debt the same way
// without changing stored data, each point's classes add up to its total, and
// a loan that first appears during the span joins as Debt.
func TestAllocationDebt_HistoryPointsAndJoinedDebt(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	start := e.today.AddDate(0, 0, -10)
	loanDay := e.today.AddDate(0, 0, -5)
	e.checking("Checking", "USD", "10000", start)
	loan := e.loan("Student Loan", "USD", "-300000", loanDay, true, nil)
	book := repository.PersonalBook(e.uid)

	points, err := e.dash.NetWorth(ctx, book, service.Span{From: start, To: e.today.AddDate(0, 0, 1), Every: service.EveryDay})
	if err != nil {
		t.Fatal(err)
	}
	if len(points) < 3 {
		t.Fatalf("points = %d, want at least 3", len(points))
	}
	sawDebt, sawJoinedDebt := false, false
	for _, p := range points {
		if !allocationSum(p.ByKind).Equal(fdec(p.Total)) {
			t.Errorf("%s by_kind sum = %s, total %s, rows %+v", p.Date, allocationSum(p.ByKind), p.Total, p.ByKind)
		}
		if row, ok := kindOf(p.ByKind, "fiat"); ok && fdec(row.Value).IsNegative() {
			t.Errorf("%s Cash is negative: %+v", p.Date, row)
		}
		if row, ok := kindOf(p.ByKind, model.AllocationKindDebt); ok {
			sawDebt = true
			if !fdec(row.Value).Equal(fdec("-300000")) {
				t.Errorf("%s Debt = %s, want -300000", p.Date, row.Value)
			}
			if p.ByKind[len(p.ByKind)-1].Kind != model.AllocationKindDebt {
				t.Errorf("%s Debt is not last: %+v", p.Date, p.ByKind)
			}
			wantKind(t, p.ByKind, "fiat", "10000")
		}
		for _, j := range p.Joined {
			if j.Kind == model.AllocationKindDebt && j.AccountID == loan.ID {
				sawJoinedDebt = true
				if j.Value != "-300000" {
					t.Errorf("%s joined Debt value = %s, want -300000", p.Date, j.Value)
				}
			}
		}
	}
	if !sawDebt || !sawJoinedDebt {
		t.Errorf("sawDebt=%v sawJoinedDebt=%v, want both true; points=%+v", sawDebt, sawJoinedDebt, points)
	}
}

// Acceptance 2: with no debt and no card overpayment, no Debt item appears.
func TestAllocationDebt_HiddenWithoutDebt(t *testing.T) {
	e := newFAEnv(t)
	ctx := context.Background()
	day := e.today.AddDate(0, 0, -5)
	e.checking("Checking", "USD", "5000", day)

	rows, err := e.dash.Allocation(ctx, repository.PersonalBook(e.uid))
	if err != nil {
		t.Fatal(err)
	}
	wantKind(t, rows, "fiat", "5000")
	if row, ok := kindOf(rows, model.AllocationKindDebt); ok {
		t.Errorf("Debt shown with no debt or overpayment: %+v", row)
	}
}

// Overlap: the Investments page allocation keeps using only investment
// accounts and asset kinds after the Debt classification change (#1357).
func TestAllocationDebt_InvestmentAllocationUnchanged(t *testing.T) {
	p := newPortfolio(t)
	fund := fundAsset(t, p.g, "ALLOCFUND")
	p.prices(fund, on(1, 9), "100")
	broker := p.account("Broker", "investment")
	card := p.account("Card", "credit_card")
	loan := p.account("Loan", "loan")
	p.entry(broker, p.usd, on(1, 2), "1000", "transfer")
	p.trade(broker, on(1, 3), fund, "5", p.usd, "500")
	p.entry(card, p.usd, on(1, 4), "-200", "")
	p.entry(loan, p.usd, on(1, 5), "-500", "")
	p.settle()

	r := p.read(service.PortfolioQuery{Span: year()})
	if len(r.Accounts) != 1 || r.Accounts[0].AccountID != broker {
		t.Errorf("portfolio accounts = %+v, want only broker %d", r.Accounts, broker)
	}
	if h := holdingOf(t, r, p.usd); h.Kind != "fiat" || !h.Quantity.Equal(fdec("500")) {
		t.Errorf("portfolio cash holding = %+v, want fiat 500 (card and loan excluded)", h)
	}
	if h := holdingOf(t, r, fund); h.Kind != model.AssetKindFund || h.Value == nil || !h.Value.Equal(fdec("500")) {
		t.Errorf("portfolio fund holding = %+v, want fund 500", h)
	}
	if len(r.Holdings) != 2 {
		t.Errorf("portfolio holdings = %+v, want cash and fund only", r.Holdings)
	}
}
