package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/household"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

func stockAsset(t *testing.T, g *gorm.DB, symbol string) int64 {
	t.Helper()
	name := symbol + " Inc"
	a := &model.Asset{Symbol: symbol, Kind: model.AssetKindEquity, DisplayName: &name, Precision: 4}
	if err := g.Create(a).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(a) })
	return a.ID
}

func decp(s string) *decimal.Decimal {
	v := decimal.RequireFromString(s)
	return &v
}

func seedVestComplete(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, at time.Time, quantity, vested string) {
	t.Helper()
	q, v := decimal.RequireFromString(quantity), decimal.RequireFromString(vested)
	row := &model.HoldingVestingEvidence{
		UserID: userID, AccountID: accountID, AssetID: assetID, AsOf: at, Source: "plaid",
		Quantity: decp(quantity), VestedQuantity: decp(vested), UnvestedQuantity: decp(q.Sub(v).String()),
		UnknownQuantity: decp("0"), Currency: "USD", State: model.VestingComplete, StockPlan: true,
	}
	if err := g.Create(row).Error; err != nil {
		t.Fatal(err)
	}
}

func seedVestUnknown(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, at time.Time, quantity, reason string, stockPlan bool) {
	t.Helper()
	row := &model.HoldingVestingEvidence{
		UserID: userID, AccountID: accountID, AssetID: assetID, AsOf: at, Source: "plaid",
		Quantity: decp(quantity), UnknownQuantity: decp(quantity), Currency: "USD",
		State: model.VestingUnknown, Reason: reason, StockPlan: stockPlan,
	}
	if err := g.Create(row).Error; err != nil {
		t.Fatal(err)
	}
}

func pointsByDate(points []service.NetWorthPoint) map[string]service.NetWorthPoint {
	out := map[string]service.NetWorthPoint{}
	for _, p := range points {
		out[p.Date] = p
	}
	return out
}

func TestVestingNetWorth(t *testing.T) {
	ctx := context.Background()

	t.Run("vesting adds to net worth once and price growth follows", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "NVEST1")
		p.prices(stock, on(5, 1), "10", on(5, 2), "10", on(5, 3), "11")
		broker := p.account("Stock plan", "investment")
		p.entry(broker, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.settle()
		seedVestComplete(t, p.g, p.user, broker, stock, on(5, 1).Add(12*time.Hour), "100", "40")
		seedVestComplete(t, p.g, p.user, broker, stock, on(5, 2).Add(12*time.Hour), "100", "50")

		var before []model.Transaction
		if err := p.g.Where("account_id = ?", broker).Order("id").Find(&before).Error; err != nil {
			t.Fatal(err)
		}
		points, err := p.svc.NetWorth(ctx, repository.PersonalBook(p.user), service.Span{From: on(5, 1), To: on(5, 4), Every: service.EveryDay})
		if err != nil {
			t.Fatal(err)
		}
		byDate := pointsByDate(points)
		for date, want := range map[string]string{"2026-05-01": "400", "2026-05-02": "500", "2026-05-03": "550"} {
			point, ok := byDate[date]
			if !ok {
				t.Fatalf("missing net worth point %s: %+v", date, points)
			}
			if point.Total != want || !point.Complete {
				t.Errorf("%s total = %s complete=%t, want %s complete", date, point.Total, point.Complete, want)
			}
		}
		// Reading again from history gives the same values.
		again, err := p.svc.NetWorth(ctx, repository.PersonalBook(p.user), service.Span{From: on(5, 1), To: on(5, 4), Every: service.EveryDay})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.EqualFunc(points, again, func(a, b service.NetWorthPoint) bool { return a.Total == b.Total && a.Complete == b.Complete }) {
			t.Errorf("history changed on reread: %+v vs %+v", points, again)
		}
		var after []model.Transaction
		if err := p.g.Where("account_id = ?", broker).Order("id").Find(&after).Error; err != nil {
			t.Fatal(err)
		}
		if len(after) != len(before) {
			t.Fatalf("ledger rows changed: %d -> %d", len(before), len(after))
		}
		for i := range before {
			if !before[i].Amount.Equal(after[i].Amount) || before[i].Kind != after[i].Kind {
				t.Errorf("ledger row %d changed: %+v -> %+v", before[i].ID, before[i], after[i])
			}
		}
	})

	t.Run("same asset in a stock plan and an ordinary account is not deducted globally", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "NVEST2")
		p.prices(stock, on(5, 1), "10")
		plan := p.account("Equity plan", "investment")
		ordinary := p.account("Broker", "investment")
		p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.entry(ordinary, stock, on(5, 1), "60", model.KindOpeningBalance)
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(5, 1).Add(12*time.Hour), "100", "40")
		points, err := p.svc.NetWorth(ctx, repository.PersonalBook(p.user), service.Span{From: on(5, 1), To: on(5, 2), Every: service.EveryDay})
		if err != nil {
			t.Fatal(err)
		}
		point := pointsByDate(points)["2026-05-01"]
		if point.Total != "1000" || !point.Complete {
			t.Errorf("net worth = %s complete=%t, want 1000 complete", point.Total, point.Complete)
		}
		held, err := repository.NewDashboardRepository(p.g).HoldingsAt(ctx, repository.Accounts(plan, ordinary), on(5, 2))
		if err != nil {
			t.Fatal(err)
		}
		if len(held) != 1 {
			t.Fatalf("holdings = %+v", held)
		}
		h := held[0]
		if h.Quantity.String() != "160" || h.CountedQuantity.String() != "100" || h.UnvestedQuantity.String() != "60" || h.VestingState != model.VestingComplete {
			t.Errorf("split = total %s counted %s unvested %s state %s", h.Quantity, h.CountedQuantity, h.UnvestedQuantity, h.VestingState)
		}
	})

	t.Run("all unvested counts zero but remains complete", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "NVEST3")
		p.prices(stock, on(5, 1), "10")
		plan := p.account("New award", "investment")
		p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(5, 1).Add(12*time.Hour), "100", "0")
		points, err := p.svc.NetWorth(ctx, repository.PersonalBook(p.user), service.Span{From: on(5, 1), To: on(5, 2), Every: service.EveryDay})
		if err != nil {
			t.Fatal(err)
		}
		point := pointsByDate(points)["2026-05-01"]
		if point.Total != "0" || !point.Complete {
			t.Errorf("all-unvested net worth = %s complete=%t, want 0 complete", point.Total, point.Complete)
		}
	})

	t.Run("a report from before vesting was known stays unknown", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "NVEST4")
		p.prices(stock, on(5, 1), "10", on(5, 2), "10")
		plan := linkedBrokerage(t, p.g, p.user, "Legacy plan", "legacy-plan")
		reportedOpening(t, p.g, p.user, plan, stock, "100", on(5, 1), on(5, 1).Add(12*time.Hour), "")
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(5, 2).Add(12*time.Hour), "100", "40")
		points, err := p.svc.NetWorth(ctx, repository.PersonalBook(p.user), service.Span{From: on(5, 1), To: on(5, 3), Every: service.EveryDay})
		if err != nil {
			t.Fatal(err)
		}
		byDate := pointsByDate(points)
		if day1 := byDate["2026-05-01"]; day1.Total != "0" || day1.Complete {
			t.Errorf("day before first evidence = %+v, want unknown partial (0, incomplete)", day1)
		}
		if day2 := byDate["2026-05-02"]; day2.Total != "400" || !day2.Complete {
			t.Errorf("first evidence day = %+v, want 400 complete", day2)
		}
	})

	t.Run("missing current vesting keeps last known vested part and marks partial", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "NVEST5")
		p.prices(stock, on(5, 1), "10", on(5, 2), "10")
		plan := p.account("Plan", "investment")
		p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(5, 1).Add(12*time.Hour), "100", "40")
		seedVestUnknown(t, p.g, p.user, plan, stock, on(5, 2).Add(12*time.Hour), "100", "Vesting details missing from this report", true)
		points, err := p.svc.NetWorth(ctx, repository.PersonalBook(p.user), service.Span{From: on(5, 1), To: on(5, 3), Every: service.EveryDay})
		if err != nil {
			t.Fatal(err)
		}
		byDate := pointsByDate(points)
		if day2 := byDate["2026-05-02"]; day2.Total != "400" || day2.Complete {
			t.Errorf("missing current evidence = %+v, want 400 partial", day2)
		}
		held, err := repository.NewDashboardRepository(p.g).HoldingsAt(ctx, repository.Accounts(plan), on(5, 3))
		if err != nil {
			t.Fatal(err)
		}
		if len(held) != 1 || held[0].VestingState != model.VestingPartial || held[0].CountedQuantity.String() != "40" ||
			held[0].UnknownVestingQuantity.String() != "60" || held[0].VestingReason == "" {
			t.Errorf("partial holding = %+v", held)
		}
	})

	t.Run("missing price leaves the holding unpriced and partial", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "NVEST6")
		plan := p.account("Plan", "investment")
		p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(5, 1).Add(12*time.Hour), "100", "40")
		points, err := p.svc.NetWorth(ctx, repository.PersonalBook(p.user), service.Span{From: on(5, 1), To: on(5, 2), Every: service.EveryDay})
		if err != nil {
			t.Fatal(err)
		}
		point := pointsByDate(points)["2026-05-01"]
		if point.Complete || point.Total != "0" {
			t.Errorf("unpriced vesting = %+v, want 0 incomplete", point)
		}
	})
}

// A day that no vesting report describes counts the units of the ledger, less
// the awards that a report brought into it. Every report agrees on that.
func TestOwnedUnitsOfPastDays(t *testing.T) {
	type entry struct {
		day    time.Time
		amount string
	}
	connected := on(5, 7).Add(15 * time.Hour)
	for i, tc := range []struct {
		name string
		// opening is what the first bank report wrote, less the entries it
		// covers. A report without vested says nothing about vesting.
		opening, reported, vested string
		opens                     time.Time
		entries                   []entry
		// later is what the bank says from May 9 on.
		later, laterVested string
		ordinary           bool
		want               map[string]string
		partial            []string
		joined             string
	}{
		{
			// The bank lists its awards in rows of their own, so it wrote no opening.
			name: "imported history, then the bank", reported: "130", vested: "90",
			entries: []entry{{on(4, 10), "60"}, {on(4, 20), "50"}, {on(5, 3), "-20"}},
			want: map[string]string{
				"2026-04-15": "600", "2026-04-25": "1100", "2026-05-02": "1100", "2026-05-03": "900",
				"2026-05-06": "900", "2026-05-07": "900", "2026-05-08": "900", "2026-05-14": "900",
			},
		},
		{
			name: "only the bank's reports", opening: "100", opens: on(5, 7), reported: "100", vested: "40",
			want:   map[string]string{"2026-05-07": "400", "2026-05-08": "400", "2026-05-14": "400"},
			joined: "2026-05-07 400",
		},
		{
			name: "an opening with awards that vest later", opening: "90", opens: on(4, 10), reported: "100", vested: "40",
			entries: []entry{{on(4, 20), "15"}, {on(5, 3), "-5"}, {on(5, 11), "-10"}},
			later:   "100", laterVested: "70",
			want: map[string]string{
				"2026-04-10": "300", "2026-04-25": "450", "2026-05-06": "400", "2026-05-07": "400", "2026-05-08": "400",
				"2026-05-09": "700", "2026-05-10": "700", "2026-05-11": "600",
			},
			joined: "2026-04-10 300",
		},
		{
			name: "a report that does not say what is vested", opening: "90", opens: on(4, 10), reported: "100",
			entries: []entry{{on(4, 20), "10"}},
			want:    map[string]string{"2026-04-10": "0", "2026-04-25": "100", "2026-05-06": "100", "2026-05-07": "100", "2026-05-14": "100"},
			partial: []string{"2026-04-10", "2026-04-25", "2026-05-06", "2026-05-07", "2026-05-14"},
		},
		{
			name: "an ordinary account", opening: "90", opens: on(4, 10), reported: "100", ordinary: true,
			entries: []entry{{on(4, 20), "10"}},
			want:    map[string]string{"2026-04-10": "900", "2026-04-25": "1000", "2026-05-06": "1000", "2026-05-08": "1000"},
			joined:  "2026-04-10 900",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPortfolio(t)
			name := fmt.Sprintf("OWNED%d", i)
			stock := stockAsset(t, p.g, name)
			p.prices(stock, on(4, 9), "10", on(5, 14), "10")
			plan := linkedBrokerage(t, p.g, p.user, name, name)
			for _, e := range tc.entries {
				p.entry(plan, stock, e.day, e.amount, "transfer")
			}
			if tc.opening != "" {
				row := reportedOpening(t, p.g, p.user, plan, stock, tc.reported, tc.opens, connected, "")
				if err := p.g.Model(row).Update("amount", decimal.RequireFromString(tc.opening)).Error; err != nil {
					t.Fatal(err)
				}
			}
			// Money that was there before makes the opening a change to compare.
			p.entry(p.account("Cash", "checking"), p.usd, on(4, 1), "1000", model.KindOpeningBalance)
			p.settle()
			switch {
			case tc.ordinary:
			case tc.vested == "":
				seedVestUnknown(t, p.g, p.user, plan, stock, connected, tc.reported, "The bank left it out", true)
			default:
				seedVestComplete(t, p.g, p.user, plan, stock, connected, tc.reported, tc.vested)
			}
			if tc.later != "" {
				seedVestComplete(t, p.g, p.user, plan, stock, on(5, 9).Add(15*time.Hour), tc.later, tc.laterVested)
			}

			points, err := p.svc.NetWorth(t.Context(), repository.PersonalBook(p.user), service.Span{From: on(4, 9), To: on(5, 15), Every: service.EveryDay})
			if err != nil {
				t.Fatal(err)
			}
			joined := ""
			for _, point := range points {
				for _, j := range point.Joined {
					joined += j.Date + " " + j.Value
				}
			}
			if joined != tc.joined {
				t.Errorf("joined = %q, want %q", joined, tc.joined)
			}
			netWorth := pointsByDate(points)
			report := p.read(service.PortfolioQuery{Span: service.Span{From: on(4, 9), To: on(5, 15), Every: service.EveryDay}})
			value := map[string]service.PortfolioPoint{}
			for _, point := range report.Points {
				value[point.Date] = point
			}
			for day, want := range tc.want {
				complete := !slices.Contains(tc.partial, day)
				if point := netWorth[day]; point.Total != decimal.RequireFromString(want).Add(decimal.NewFromInt(1000)).String() || point.Complete != complete {
					t.Errorf("%s: net worth %s complete %t, want 1000 + %s %t", day, point.Total, point.Complete, want, complete)
				}
				if point := value[day]; point.Value.String() != want || point.Complete != complete {
					t.Errorf("%s: portfolio %s complete %t, want %s %t", day, point.Value, point.Complete, want, complete)
				}
			}
			want(t, "gain", report.Gain.Total, "0")
			want(t, "total", report.End, tc.want[slices.Max(slices.Collect(maps.Keys(tc.want)))])
		})
	}
}

// The bank lists a grant in several rows, so its total replaces the ledger today.
// The awards in it are neither an arrival nor a departure.
func TestAwardsOfTheBankAreNoActivity(t *testing.T) {
	p := newPortfolio(t)
	today := on(5, 14)
	p.svc.SetClock(func() time.Time { return today.Add(20 * time.Hour) })
	stock := stockAsset(t, p.g, "PARTS")
	p.prices(stock, on(4, 9), "10", today, "10")
	plan := linkedBrokerage(t, p.g, p.user, "PARTS", "PARTS")
	p.entry(plan, stock, on(4, 10), "90", "transfer")
	p.settle()
	at := today.Add(15 * time.Hour)
	seedVestComplete(t, p.g, p.user, plan, stock, at, "130", "90")
	item := model.PlaidItem{UserID: p.user, PlaidItemID: "PARTS", AccessTokenEnc: []byte("fixture")}
	if err := p.g.Create(&item).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.g.Unscoped().Delete(&item) })
	if err := p.g.Exec(`INSERT INTO plaid_holding_links (account_id, plaid_item_id, security_id, symbol, security_name, source_asset_id, ambiguous, as_of, present,
		quantity, parts, vested_quantity, unvested_quantity, unknown_quantity, vesting_state, stock_plan, confirmed_quantity, confirmed_vested_quantity, confirmed_as_of)
		VALUES (?, ?, 'parts', 'PARTS', 'Parts', ?, false, ?, true, 130, '[{"quantity":"90"},{"quantity":"40"}]', 90, 40, 0, 'complete', true, 130, 90, ?)`,
		plan, item.ID, stock, at, at).Error; err != nil {
		t.Fatal(err)
	}
	q := service.PortfolioQuery{Span: service.Span{From: on(5, 1), To: today.AddDate(0, 0, 1), Every: service.EveryDay}}
	report := p.read(q)
	want(t, "start", report.Start, "900")
	want(t, "end", report.End, "900")
	want(t, "deposits", report.NetDeposits.Total, "0")
	want(t, "gain", report.Gain.Total, "0")
	if h := holdingOf(t, report, stock); h.UnvestedQuantity == nil || h.UnvestedQuantity.String() != "40" {
		t.Errorf("holding = %+v, want 40 awards beside it", h)
	}
	rows, n, err := p.svc.PortfolioActivity(t.Context(), repository.PersonalBook(p.user), service.PortfolioActivityQuery{PortfolioQuery: q, Limit: 10})
	if err != nil || n != 0 {
		t.Errorf("activity = %+v, err %v, want none", rows, err)
	}
}

func TestPortfolioVesting(t *testing.T) {
	ctx := context.Background()
	span := func(from, to time.Time) service.PortfolioQuery {
		return service.PortfolioQuery{Span: service.Span{From: from, To: to, Every: service.EveryDay}}
	}
	findPoint := func(t *testing.T, report *service.Portfolio, date string) service.PortfolioPoint {
		t.Helper()
		for _, p := range report.Points {
			if p.Date == date {
				return p
			}
		}
		t.Fatalf("no point %s in %+v", date, report.Points)
		return service.PortfolioPoint{}
	}

	t.Run("vesting increase is no gain and later price grows", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "PVEST1")
		p.prices(stock, on(4, 30), "10", on(5, 1), "10", on(5, 2), "10", on(5, 3), "11")
		plan := p.account("Plan", "investment")
		p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(4, 30).Add(12*time.Hour), "100", "40")
		seedVestComplete(t, p.g, p.user, plan, stock, on(5, 2).Add(12*time.Hour), "100", "50")

		r := p.read(span(on(5, 1), on(5, 4)))
		want(t, "start", r.Start, "400")
		want(t, "end", r.End, "550")
		want(t, "deposits total", r.NetDeposits.Total, "100")
		want(t, "deposits other", r.NetDeposits.Other, "100")
		want(t, "gain", r.Gain.Total, "50")
		want(t, "market gain", r.Gain.Market, "50")
		if r.Return == nil || !r.Return.Equal(decimal.RequireFromString("0.1")) || !r.Complete {
			t.Errorf("return=%v complete=%t", r.Return, r.Complete)
		}
		if pt := findPoint(t, r, "2026-05-02"); !pt.Value.Equal(decimal.RequireFromString("500")) || !pt.Gain.IsZero() {
			t.Errorf("vesting day point = %+v, want value 500 gain 0", pt)
		}
		if pt := findPoint(t, r, "2026-05-03"); !pt.Value.Equal(decimal.RequireFromString("550")) || !pt.Gain.Equal(decimal.RequireFromString("50")) {
			t.Errorf("price day point = %+v, want value 550 gain 50", pt)
		}
		h := holdingOf(t, r, stock)
		if h.Quantity.String() != "100" || h.VestedQuantity == nil || h.VestedQuantity.String() != "50" ||
			h.UnvestedQuantity == nil || h.UnvestedQuantity.String() != "50" ||
			h.VestingState != model.VestingComplete || h.Cost != nil {
			t.Errorf("holding = %+v", h)
		}
		if part := h.Accounts[0]; part.Quantity.String() != "100" || part.VestedQuantity == nil || part.VestedQuantity.String() != "50" {
			t.Errorf("holding account = %+v, want 50 of 100 vested", part)
		}
		want(t, "holding start", h.Start, "400")
		want(t, "holding net invested", h.NetInvested, "100")
		want(t, "holding gain", h.Gain.Total, "50")
		if h.Value == nil {
			t.Fatal("holding value missing")
		}
		want(t, "holding value", *h.Value, "550")
	})

	t.Run("existing sale trade is not counted twice", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "PVEST2")
		p.prices(stock, on(4, 30), "10", on(5, 1), "10", on(5, 2), "10")
		plan := p.account("Plan", "investment")
		p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.trade(plan, on(5, 2), p.usd, "100", stock, "10")
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(4, 30).Add(12*time.Hour), "100", "40")
		seedVestComplete(t, p.g, p.user, plan, stock, on(5, 2).Add(12*time.Hour), "90", "30")
		var before []model.Transaction
		if err := p.g.Where("account_id = ?", plan).Order("id").Find(&before).Error; err != nil {
			t.Fatal(err)
		}

		r := p.read(span(on(5, 1), on(5, 3)))
		want(t, "start", r.Start, "400")
		want(t, "end", r.End, "400")
		want(t, "net deposits", r.NetDeposits.Total, "0")
		want(t, "gain", r.Gain.Total, "0")
		h := holdingOf(t, r, stock)
		if h.Quantity.String() != "90" || h.VestedQuantity == nil || h.VestedQuantity.String() != "30" ||
			h.UnvestedQuantity == nil || h.UnvestedQuantity.String() != "60" || h.Value == nil || !h.Value.Equal(decimal.NewFromInt(300)) {
			t.Errorf("stock holding = %+v", h)
		}
		var after []model.Transaction
		if err := p.g.Where("account_id = ?", plan).Order("id").Find(&after).Error; err != nil {
			t.Fatal(err)
		}
		if len(after) != len(before) {
			t.Fatalf("transaction rows changed: %d -> %d", len(before), len(after))
		}
		for i := range before {
			if !before[i].Amount.Equal(after[i].Amount) || before[i].Kind != after[i].Kind || !before[i].TransactionDate.Equal(after[i].TransactionDate) {
				t.Errorf("ledger row changed: %+v -> %+v", before[i], after[i])
			}
		}
	})

	t.Run("sale above the close price is gain not vesting coverage", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "PVEST9")
		p.prices(stock, on(4, 30), "10", on(5, 1), "10", on(5, 2), "10")
		plan := p.account("Plan", "investment")
		p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.trade(plan, on(5, 2), p.usd, "120", stock, "10")
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(4, 30).Add(12*time.Hour), "100", "40")
		seedVestComplete(t, p.g, p.user, plan, stock, on(5, 2).Add(12*time.Hour), "90", "30")

		r := p.read(span(on(5, 1), on(5, 3)))
		want(t, "start", r.Start, "400")
		want(t, "end", r.End, "420")
		want(t, "net deposits", r.NetDeposits.Total, "0")
		want(t, "gain", r.Gain.Total, "20")
		if pt := findPoint(t, r, "2026-05-02"); !pt.Value.Equal(decimal.RequireFromString("420")) || !pt.Gain.Equal(decimal.RequireFromString("20")) {
			t.Errorf("sale day point = %+v, want value 420 gain 20", pt)
		}
		h := holdingOf(t, r, stock)
		if h.Quantity.String() != "90" || h.VestedQuantity == nil || h.VestedQuantity.String() != "30" ||
			h.UnvestedQuantity == nil || h.UnvestedQuantity.String() != "60" || h.Value == nil || !h.Value.Equal(decimal.NewFromInt(300)) {
			t.Errorf("stock holding = %+v", h)
		}
	})

	t.Run("sale above close plus new vesting splits gain from coverage", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "PVEST10")
		p.prices(stock, on(4, 30), "10", on(5, 1), "10", on(5, 2), "10")
		plan := p.account("Plan", "investment")
		p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.trade(plan, on(5, 2), p.usd, "120", stock, "10")
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(4, 30).Add(12*time.Hour), "100", "40")
		seedVestComplete(t, p.g, p.user, plan, stock, on(5, 2).Add(12*time.Hour), "90", "50")

		r := p.read(span(on(5, 1), on(5, 3)))
		want(t, "start", r.Start, "400")
		want(t, "end", r.End, "620")
		want(t, "net deposits", r.NetDeposits.Total, "200")
		want(t, "gain", r.Gain.Total, "20")
		h := holdingOf(t, r, stock)
		if h.Quantity.String() != "90" || h.VestedQuantity == nil || h.VestedQuantity.String() != "50" ||
			h.UnvestedQuantity == nil || h.UnvestedQuantity.String() != "40" || h.Value == nil || !h.Value.Equal(decimal.NewFromInt(500)) {
			t.Errorf("stock holding = %+v", h)
		}
	})

	t.Run("recorded transfer of a partially vested holding does not double count", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "PVEST3")
		p.prices(stock, on(5, 1), "10", on(5, 2), "10")
		plan := p.account("Plan", "investment")
		p.entry(plan, stock, on(5, 2), "100", "transfer")
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(5, 2).Add(12*time.Hour), "100", "40")
		r := p.read(span(on(5, 1), on(5, 3)))
		want(t, "end", r.End, "400")
		want(t, "net deposits", r.NetDeposits.Total, "400")
		want(t, "gain", r.Gain.Total, "0")
		h := holdingOf(t, r, stock)
		if h.VestedQuantity == nil || h.VestedQuantity.String() != "40" || h.UnvestedQuantity == nil || h.UnvestedQuantity.String() != "60" {
			t.Errorf("holding split = %+v", h)
		}
	})

	t.Run("ordinary account with same asset keeps all its units", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "PVEST4")
		p.prices(stock, on(4, 30), "10", on(5, 1), "10")
		plan, ordinary := p.account("Plan", "investment"), p.account("Broker", "investment")
		p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.entry(ordinary, stock, on(5, 1), "60", model.KindOpeningBalance)
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(4, 30).Add(12*time.Hour), "100", "40")
		r := p.read(span(on(5, 1), on(5, 2)))
		want(t, "end", r.End, "1000")
		h := holdingOf(t, r, stock)
		if h.Quantity.String() != "160" || h.VestedQuantity == nil || h.VestedQuantity.String() != "100" ||
			h.UnvestedQuantity == nil || h.UnvestedQuantity.String() != "60" || h.Value == nil || !h.Value.Equal(decimal.NewFromInt(1000)) {
			t.Errorf("cross-account holding = %+v", h)
		}
	})

	t.Run("all unvested holding stays listed with zero value", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "PVEST5")
		p.prices(stock, on(4, 30), "10", on(5, 1), "10")
		plan := p.account("Plan", "investment")
		p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(4, 30).Add(12*time.Hour), "100", "0")
		r := p.read(span(on(5, 1), on(5, 2)))
		want(t, "end", r.End, "0")
		if !r.Complete {
			t.Errorf("explicit all unvested should be complete: %+v", r)
		}
		h := holdingOf(t, r, stock)
		if h.Quantity.String() != "100" || h.Value == nil || !h.Value.IsZero() || h.VestedQuantity == nil || !h.VestedQuantity.IsZero() ||
			h.UnvestedQuantity == nil || h.UnvestedQuantity.String() != "100" || h.VestingState != model.VestingComplete {
			t.Errorf("all unvested holding = %+v", h)
		}
	})

	t.Run("a report from before vesting was known stays unknown", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "PVEST6")
		p.prices(stock, on(4, 30), "10", on(5, 1), "10", on(5, 2), "10")
		plan := linkedBrokerage(t, p.g, p.user, "Plan", "old-plan")
		reportedOpening(t, p.g, p.user, plan, stock, "100", on(5, 1), on(5, 1).Add(12*time.Hour), "")
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(5, 2).Add(12*time.Hour), "100", "40")
		r := p.read(span(on(5, 1), on(5, 3)))
		if day1 := findPoint(t, r, "2026-05-01"); !day1.Value.IsZero() || day1.Complete {
			t.Errorf("day before evidence = %+v, want zero partial", day1)
		}
		day2 := findPoint(t, r, "2026-05-02")
		want(t, "day 2 value", day2.Value, "400")
		want(t, "day 2 gain", day2.Gain, "0")
		want(t, "total deposits", r.NetDeposits.Total, "400")
		want(t, "end", r.End, "400")
		want(t, "gain", r.Gain.Total, "0")
	})

	t.Run("missing current evidence keeps last known vested part partial", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "PVEST7")
		p.prices(stock, on(4, 30), "10", on(5, 1), "10", on(5, 2), "10")
		plan := p.account("Plan", "investment")
		p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(4, 30).Add(12*time.Hour), "100", "40")
		seedVestUnknown(t, p.g, p.user, plan, stock, on(5, 2).Add(12*time.Hour), "100", "Vesting details missing from this report", true)
		r := p.read(span(on(5, 1), on(5, 3)))
		want(t, "end", r.End, "400")
		want(t, "gain", r.Gain.Total, "0")
		if r.Complete {
			t.Errorf("partial vesting should make report incomplete")
		}
		day2 := findPoint(t, r, "2026-05-02")
		if day2.Complete || !day2.Value.Equal(decimal.NewFromInt(400)) {
			t.Errorf("missing evidence day = %+v", day2)
		}
		h := holdingOf(t, r, stock)
		if h.VestingState != model.VestingPartial || h.VestedQuantity == nil || h.VestedQuantity.String() != "40" ||
			h.UnknownVestingQuantity == nil || h.UnknownVestingQuantity.String() != "60" || h.VestingReason == "" {
			t.Errorf("partial holding = %+v", h)
		}
	})

	t.Run("missing price leaves holding unpriced and incomplete", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "PVEST8")
		plan := p.account("Plan", "investment")
		p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
		p.settle()
		seedVestComplete(t, p.g, p.user, plan, stock, on(4, 30).Add(12*time.Hour), "100", "40")
		r := p.read(span(on(5, 1), on(5, 2)))
		if r.Complete {
			t.Errorf("unpriced holding should be incomplete")
		}
		if len(r.Unpriced) != 1 || r.Unpriced[0].Symbol != "PVEST8" {
			t.Errorf("unpriced = %+v", r.Unpriced)
		}
		h := holdingOf(t, r, stock)
		if h.Value != nil || h.VestedQuantity == nil || h.VestedQuantity.String() != "40" {
			t.Errorf("unpriced holding = %+v", h)
		}
	})
	_ = ctx
}

// A grant with nothing vested adds nothing to the balance, and still has a
// price, so the page can say what it would be worth.
func TestUnvestedOnlyHoldingKeepsItsPrice(t *testing.T) {
	p := newPortfolio(t)
	stock, unpriced := stockAsset(t, p.g, "NVEST10"), stockAsset(t, p.g, "NVEST11")
	p.prices(stock, on(4, 30), "10")
	plan := p.account("New grant", "investment")
	for _, asset := range []int64{stock, unpriced} {
		p.entry(plan, asset, on(5, 1), "100", model.KindOpeningBalance)
	}
	p.settle()
	for _, asset := range []int64{stock, unpriced} {
		seedVestComplete(t, p.g, p.user, plan, asset, on(4, 30).Add(12*time.Hour), "100", "0")
	}

	accounts := repository.NewAccountRepository(p.g)
	assets := repository.NewAssetRepository(p.g)
	current := repository.NewCurrentPositionRepository(p.g)
	val := valuation.NewService(current, repository.NewPriceRepository(p.g), assets, accounts)
	owner, err := service.NewAccountService(p.g, accounts, assets, current).WithValuation(val).OwnerDetail(context.Background(), p.user, plan)
	if err != nil {
		t.Fatal(err)
	}
	if !owner.Balance.IsZero() || owner.Positions == nil || len(*owner.Positions) != 2 {
		t.Fatalf("balance = %s, positions = %+v", owner.Balance, owner.Positions)
	}
	for _, pos := range *owner.Positions {
		if pos.Value == nil || !pos.Value.IsZero() || pos.UnvestedQuantity == nil || pos.UnvestedQuantity.String() != "100" {
			t.Errorf("%s = %+v", pos.Symbol, pos)
		}
		if pos.AssetID == unpriced {
			if pos.Price != nil || pos.PriceAsOf != nil {
				t.Errorf("a stock without a price shows %v", pos.Price)
			}
		} else if pos.Price == nil || pos.Price.String() != "10" || pos.PriceAsOf == nil || !pos.PriceAsOf.Equal(on(4, 30)) {
			t.Errorf("price = %v from %v, want 10 from Apr 30", pos.Price, pos.PriceAsOf)
		}
	}
}

func TestVestingVisibility(t *testing.T) {
	ctx := context.Background()
	p := newPortfolio(t)
	stock := stockAsset(t, p.g, "NVEST9")
	p.prices(stock, on(4, 30), "10")
	plan := p.account("Equity award", "investment")
	p.entry(plan, stock, on(5, 1), "100", model.KindOpeningBalance)
	p.settle()
	seedVestComplete(t, p.g, p.user, plan, stock, on(4, 30).Add(12*time.Hour), "100", "40")

	accounts := repository.NewAccountRepository(p.g)
	assets := repository.NewAssetRepository(p.g)
	current := repository.NewCurrentPositionRepository(p.g)
	val := valuation.NewService(current, repository.NewPriceRepository(p.g), assets, accounts)
	detail := service.NewAccountService(p.g, accounts, assets, current).WithValuation(val)
	owner, err := detail.OwnerDetail(ctx, p.user, plan)
	if err != nil {
		t.Fatal(err)
	}
	if owner.Balance.String() != "400" || !owner.BalanceComplete || owner.VestingPartial {
		t.Errorf("account detail = balance %s complete=%t partial=%t", owner.Balance, owner.BalanceComplete, owner.VestingPartial)
	}
	if owner.Positions == nil || len(*owner.Positions) != 1 {
		t.Fatalf("positions = %+v", owner.Positions)
	}
	pos := (*owner.Positions)[0]
	if pos.Quantity.String() != "100" || pos.VestedQuantity == nil || pos.VestedQuantity.String() != "40" ||
		pos.UnvestedQuantity == nil || pos.UnvestedQuantity.String() != "60" || pos.VestingState != model.VestingComplete || pos.Value == nil || pos.Value.String() != "400" {
		t.Errorf("position detail = %+v", pos)
	}

	// Account, summary, allocation, net worth and portfolio agree on 400.
	personal := repository.PersonalBook(p.user)
	summary, err := p.svc.Summarize(ctx, personal, service.PeriodCurrentMonth)
	if err != nil {
		t.Fatal(err)
	}
	if summary.NetWorth != owner.Balance.String() || !summary.NetWorthComplete {
		t.Errorf("summary = %s complete=%t, account = %s", summary.NetWorth, summary.NetWorthComplete, owner.Balance)
	}
	allocation, err := p.svc.Allocation(ctx, personal)
	if err != nil {
		t.Fatal(err)
	}
	if len(allocation) != 1 || allocation[0].Value != "400" || !allocation[0].Complete {
		t.Errorf("allocation = %+v", allocation)
	}
	dashAccounts, err := p.svc.Accounts(ctx, personal)
	if err != nil {
		t.Fatal(err)
	}
	var planBalance *service.AccountBalance
	for i := range dashAccounts {
		if dashAccounts[i].AccountID == plan {
			planBalance = &dashAccounts[i]
		}
	}
	if planBalance == nil || planBalance.Balance != "400" || !planBalance.Complete {
		t.Errorf("dashboard accounts = %+v", dashAccounts)
	}
	nw, err := p.svc.NetWorth(ctx, personal, service.Span{From: on(5, 1), To: on(5, 2), Every: service.EveryDay})
	if err != nil {
		t.Fatal(err)
	}
	if point := pointsByDate(nw)["2026-05-01"]; point.Total != "400" || !point.Complete {
		t.Errorf("net worth point = %+v", point)
	}
	portfolio, err := p.svc.Portfolio(ctx, personal, service.PortfolioQuery{Span: service.Span{From: on(5, 1), To: on(5, 2), Every: service.EveryDay}})
	if err != nil {
		t.Fatal(err)
	}
	if portfolio.End.String() != "400" || len(portfolio.Accounts) != 1 || portfolio.Accounts[0].Value.String() != "400" {
		t.Errorf("portfolio = end %s accounts %+v", portfolio.End, portfolio.Accounts)
	}

	// Household balance-only sharing shows the value but no detail, source or
	// vesting fields.
	member := seedTestUser(t, p.g)
	stranger := seedTestUser(t, p.g)
	home := &model.Household{Name: "Visibility home"}
	if err := p.g.Create(home).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		p.g.Unscoped().Where("account_id = ?", plan).Delete(&model.AccountShare{})
		p.g.Unscoped().Where("household_id = ?", home.ID).Delete(&model.HouseholdMember{})
		p.g.Unscoped().Where("household_id = ?", home.ID).Delete(&model.AccountShare{})
		p.g.Unscoped().Delete(&model.Household{}, home.ID)
	})
	for _, m := range []*model.HouseholdMember{
		{HouseholdID: home.ID, UserID: p.user, Role: model.RoleOwner, JoinedAt: time.Now()},
		{HouseholdID: home.ID, UserID: member, Role: model.RoleViewOnly, JoinedAt: time.Now()},
	} {
		if err := p.g.Create(m).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := p.g.Create(&model.AccountShare{AccountID: plan, HouseholdID: home.ID, Visibility: model.VisibilityBalanceOnly}).Error; err != nil {
		t.Fatal(err)
	}
	homeSvc := household.NewService(p.g, "secret")
	sharedBook, err := homeSvc.Book(ctx, member)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := p.svc.Portfolio(ctx, sharedBook, service.PortfolioQuery{Span: service.Span{From: on(5, 1), To: on(5, 2), Every: service.EveryDay}})
	if err != nil {
		t.Fatal(err)
	}
	if shared.Shared == nil || shared.Shared.Value != "400" || len(shared.Holdings) != 0 {
		t.Errorf("shared portfolio = shared %+v holdings %+v", shared.Shared, shared.Holdings)
	}
	raw, err := json.Marshal(shared)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"NVEST9", "vested", "unvested", "vesting", "holding_sources"} {
		if strings.Contains(strings.ToLower(string(raw)), strings.ToLower(secret)) {
			t.Errorf("shared portfolio exposes %q: %s", secret, raw)
		}
	}
	if len(shared.Shared.Points) > 0 {
		for _, point := range shared.Shared.Points {
			if len(point.ByKind) != 0 || len(point.Joined) != 0 {
				t.Errorf("shared point has details: %+v", point)
			}
		}
	}
	// A household member and a stranger cannot open the owner's account detail.
	for _, other := range []int64{member, stranger} {
		if _, err := detail.OwnerDetail(ctx, other, plan); err == nil {
			t.Errorf("user %d read owner account detail", other)
		}
		if got, err := detail.GetResponse(ctx, other, plan); err == nil {
			t.Errorf("user %d read owner account response: %+v", other, got)
		}
	}
}
