package service_test

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

// held is a brokerage account whose bank reported a stock before it split.
type held struct {
	*portfolio
	account, stock int64
}

// firstReport is the day of the first report of every holding here.
var firstReport = on(4, 10)

func newHeld(t *testing.T, symbol, units string) held {
	p := newPortfolio(t)
	h := held{p, 0, stockAsset(t, p.g, symbol)}
	h.account = h.open(p.user, units)
	return h
}

func (h held) open(user int64, units string) int64 {
	h.Helper()
	account := linkedBrokerage(h.T, h.g, user, "Broker", fmt.Sprintf("later-split-item-%d", user))
	h.Cleanup(func() { h.g.Unscoped().Where("account_id = ?", account).Delete(&model.Position{}) })
	reportedOpening(h.T, h.g, user, account, h.stock, units, firstReport, firstReport.Add(15*time.Hour), "holding")
	h.refresh(user, account)
	return account
}

func (h held) refresh(user, account int64) {
	h.Helper()
	if _, err := service.RefreshCost(h.Context(), h.g, user, account, h.stock); err != nil {
		h.Fatal(err)
	}
}

func (h held) split(day time.Time, after, before string) {
	h.Helper()
	if err := h.g.Exec("INSERT INTO stock_splits (asset_id, effective_on, units_after, units_before) VALUES (?, ?, ?, ?)", h.stock, day, after, before).Error; err != nil {
		h.Fatal(err)
	}
}

func (h held) report(asset int64, day time.Time, units string) {
	h.Helper()
	if err := h.g.Create(&model.AccountBalanceObservation{UserID: h.user, AccountID: h.account, AssetID: asset,
		ObservedQuantity: decimal.RequireFromString(units), AsOf: day.Add(15 * time.Hour), Source: "plaid"}).Error; err != nil {
		h.Fatal(err)
	}
}

// synced is what the end of a sync does.
func (h held) synced() {
	h.Helper()
	if err := h.g.Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(h.Context(), tx, h.user); err != nil {
			return err
		}
		return service.SettleSplits(h.Context(), tx, h.user)
	}); err != nil {
		h.Fatal(err)
	}
}

func (h held) priced() {
	h.Helper()
	if err := service.SettleAllSplits(h.Context(), h.g); err != nil {
		h.Fatal(err)
	}
}

// automatic lists the live entries that the app wrote for splits.
func (h held) automatic(account int64) []model.Transaction {
	h.Helper()
	var rows []model.Transaction
	if err := h.g.Where("account_id = ? AND source = 'system' AND kind = 'flow'", account).Order("transaction_date").Find(&rows).Error; err != nil {
		h.Fatal(err)
	}
	return rows
}

func (h held) wantSplits(what string, want ...string) {
	h.Helper()
	got := []string{}
	for _, row := range h.automatic(h.account) {
		got = append(got, row.TransactionDate.Format("01-02 ")+row.Amount.String())
	}
	if !slices.Equal(got, want) {
		h.Errorf("%s: splits %v, want %v", what, got, want)
	}
}

func (h held) wantUnits(what, units string) {
	h.Helper()
	var p model.Position
	if err := h.g.Where("account_id = ? AND asset_id = ?", h.account, h.stock).First(&p).Error; err != nil {
		h.Fatal(err)
	}
	want(h.T, what, p.Quantity, units)
}

func (h held) checkpoint() service.ReconciliationCheckpoint {
	h.Helper()
	r, err := service.NewReconciliationService(repository.NewTransactionRepository(h.g), repository.NewBalanceObservationRepository(h.g), repository.NewAccountRepository(h.g), 0).
		WithDB(h.g).Report(h.Context(), h.user, h.account)
	if err != nil {
		h.Fatal(err)
	}
	i := slices.IndexFunc(r.Checkpoints, func(cp service.ReconciliationCheckpoint) bool { return cp.Latest && cp.AssetID == h.stock })
	return r.Checkpoints[i]
}

func (h held) transactions() *service.TransactionService {
	return service.NewTransactionService(repository.NewTransactionRepository(h.g), repository.NewAccountRepository(h.g), repository.NewCategoryRepository(h.g)).
		WithStatementPositions(h.g, repository.NewAssetRepository(h.g)).WithJobRepo(repository.NewIngestionJobRepository(h.g))
}

// A split that the market names and the newest report proves gets an entry.
// Anything that does not fit exactly gets none.
func TestSettleSplits_ReportFitsTheRatio(t *testing.T) {
	type split struct {
		day           time.Time
		after, before string
	}
	type entry struct {
		day    time.Time
		amount string
	}
	eight := []split{{on(4, 21), "8", "1"}}
	tenth := []split{{on(4, 21), "1", "10"}}
	for name, tt := range map[string]struct {
		held     string
		splits   []split
		entries  []entry
		reported string
		want     []string
	}{
		"8 for 1":                       {"21", eight, nil, "168", []string{"04-21 147"}},
		"bought on the day":             {"21", eight, []entry{{on(4, 21), "10"}}, "178", []string{"04-21 147"}},
		"bought before and sold after":  {"21", eight, []entry{{on(4, 15), "4"}, {on(4, 25), "-50"}}, "150", []string{"04-21 175"}},
		"a sale is not booked":          {"21", eight, nil, "158", nil},
		"no split at the bank yet":      {"21", eight, nil, "21", nil},
		"1 for 10":                      {"200", tenth, nil, "20", []string{"04-21 -180"}},
		"whole units only":              {"25", tenth, nil, "2", []string{"04-21 -23"}},
		"rounded up is not allowed":     {"25", tenth, nil, "3", nil},
		"short of a whole result":       {"21", eight, nil, "167", nil},
		"three digits of a unit":        {"10.1234", []split{{on(4, 21), "3", "2"}}, nil, "15.185", []string{"04-21 5.0616"}},
		"too far off":                   {"10.1234", []split{{on(4, 21), "3", "2"}}, nil, "15.187", nil},
		"two splits":                    {"21", []split{{on(4, 15), "2", "1"}, {on(4, 24), "3", "1"}}, nil, "126", []string{"04-15 21", "04-24 84"}},
		"the second is not there yet":   {"21", []split{{on(4, 15), "2", "1"}, {on(4, 24), "3", "1"}}, nil, "42", []string{"04-15 21"}},
		"on the day of the first":       {"21", []split{{firstReport, "8", "1"}}, nil, "168", []string{"04-10 147"}},
		"before the first report":       {"21", []split{{on(4, 9), "8", "1"}}, nil, "168", nil},
		"old trades in new units":       {"21", eight, []entry{{on(4, 15), "32"}}, "200", nil},
		"a part spun off":               {"1000", []split{{on(4, 21), "1281", "1000"}}, nil, "1281", nil},
		"after the day of the report":   {"21", []split{{on(5, 2), "8", "1"}}, nil, "168", nil},
		"nothing in the market's files": {"21", nil, nil, "168", nil},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHeld(t, "PLATERSPLIT", tt.held)
			for _, s := range tt.splits {
				h.split(s.day, s.after, s.before)
			}
			for _, e := range tt.entries {
				h.entry(h.account, h.stock, e.day, e.amount, model.KindTradeLeg)
			}
			h.report(h.stock, on(4, 28), tt.reported)
			h.refresh(h.user, h.account)
			before := h.checkpoint()
			h.synced()
			h.wantSplits("first", tt.want...)
			h.priced()
			h.synced()
			h.wantSplits("again", tt.want...)
			cp := h.checkpoint()
			if len(tt.want) == 0 {
				want(t, "difference", cp.Difference, before.Difference.String())
				return
			}
			want(t, "difference", cp.Difference, "0")
			h.wantUnits("held", tt.reported)
			category := categorySlugID(t, h.g, model.StockSplitsCategorySlug)
			for _, row := range h.automatic(h.account) {
				if row.CategoryID == nil || *row.CategoryID != category || row.CausedByObservationID == nil || *row.CausedByObservationID != cp.ObservationID {
					t.Errorf("the entry is %+v", row)
				}
			}
		})
	}
}

// The report is worth the same the day before and the day of the split.
func TestSettleSplits_IsNoDepositAndNoGain(t *testing.T) {
	h := newHeld(t, "PSPLITVALUE", "21")
	h.prices(h.stock, on(4, 1), "80", on(4, 21), "10")
	h.split(on(4, 21), "8", "1")
	h.report(h.stock, on(4, 28), "168")
	if err := h.g.Model(&model.Transaction{}).Where("account_id = ?", h.account).Update("total_cost", 840).Error; err != nil {
		t.Fatal(err)
	}
	h.refresh(h.user, h.account)
	cost := func() *decimal.Decimal {
		var p model.Position
		if err := h.g.Where("account_id = ? AND asset_id = ?", h.account, h.stock).First(&p).Error; err != nil {
			t.Fatal(err)
		}
		return p.CostBasis
	}
	h.synced()
	h.wantUnits("held", "168")
	if got := cost(); got == nil || !got.Equal(decimal.NewFromInt(840)) {
		t.Errorf("cost %v, want 840", got)
	}
	r := h.read(service.PortfolioQuery{Span: service.Span{From: on(4, 15), To: on(5, 16), Every: service.EveryDay}})
	for _, point := range r.Points {
		want(t, "value on "+point.Date, point.Value, "1680")
	}
	want(t, "gain", r.Gain.Total, "0")
	want(t, "net deposits", r.NetDeposits.Total, "0")
	rows, n := activityOf(t, h.portfolio, service.PortfolioActivityQuery{PortfolioQuery: service.PortfolioQuery{Span: year()}, Kind: service.ActivitySplit, Limit: 50})
	if n != 1 || rows[0].Label != "8-for-1 stock split" {
		t.Errorf("activity: %+v", rows)
	}
}

// Sync and price refresh can come in any order, more than once and at the same
// time. Each person's ledger follows its own reports.
func TestSettleSplits_EitherOrderOnce(t *testing.T) {
	h := newHeld(t, "PSPLITORDER", "21")
	other := seedTestUser(t, h.g)
	second := h.open(other, "5")
	h.report(h.stock, on(4, 28), "168")
	h.synced()
	h.wantSplits("without the market")
	h.split(on(4, 21), "8", "1")
	var all sync.WaitGroup
	for range 4 {
		all.Go(h.priced)
		all.Go(h.synced)
	}
	all.Wait()
	h.wantSplits("together", "04-21 147")
	if rows := h.automatic(second); len(rows) != 0 {
		t.Errorf("another person's account got %+v", rows)
	}
	missing, err := repository.MissingSplits(t.Context(), h.g, other)
	if err != nil || len(missing) != 0 {
		t.Errorf("another person's splits: %+v, %v", missing, err)
	}

	// The other bank counts it too, and only that person's ledger changes.
	theirs := *h.portfolio
	mine := held{&theirs, second, h.stock}
	mine.user, mine.account = other, second
	mine.report(h.stock, on(4, 29), "40")
	if missing, err = repository.MissingSplits(t.Context(), h.g, h.user); err != nil || len(missing) != 0 {
		t.Errorf("read for one person found %+v, %v", missing, err)
	}
	h.synced()
	mine.wantSplits("not its own sync")
	h.priced()
	mine.wantSplits("price refresh", "04-21 35")
	h.wantSplits("unchanged", "04-21 147")
}

// An entry of the bank, a file or the owner takes the place of the app's own.
func TestSettleSplits_ListedAfterAll(t *testing.T) {
	setup := func(t *testing.T) held {
		h := newHeld(t, "PSPLITLISTED", "21")
		h.split(on(4, 21), "8", "1")
		h.report(h.stock, on(4, 28), "168")
		h.synced()
		h.wantSplits("automatic", "04-21 147")
		return h
	}
	t.Run("by hand", func(t *testing.T) {
		h := setup(t)
		category := categorySlugID(t, h.g, model.StockSplitsCategorySlug)
		row, err := h.transactions().Create(t.Context(), h.user, service.CreateTransactionInput{AccountID: h.account, AssetID: &h.stock, CategoryID: &category,
			Amount: decimal.NewFromInt(147), TransactionDate: on(4, 22)})
		if err != nil {
			t.Fatal(err)
		}
		h.wantSplits("own entry")
		h.wantUnits("own entry", "168")
		// The owner says there is none.
		if err := h.transactions().SoftDelete(t.Context(), h.user, row.ID); err != nil {
			t.Fatal(err)
		}
		h.synced()
		h.wantSplits("own entry deleted")
	})
	t.Run("bank", func(t *testing.T) {
		h := setup(t)
		row := h.entry(h.account, h.stock, on(4, 23), "147", model.StockSplitsCategorySlug)
		h.g.Model(row).Update("source", "plaid")
		h.synced()
		h.wantSplits("listed")
		h.wantUnits("listed", "168")
		h.g.Model(row).Updates(map[string]any{"deleted_at": time.Now(), "deleted_by": model.DeletedBySync})
		h.priced()
		h.wantSplits("taken back by the bank", "04-21 147")
		h.wantUnits("taken back by the bank", "168")
	})
	t.Run("file", func(t *testing.T) {
		h := setup(t)
		row := ingestion.NewRow(1, "2026-04-21", "147", "Stock split", 1)
		row.Symbol, row.Activity = "PSPLITLISTED", ingestion.ActivitySplit
		t.Cleanup(func() {
			h.g.Where("account_id = ?", h.account).Delete(&model.SourceRecord{})
			h.g.Where("account_id = ?", h.account).Delete(&model.IngestionJob{})
		})
		res, err := statementfile.Import(t.Context(), h.transactions(), service.ImportReview{}, h.user, h.account, csvDoc("april.pdf", "split-statement"),
			&ingestion.Extraction{Source: "pdf", Rows: []ingestion.ParsedRow{row}}, true, nil)
		if err != nil || res.InsertedCount != 1 {
			t.Fatalf("import: %+v, %v", res, err)
		}
		h.wantSplits("imported")
		h.wantUnits("imported", "168")
		if _, err := h.transactions().UndoImport(t.Context(), h.user, *res.JobID); err != nil {
			t.Fatal(err)
		}
		h.wantSplits("import undone", "04-21 147")
		h.wantUnits("import undone", "168")
	})
}

func TestSettleSplits_OwnerDeletesIt(t *testing.T) {
	h := newHeld(t, "PSPLITDELETED", "21")
	h.split(on(4, 21), "8", "1")
	h.report(h.stock, on(4, 28), "168")
	h.synced()
	row := h.automatic(h.account)[0]
	if err := h.transactions().SoftDelete(t.Context(), h.user, row.ID); err != nil {
		t.Fatal(err)
	}
	h.synced()
	h.priced()
	h.wantSplits("deleted")
	h.wantUnits("deleted", "21")
	want(t, "difference", h.checkpoint().Difference, "147")
}

// A missing sale keeps the split out. The sale brings it in.
func TestSettleSplits_WaitsForTheTrade(t *testing.T) {
	h := newHeld(t, "PSPLITTRADE", "21")
	h.split(on(4, 21), "8", "1")
	h.report(h.stock, on(4, 28), "158")
	h.synced()
	h.wantSplits("without the sale")
	want(t, "difference", h.checkpoint().Difference, "137")
	trades := service.NewTradeService(h.g, repository.NewAccountRepository(h.g), repository.NewAssetRepository(h.g))
	out, err := trades.Record(t.Context(), h.user, h.account, service.RecordTradeInput{Kind: "sell", AssetID: h.stock, Quantity: decimal.NewFromInt(10), Price: decimal.NewFromInt(10), TradeDate: on(4, 24)})
	if err != nil {
		t.Fatal(err)
	}
	want(t, "position", out.SecurityPosition.Quantity, "158")
	h.wantSplits("with the sale", "04-21 147")
	want(t, "difference", h.checkpoint().Difference, "0")
}

// Without a split in the market's files only the owner can say so. The page
// names the ratio when the units, the price and the cash all agree.
func TestConfirmDifference_LooksLikeASplit(t *testing.T) {
	for name, tt := range map[string]struct {
		reported, price, cash string
		none                  bool // no report of the cash
		ratio                 string
	}{
		"8 for 1":            {"168", "10.2", "500", false, "8:1"},
		"2 for 3":            {"14", "121", "500", false, "2:3"},
		"price did not move": {"168", "80", "500", false, ""},
		"cash moved":         {"168", "10", "430", false, ""},
		"cash not reported":  {"168", "10", "", true, ""},
		"no small ratio":     {"170", "10", "500", false, ""},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHeld(t, "PSPLITLIKELY", "21")
			h.report(h.usd, firstReport, "500")
			h.report(h.stock, on(4, 21), "21")
			h.report(h.usd, on(4, 21), "500")
			for _, day := range []time.Time{on(4, 22), on(4, 28)} {
				h.report(h.stock, day, tt.reported)
				if !tt.none {
					h.report(h.usd, day, tt.cash)
				}
			}
			for day, price := range map[time.Time]string{on(4, 21): "80", on(4, 22): tt.price} {
				if err := repository.NewPriceRepository(h.g).Insert(t.Context(), &model.Price{AssetID: h.stock, QuoteAssetID: h.usd, AsOf: day.Add(15 * time.Hour), Price: decimal.RequireFromString(price), Source: "plaid"}); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() { h.g.Where("asset_id = ?", h.stock).Delete(&model.Price{}) })
			h.synced()
			h.wantSplits("without the owner")
			cp := h.checkpoint()
			got := ""
			if cp.Split != nil {
				got = cp.Split.After.String() + ":" + cp.Split.Before.String()
			}
			if got != tt.ratio || !cp.CanConfirm {
				t.Fatalf("looks like %q, want %q: %+v", got, tt.ratio, cp)
			}
			accounts := service.NewAccountService(h.g, repository.NewAccountRepository(h.g), repository.NewAssetRepository(h.g), repository.NewPositionRepository(h.g))
			in := service.DifferencePreview{AssetID: cp.AssetID, ObservationID: cp.ObservationID, Current: &cp.Current, Difference: &cp.Difference}
			if cp.Split != nil {
				// What the owner saw has to be what is recorded.
				if _, err := accounts.ConfirmDifference(t.Context(), h.user, h.account, in); !errors.Is(err, service.ErrDifferenceChanged) {
					t.Errorf("confirmed without the split: %v", err)
				}
				in.Split = cp.Split
			}
			recorded, err := accounts.ConfirmDifference(t.Context(), h.user, h.account, in)
			if err != nil {
				t.Fatal(err)
			}
			want(t, "difference", h.checkpoint().Difference, "0")
			h.wantUnits("held", tt.reported)
			if tt.ratio == "" {
				if recorded.Kind != model.KindAdjustment {
					t.Errorf("recorded %+v, want an adjustment", recorded)
				}
				return
			}
			h.wantSplits("confirmed", "04-22 "+cp.Difference.String())
			// The market names it later.
			h.split(on(4, 21), cp.Split.After.String(), cp.Split.Before.String())
			h.priced()
			h.wantSplits("named later", "04-22 "+cp.Difference.String())
		})
	}
}

// An older purchase that arrives late comes out of the opening. What the split
// added stays.
func TestSettleSplits_OlderTradeArrivesLater(t *testing.T) {
	h := newHeld(t, "PSPLITLATE", "21")
	h.split(on(4, 21), "8", "1")
	h.report(h.stock, on(4, 28), "168")
	h.synced()
	if err := h.g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ?", h.account, model.KindOpeningBalance).Update("amount", 16).Error; err != nil {
		t.Fatal(err)
	}
	h.entry(h.account, h.stock, on(4, 5), "5", model.KindTradeLeg)
	h.refresh(h.user, h.account)
	h.synced()
	h.wantSplits("purchase arrived", "04-21 147")
	h.wantUnits("purchase arrived", "168")
	want(t, "difference", h.checkpoint().Difference, "0")

	// A total that no longer fits shows, and the entry stays as it is.
	h.entry(h.account, h.stock, on(4, 6), "2", model.KindTradeLeg)
	h.refresh(h.user, h.account)
	h.synced()
	h.priced()
	h.wantSplits("does not fit", "04-21 147")
	want(t, "difference", h.checkpoint().Difference, "-2")
}
