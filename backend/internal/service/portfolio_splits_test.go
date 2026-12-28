package service_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// marketSplit saves the day a split took effect.
func (p *portfolio) marketSplit(asset int64, day time.Time) {
	p.Helper()
	if err := p.g.Exec("INSERT INTO stock_splits (asset_id, effective_on) VALUES (?, ?)", asset, day).Error; err != nil {
		p.Fatal(err)
	}
}

// A broker can record a split days after or before the market price changed. The
// units count from the day the price did, so the holding is worth the same all
// along. What the ledger says and what is held now do not change.
func TestPortfolio_SplitBookedOnAnotherDay(t *testing.T) {
	type entry struct {
		account string
		day     time.Time
		amount  string
	}
	effective := on(4, 21)
	for name, tt := range map[string]struct {
		before, after string // closes
		entries       []entry
		ends          string // units held in the end
		opening       bool
		matched       bool
	}{
		"same day":           {"600", "100", []entry{{"A", on(4, 21), "50"}}, "60", false, false},
		"a day late":         {"600", "100", []entry{{"A", on(4, 22), "50"}}, "60", false, false},
		"three days late":    {"600", "100", []entry{{"A", on(4, 24), "50"}}, "60", false, false},
		"two days early":     {"600", "100", []entry{{"A", on(4, 19), "50"}}, "60", false, false},
		"reverse":            {"600", "2400", []entry{{"A", on(4, 23), "-7.5"}}, "2.5", false, false},
		"old out, new in":    {"600", "100", []entry{{"A", on(4, 22), "-10"}, {"A", on(4, 22), "60"}}, "60", false, false},
		"two accounts":       {"600", "100", []entry{{"A", on(4, 20), "50"}, {"B", on(4, 23), "50"}}, "120", false, false},
		"first entry, late":  {"600", "100", []entry{{"A", on(4, 22), "50"}}, "60", true, false},
		"first entry, early": {"600", "100", []entry{{"A", on(4, 20), "50"}}, "60", true, false},
		"matched asset":      {"600", "100", []entry{{"A", on(4, 22), "50"}}, "60", false, true},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPortfolio(t)
			stock := stockAsset(t, p.g, "PEFFECTIVE")
			p.prices(stock, on(1, 2), "600", on(4, 20), tt.before, effective, tt.after)
			p.marketSplit(stock, effective)
			held := stock
			if tt.matched {
				held = stockAsset(t, p.g, "PEFFECTIVEOLD")
			}
			accounts, total := map[string]int64{}, decimal.Zero
			for _, e := range tt.entries {
				if accounts[e.account] == 0 {
					account := p.account(e.account, "investment")
					accounts[e.account], total = account, total.Add(decimal.NewFromInt(6000))
					if tt.matched {
						if err := p.g.Exec("INSERT INTO activity_asset_choices (user_id, account_id, asset_id, chosen_asset_id) VALUES (?, ?, ?, ?)", p.user, account, held, stock).Error; err != nil {
							t.Fatal(err)
						}
						t.Cleanup(func() { p.g.Exec("DELETE FROM activity_asset_choices WHERE account_id = ?", account) })
					}
					if tt.opening {
						p.entry(account, held, on(5, 1), "10", model.KindOpeningBalance)
					} else {
						p.entry(account, held, on(1, 2), "10", model.TransferCategorySlug)
					}
				}
				row := p.entry(accounts[e.account], held, e.day, e.amount, model.StockSplitsCategorySlug)
				t.Cleanup(func() {
					var saved model.Transaction
					if err := p.g.First(&saved, row.ID).Error; err != nil || !saved.TransactionDate.UTC().Equal(e.day) || !saved.Amount.Equal(row.Amount) {
						t.Errorf("the entry became %+v (%v)", saved, err)
					}
				})
			}
			p.settle()
			if err := p.g.Exec("UPDATE positions SET asset_id = ? WHERE user_id = ?", stock, p.user).Error; err != nil {
				t.Fatal(err)
			}

			from := on(4, 10)
			if tt.opening {
				from = effective
			}
			span := service.Span{From: from, To: on(5, 16), Every: service.EveryDay}
			points, err := p.svc.NetWorth(t.Context(), repository.PersonalBook(p.user), span)
			if err != nil {
				t.Fatal(err)
			}
			for _, point := range points {
				want(t, "net worth on "+point.Date, decimal.RequireFromString(point.Total), total.String())
			}
			r := p.read(service.PortfolioQuery{Span: span})
			for _, point := range r.Points {
				want(t, "report on "+point.Date, point.Value, total.String())
				if point.Return == nil || !point.Return.IsZero() {
					t.Errorf("return on %s = %v, want 0", point.Date, point.Return)
				}
			}
			want(t, "gain", r.Gain.Total, "0")
			want(t, "net deposits", r.NetDeposits.Total, "0")
			want(t, "units now", holdingOf(t, r, stock).Quantity, tt.ends)
			if _, n := activityOf(t, p, service.PortfolioActivityQuery{PortfolioQuery: service.PortfolioQuery{Span: span}, Kind: service.ActivitySplit, Limit: 50}); n != len(tt.entries) {
				t.Errorf("%d splits, want %d", n, len(tt.entries))
			}
		})
	}
}

// Only a split entry moves, and only to a split of its own asset nearby. The
// rest counts from its own day, as before.
func TestPortfolio_SplitWithoutAMarketDay(t *testing.T) {
	p := newPortfolio(t)
	broker := p.account("Broker", "investment")
	known, other := stockAsset(t, p.g, "PKNOWNSPLIT"), stockAsset(t, p.g, "POTHERSPLIT")
	p.prices(known, on(1, 2), "10")
	p.prices(other, on(1, 2), "10")
	p.marketSplit(known, on(4, 1))
	p.marketSplit(known, on(4, 12))
	p.entry(broker, known, on(1, 2), "10", model.TransferCategorySlug)
	p.entry(broker, other, on(1, 2), "10", model.TransferCategorySlug)
	p.entry(broker, known, on(2, 10), "10", model.StockSplitsCategorySlug) // Seven weeks before.
	p.entry(broker, known, on(4, 3), "1", model.RewardsCategorySlug)       // No split.
	p.entry(broker, known, on(4, 10), "20", model.StockSplitsCategorySlug) // The one two days later is nearest.
	p.entry(broker, other, on(4, 3), "10", model.StockSplitsCategorySlug)  // No market day is known.
	for day, total := range map[time.Time]string{
		on(2, 9): "200", on(2, 10): "300", on(4, 2): "300", on(4, 3): "410", on(4, 11): "410", on(4, 12): "610",
	} {
		points, err := p.svc.NetWorth(t.Context(), repository.PersonalBook(p.user), service.Span{From: day, To: day.AddDate(0, 0, 1), Every: service.EveryDay})
		if err != nil {
			t.Fatal(err)
		}
		want(t, "net worth on "+day.Format(time.DateOnly), decimal.RequireFromString(points[len(points)-1].Total), total)
	}
}
