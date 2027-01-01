package service_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// A bank that does not list a stock split leaves its units in the opening. They
// count from the day of the split, so what was held before it is right too.
func TestPortfolio_OpeningHoldsTheUnitsOfASplit(t *testing.T) {
	type entry struct {
		day    time.Time
		amount string
		slug   string
	}
	trade := model.KindTradeLeg
	for name, tt := range map[string]struct {
		after, before string // the ratio
		opening       string
		entries       []entry
		was, is       string // units on the day before the split, and on it
		splits        int
		late          bool // first reported days after the account
		earlier       bool // another split on April 10
	}{
		"all of it bought since":    {"8", "1", "147", []entry{{on(4, 6), "21", trade}}, "21", "168", 1, false, false},
		"reported later":            {"8", "1", "147", []entry{{on(4, 6), "21", trade}}, "21", "168", 1, true, false},
		"bought between two splits": {"8", "1", "35", []entry{{on(4, 14), "5", trade}}, "5", "40", 1, false, true},
		"held all along":            {"8", "1", "80", nil, "10", "80", 1, false, false},
		"traded before and after":   {"8", "1", "37", []entry{{on(4, 7), "3", trade}, {on(4, 28), "-8", trade}}, "5", "40", 1, false, false},
		"traded on the day":         {"8", "1", "72", []entry{{on(4, 21), "8", trade}}, "9", "80", 1, false, false},
		"reverse":                   {"1", "10", "5", nil, "50", "5", 1, false, false},
		"reverse, bought since":     {"1", "10", "-90", []entry{{on(4, 7), "100", trade}}, "100", "10", 1, false, false},
		"cash for a fraction":       {"3", "2", "3", []entry{{on(4, 7), "7", trade}}, "7", "10", 1, false, false},
		"the bank lists the split":  {"8", "1", "10", []entry{{on(4, 22), "70", model.StockSplitsCategorySlug}}, "10", "80", 1, false, false},
		"old trades in new units":   {"8", "1", "8", []entry{{on(4, 7), "80", trade}}, "88", "88", 0, false, false},
		"a part spun off":           {"1281", "1000", "10", nil, "10", "10", 0, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			p := newPortfolio(t)
			stock, other := stockAsset(t, p.g, "POPENSPLIT"), stockAsset(t, p.g, "POPENSTART")
			if err := p.g.Exec("INSERT INTO stock_splits (asset_id, effective_on, units_after, units_before) VALUES (?, ?, ?, ?)", stock, on(4, 21), tt.after, tt.before).Error; err != nil {
				t.Fatal(err)
			}
			if tt.earlier {
				if err := p.g.Exec("INSERT INTO stock_splits (asset_id, effective_on, units_after, units_before) VALUES (?, ?, 2, 1)", stock, on(4, 10)).Error; err != nil {
					t.Fatal(err)
				}
			}
			p.prices(stock, on(1, 2), "80", on(4, 21), "10")
			p.prices(other, on(1, 2), "1")
			account := linkedBrokerage(t, p.g, p.user, "Broker", "opening-split-item")
			t.Cleanup(func() { p.g.Unscoped().Where("account_id = ?", account).Delete(&model.Position{}) })
			// The history of the connection starts on April 6.
			start := p.entry(account, other, on(4, 6), "1", model.TransferCategorySlug)
			if err := p.g.Model(start).Update("source", "plaid").Error; err != nil {
				t.Fatal(err)
			}
			day := on(5, 10)
			for _, e := range tt.entries {
				p.entry(account, stock, e.day, e.amount, e.slug)
				if e.day.Before(day) {
					day = e.day
				}
			}
			kind := ""
			if tt.late {
				kind = "holding"
				connected := &model.AccountBalanceObservation{UserID: p.user, AccountID: account, AssetID: other, ObservedQuantity: decimal.NewFromInt(1), AsOf: on(5, 1), Source: "plaid", ReportKind: kind}
				if err := p.g.Create(connected).Error; err != nil {
					t.Fatal(err)
				}
			}
			opening := reportedOpening(t, p.g, p.user, account, stock, tt.opening, day, on(5, 10).Add(15*time.Hour), kind)
			p.settle()

			read := func(through time.Time) (units decimal.Decimal) {
				t.Helper()
				entries, err := repository.NewDashboardRepository(p.g).PortfolioEntries(t.Context(), repository.ShownAccounts(p.user), through)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range entries {
					if e.AssetID == stock {
						units = units.Add(e.Amount)
					}
				}
				return units
			}
			want(t, "units before", read(on(4, 20)), tt.was)
			want(t, "units after", read(on(4, 21)), tt.is)

			span := service.Span{From: on(4, 15), To: on(5, 16), Every: service.EveryDay}
			points, err := p.svc.NetWorth(t.Context(), repository.PersonalBook(p.user), span)
			if err != nil {
				t.Fatal(err)
			}
			was := decimal.RequireFromString(tt.was).Mul(decimal.NewFromInt(80)).Add(decimal.NewFromInt(1))
			want(t, "net worth before the split", decimal.RequireFromString(points[0].Total), was.String())
			r := p.read(service.PortfolioQuery{Span: span})
			want(t, "start", r.Start, was.String())
			traded := decimal.Zero
			for _, e := range tt.entries {
				if e.slug == trade && e.day.After(on(4, 15)) {
					traded = traded.Add(decimal.RequireFromString(e.amount).Mul(decimal.NewFromInt(10)))
				}
			}
			want(t, "net deposits", r.NetDeposits.Total, traded.String())
			if _, n := activityOf(t, p, service.PortfolioActivityQuery{PortfolioQuery: service.PortfolioQuery{Span: span}, Kind: service.ActivitySplit, Limit: 50}); n != tt.splits {
				t.Errorf("%d splits, want %d", n, tt.splits)
			}
			var saved model.Transaction
			if err := p.g.First(&saved, opening.ID).Error; err != nil || !saved.Amount.Equal(opening.Amount) || !saved.TransactionDate.UTC().Equal(day) {
				t.Errorf("the opening became %+v (%v)", saved, err)
			}
		})
	}
}
