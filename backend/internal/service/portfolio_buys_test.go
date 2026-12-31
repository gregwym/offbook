package service_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

func (p *portfolio) setCategory(txID, categoryID int64) {
	p.Helper()
	if err := p.g.Model(&model.Transaction{}).Where("id = ?", txID).Update("category_id", categoryID).Error; err != nil {
		p.Fatal(err)
	}
}

func (p *portfolio) flow(account, asset int64, day time.Time, amount string, categoryID *int64) *model.Transaction {
	p.Helper()
	row := &model.Transaction{
		UserID: p.user, AccountID: account, AssetID: asset, CategoryID: categoryID,
		Kind: model.KindFlow, Amount: decimal.RequireFromString(amount), TransactionDate: day, Source: "manual",
	}
	if err := p.g.Create(row).Error; err != nil {
		p.Fatal(err)
	}
	return row
}

func activityOf(t *testing.T, p *portfolio, q service.PortfolioActivityQuery) ([]service.PortfolioActivity, int) {
	t.Helper()
	rows, total, err := p.svc.PortfolioActivity(t.Context(), repository.PersonalBook(p.user), q)
	if err != nil {
		t.Fatal(err)
	}
	return rows, total
}

func TestPortfolio_ExplicitUnpairedBuyAndRecategorization(t *testing.T) {
	p := newPortfolio(t)
	stock := stockAsset(t, p.g, "PUNPAIRED")
	p.prices(stock, on(1, 2), "50", on(2, 1), "60")
	broker := p.account("Broker", "investment")
	transfer := categorySlugID(t, p.g, model.TransferCategorySlug)
	buy := categorySlugID(t, p.g, model.InvestmentBuysCategorySlug)
	row := p.flow(broker, stock, on(1, 2), "20", &transfer)
	p.settle()
	q := service.PortfolioQuery{Span: service.Span{From: on(1, 1), To: on(5, 16), Every: service.EveryDay}}
	activityQuery := service.PortfolioActivityQuery{PortfolioQuery: q, Limit: 50}

	// The old classification named the stock arrival a deposit. Its value is
	// the external funding of the shares, and every total is already right.
	before := p.read(q)
	if len(before.Activity) != 1 || before.Activity[0].Kind != service.ActivityDeposit || before.Activities != 1 {
		t.Fatalf("before recategorization: %+v", before.Activity)
	}
	want(t, "before deposits", before.NetDeposits.Deposits, "1000")
	want(t, "before other", before.NetDeposits.Other, "0")
	want(t, "before total", before.NetDeposits.Total, "1000")
	want(t, "before end", before.End, "1200")
	want(t, "before gain", before.Gain.Total, "200")

	p.setCategory(row.ID, buy)
	after := p.read(q)
	sameMoney := func(a, b *service.Portfolio, when string) {
		t.Helper()
		if a.Start.String() != b.Start.String() || a.End.String() != b.End.String() ||
			a.NetDeposits.Total.String() != b.NetDeposits.Total.String() || a.NetDeposits.Deposits.String() != b.NetDeposits.Deposits.String() ||
			a.NetDeposits.Withdrawals.String() != b.NetDeposits.Withdrawals.String() || a.NetDeposits.Other.String() != b.NetDeposits.Other.String() ||
			a.Gain.Total.String() != b.Gain.Total.String() || a.Gain.Market.String() != b.Gain.Market.String() ||
			a.Gain.Dividends.String() != b.Gain.Dividends.String() || a.Gain.Interest.String() != b.Gain.Interest.String() ||
			a.Gain.Rewards.String() != b.Gain.Rewards.String() || a.Gain.Fees.String() != b.Gain.Fees.String() ||
			(a.Return == nil) != (b.Return == nil) || (a.Return != nil && a.Return.String() != b.Return.String()) {
			t.Fatalf("%s changed the figures:\nbefore %+v\nafter  %+v", when, b, a)
		}
	}
	sameMoney(after, before, "recategorizing")
	if after.Activities != 1 || len(after.Activity) != 1 {
		t.Fatalf("buy counted %d times: %+v", after.Activities, after.Activity)
	}
	buyEntry := after.Activity[0]
	if buyEntry.Kind != service.ActivityBuy || buyEntry.TransactionID == nil || *buyEntry.TransactionID != row.ID ||
		!buyEntry.Quantity.Equal(decimal.NewFromInt(20)) || buyEntry.Symbol != "PUNPAIRED" ||
		!buyEntry.Value.Equal(decimal.NewFromInt(-1000)) || !buyEntry.NetDeposit.Equal(decimal.NewFromInt(1000)) ||
		!buyEntry.ValueEstimated || buyEntry.CounterSymbol != "" || buyEntry.CounterQuantity != nil {
		t.Fatalf("unpaired buy activity = %+v", buyEntry)
	}
	if len(after.Holdings) != 1 || after.Holdings[0].Cost == nil || !after.Holdings[0].Cost.Equal(decimal.NewFromInt(1000)) || !after.Holdings[0].Quantity.Equal(decimal.NewFromInt(20)) {
		t.Fatalf("employee purchase should cost that day's close (20 × 50) without changing the holding: %+v", after.Holdings)
	}
	trades, err := p.svc.Trades(t.Context(), repository.PersonalBook(p.user), on(1, 1), on(2, 1))
	if err != nil || trades.TotalLegs != 1 || len(trades.ByKind) != 1 || trades.ByKind[0].LegCount != 1 ||
		trades.ByKind[0].GrossValue != "1200" {
		t.Fatalf("trade summary at today's price = %+v, err %v, want one equity leg worth 1200", trades, err)
	}

	buys, buyTotal := activityOf(t, p, func() service.PortfolioActivityQuery {
		a := activityQuery
		a.Kind = service.ActivityBuy
		return a
	}())
	if buyTotal != 1 || len(buys) != 1 || buys[0].TransactionID == nil || *buys[0].TransactionID != row.ID ||
		!buys[0].Value.Equal(decimal.NewFromInt(-1000)) || !buys[0].ValueEstimated {
		t.Fatalf("Buy filter: total %d rows %+v", buyTotal, buys)
	}
	deposits, depositTotal := activityOf(t, p, func() service.PortfolioActivityQuery {
		a := activityQuery
		a.Kind = "deposits"
		return a
	}())
	if depositTotal != 1 || len(deposits) != 1 || deposits[0].TransactionID == nil || *deposits[0].TransactionID != row.ID {
		t.Fatalf("net deposits source: total %d rows %+v", depositTotal, deposits)
	}
	all, total := activityOf(t, p, activityQuery)
	if total != 1 || len(all) != 1 || all[0].Kind != service.ActivityBuy {
		t.Fatalf("all activity: total %d rows %+v", total, all)
	}

	// Changing back restores the deposit and keeps every figure and the single
	// entry, without rewriting the ledger row.
	p.setCategory(row.ID, transfer)
	back := p.read(q)
	sameMoney(back, before, "changing back")
	if back.Activities != 1 || len(back.Activity) != 1 || back.Activity[0].Kind != service.ActivityDeposit ||
		back.Activity[0].ValueEstimated || back.NetDeposits.Deposits.String() != "1000" || !back.NetDeposits.Other.IsZero() {
		t.Fatalf("after changing back: deposits %+v activity %+v", back.NetDeposits, back.Activity)
	}
	if again, n := activityOf(t, p, service.PortfolioActivityQuery{PortfolioQuery: q, Kind: service.ActivityBuy, Limit: 50}); n != 0 || len(again) != 0 {
		t.Fatalf("Buy filter after changing back: total %d rows %+v", n, again)
	}
	if sources, n := activityOf(t, p, service.PortfolioActivityQuery{PortfolioQuery: q, Kind: "deposits", Limit: 50}); n != 1 || len(sources) != 1 {
		t.Fatalf("net deposits source after changing back: total %d rows %+v", n, sources)
	}
}

func TestPortfolio_ExplicitUnpairedBuyMissingPriceAndBoundaries(t *testing.T) {
	t.Run("missing price is still a buy with its units", func(t *testing.T) {
		p := newPortfolio(t)
		buy := categorySlugID(t, p.g, model.InvestmentBuysCategorySlug)
		unpriced := stockAsset(t, p.g, "PNOPRICE")
		broker := p.account("Broker", "investment")
		row := p.flow(broker, unpriced, on(2, 1), "20", &buy)
		p.settle()
		q := service.PortfolioQuery{Span: service.Span{From: on(2, 1), To: on(2, 2), Every: service.EveryDay}}
		r := p.read(q)
		if r.Complete || r.Activities != 1 || len(r.Activity) != 1 || r.Activity[0].Kind != service.ActivityBuy ||
			r.Activity[0].Value != nil || !r.Activity[0].Quantity.Equal(decimal.NewFromInt(20)) || !r.Activity[0].ValueEstimated ||
			r.Activity[0].TransactionID == nil || *r.Activity[0].TransactionID != row.ID {
			t.Fatalf("unpriced buy %+v, complete %t", r.Activity, r.Complete)
		}
		rows, n := activityOf(t, p, service.PortfolioActivityQuery{PortfolioQuery: q, Kind: service.ActivityBuy, Limit: 50})
		if n != 1 || len(rows) != 1 || rows[0].Value != nil || rows[0].Kind != service.ActivityBuy {
			t.Fatalf("unpriced buy filter: %d %+v", n, rows)
		}
	})

	// Separate accounts keep these cases independent of each other.
	t.Run("only an explicit positive non-cash flow is a buy", func(t *testing.T) {
		p := newPortfolio(t)
		buy := categorySlugID(t, p.g, model.InvestmentBuysCategorySlug)
		transfer := categorySlugID(t, p.g, model.TransferCategorySlug)
		rewards := categorySlugID(t, p.g, model.RewardsCategorySlug)
		stock := stockAsset(t, p.g, "PBOUNDARY")
		// A stablecoin is spent like cash even though its stored kind is crypto.
		cash := p.coin("USDT")
		p.prices(cash, on(3, 1), "1")
		acct := p.account("Boundaries", "investment")

		// A direct child of Investment Buys is explicitly a buy.
		parent := buy
		child := &model.Category{Name: "Employer shares", Slug: "employer-shares-" + time.Now().Format("150405.000000000"), ParentID: &parent}
		if err := p.g.Create(child).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.g.Unscoped().Delete(child) })

		childTx := p.flow(acct, stock, on(3, 1), "6", &child.ID)
		transferTx := p.flow(acct, stock, on(3, 1), "5", &transfer)
		rewardTx := p.flow(acct, stock, on(3, 1), "4", &rewards)
		cashTx := p.flow(acct, p.usd, on(3, 1), "100", &buy)
		stableTx := p.flow(acct, cash, on(3, 1), "50", &buy)
		outTx := p.flow(acct, stock, on(3, 1), "-3", &buy)
		plainTx := p.flow(acct, stock, on(3, 1), "2", nil)
		unpairedLeg := &model.Transaction{UserID: p.user, AccountID: acct, AssetID: stock, CategoryID: &buy, Kind: model.KindTradeLeg,
			Amount: decimal.NewFromInt(2), TransactionDate: on(3, 1), Source: "manual"}
		if err := p.g.Create(unpairedLeg).Error; err != nil {
			t.Fatal(err)
		}
		p.settle()
		q := service.PortfolioQuery{Span: service.Span{From: on(3, 1), To: on(3, 2), Every: service.EveryDay}}
		rows, _ := activityOf(t, p, service.PortfolioActivityQuery{PortfolioQuery: q, Limit: 50})
		kinds := map[int64]string{}
		for _, a := range rows {
			if a.TransactionID == nil {
				continue
			}
			if a.Kind == service.ActivityPriced {
				continue
			}
			kinds[*a.TransactionID] = a.Kind
		}
		wantKinds := map[int64]string{
			childTx.ID: service.ActivityBuy, transferTx.ID: service.ActivityDeposit, rewardTx.ID: service.ActivityReward,
			cashTx.ID: service.ActivityDeposit, stableTx.ID: service.ActivityDeposit, outTx.ID: service.ActivityWithdrawal,
			plainTx.ID: service.ActivityDeposit, unpairedLeg.ID: service.ActivityDeposit,
		}
		for id, wantKind := range wantKinds {
			if kinds[id] != wantKind {
				t.Errorf("transaction %d kind = %q, want %q (all %v)", id, kinds[id], wantKind, kinds)
			}
		}
		buys, n := activityOf(t, p, service.PortfolioActivityQuery{PortfolioQuery: q, Kind: service.ActivityBuy, Limit: 50})
		if n != 1 || len(buys) != 1 || buys[0].TransactionID == nil || *buys[0].TransactionID != childTx.ID {
			t.Fatalf("Buy filter boundary = %d %+v", n, buys)
		}
	})
}

func TestPortfolio_ExplicitUnpairedBuysWithPairedTradesAndStockPlan(t *testing.T) {
	t.Run("paired trades keep priority across dates and securities", func(t *testing.T) {
		p := newPortfolio(t)
		buy := categorySlugID(t, p.g, model.InvestmentBuysCategorySlug)
		first, second := stockAsset(t, p.g, "PBUYONE"), stockAsset(t, p.g, "PBUYTWO")
		p.prices(first, on(4, 1), "50", on(4, 2), "50", on(4, 3), "60")
		p.prices(second, on(4, 2), "20", on(4, 3), "20")
		broker := p.account("Broker", "investment")
		unpairedOne := p.flow(broker, first, on(4, 1), "20", &buy)
		p.trade(broker, on(4, 2), second, "5", p.usd, "100")
		unpairedTwo := p.flow(broker, second, on(4, 3), "10", &buy)
		reward := p.flow(broker, first, on(4, 3), "2", func() *int64 {
			id := categorySlugID(t, p.g, model.RewardsCategorySlug)
			return &id
		}())
		p.settle()
		q := service.PortfolioQuery{Span: service.Span{From: on(4, 1), To: on(5, 16), Every: service.EveryDay}}
		r := p.read(q)
		buys, n := activityOf(t, p, service.PortfolioActivityQuery{PortfolioQuery: q, Kind: service.ActivityBuy, Limit: 50})
		if n != 3 || len(buys) != 3 {
			t.Fatalf("Buy filter = %d %+v", n, buys)
		}
		seen := map[int64]int{}
		for _, a := range buys {
			if a.TransactionID != nil {
				seen[*a.TransactionID]++
			}
		}
		if seen[unpairedOne.ID] != 1 || seen[unpairedTwo.ID] != 1 || seen[reward.ID] != 0 {
			t.Fatalf("buy rows by transaction = %v (reward %d)", seen, reward.ID)
		}
		pairedFound := false
		for _, a := range r.Activity {
			if a.Kind == service.ActivityBuy && a.CounterSymbol == "USD" {
				pairedFound = true
				if !a.Quantity.Equal(decimal.NewFromInt(5)) || !a.Value.Equal(decimal.NewFromInt(-100)) ||
					a.ValueEstimated || a.CounterQuantity == nil || !a.CounterQuantity.Equal(decimal.NewFromInt(-100)) || !a.NetDeposit.IsZero() {
					t.Fatalf("paired buy changed: %+v", a)
				}
			}
		}
		if !pairedFound {
			t.Fatalf("latest activity lost the paired buy: %+v", r.Activity)
		}
		latest := map[int64]bool{}
		for _, a := range r.Activity {
			if a.TransactionID != nil {
				latest[*a.TransactionID] = true
			}
		}
		if !latest[unpairedOne.ID] || !latest[unpairedTwo.ID] {
			t.Fatalf("latest activity ids = %v, want both unpaired buys", latest)
		}
		if r.Activities != 4 {
			t.Fatalf("activity count = %d, want two buys, one paired buy and one reward", r.Activities)
		}
		want(t, "deposits", r.NetDeposits.Deposits, "1200") // 20*50 + 10*20; the reward is income
		want(t, "other", r.NetDeposits.Other, "0")
	})

	t.Run("tracked stock plan keeps start plus deposits plus gain", func(t *testing.T) {
		p := newPortfolio(t)
		buy := categorySlugID(t, p.g, model.InvestmentBuysCategorySlug)
		stock := stockAsset(t, p.g, "PBUYPLAN")
		p.prices(stock, on(4, 1), "10", on(5, 1), "12")
		plan := p.account("Equity plan", "investment")
		p.entry(plan, stock, on(4, 1), "100", model.KindOpeningBalance)
		row := p.flow(plan, stock, on(4, 10), "20", &buy)
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(4, 1).Add(12*time.Hour), "100", "100")
		seedVestComplete(t, p.g, p.user, plan, stock, on(5, 14).Add(12*time.Hour), "120", "120")
		t.Cleanup(func() { p.g.Unscoped().Where("account_id = ?", plan).Delete(&model.HoldingVestingEvidence{}) })
		q := service.PortfolioQuery{Span: service.Span{From: on(4, 2), To: on(5, 16), Every: service.EveryDay}}
		r := p.read(q)
		want(t, "start", r.Start, "1000")
		want(t, "deposits", r.NetDeposits.Deposits, "200")
		want(t, "other", r.NetDeposits.Other, "0")
		want(t, "end", r.End, "1440")
		want(t, "gain", r.Gain.Total, "240")
		if r.Return == nil || !r.Return.Equal(decimal.RequireFromString("0.2")) {
			t.Fatalf("return = %v, want 0.2", r.Return)
		}
		rows, n := activityOf(t, p, service.PortfolioActivityQuery{PortfolioQuery: q, Kind: service.ActivityBuy, Limit: 50})
		if n != 1 || len(rows) != 1 || rows[0].TransactionID == nil || *rows[0].TransactionID != row.ID ||
			!rows[0].Value.Equal(decimal.NewFromInt(-200)) || !rows[0].Quantity.Equal(decimal.NewFromInt(20)) {
			t.Fatalf("stock plan buy = %d %+v", n, rows)
		}
	})
}

// A split changes the units and the price of a unit the opposite way. It is no
// deposit, no income and no gain, and the return goes on across it.
func TestPortfolio_StockSplit(t *testing.T) {
	p := newPortfolio(t)
	stock := stockAsset(t, p.g, "PSPLIT")
	p.prices(stock, on(1, 2), "600", on(2, 2), "660", on(3, 2), "110", on(4, 2), "330", on(5, 1), "363")
	broker := p.account("Broker", "investment")
	p.entry(broker, stock, on(1, 2), "10", model.TransferCategorySlug)
	split := p.entry(broker, stock, on(3, 2), "50", model.StockSplitsCategorySlug)
	p.entry(broker, stock, on(4, 2), "-40", model.StockSplitsCategorySlug)
	p.settle()
	q := service.PortfolioQuery{Span: service.Span{From: on(1, 1), To: on(5, 16), Every: service.EveryDay}}
	r := p.read(q)
	want(t, "end", r.End, "7260")
	want(t, "deposits", r.NetDeposits.Total, "6000")
	want(t, "market gain", r.Gain.Market, "1260")
	want(t, "rewards", r.Gain.Rewards, "0")
	if r.Return == nil || !r.Return.Round(4).Equal(decimal.RequireFromString("0.21")) {
		t.Errorf("return = %v, want 0.21", r.Return)
	}
	rows, n := activityOf(t, p, service.PortfolioActivityQuery{PortfolioQuery: q, Kind: service.ActivitySplit, Limit: 50})
	if n != 2 || rows[1].TransactionID == nil || *rows[1].TransactionID != split.ID || rows[1].Value != nil ||
		!rows[1].Quantity.Equal(decimal.NewFromInt(50)) || !rows[1].NetDeposit.IsZero() {
		t.Errorf("splits = %+v", rows)
	}
}
