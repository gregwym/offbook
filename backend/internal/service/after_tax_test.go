package service_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/records"
)

func setRates(t *testing.T, p *portfolio, long, short string) {
	t.Helper()
	svc := service.NewUserSettingsService(repository.NewUserSettingsRepository(p.g))
	change := service.UserSettingsChange{}
	if long != "" {
		v := decimal.RequireFromString(long)
		change.LongTermTaxRate = &v
	}
	if short != "" {
		v := decimal.RequireFromString(short)
		change.ShortTermTaxRate = &v
	}
	if _, err := svc.Update(p.Context(), p.user, change); err != nil {
		t.Fatal(err)
	}
}

func setTreatment(t *testing.T, p *portfolio, account int64, treatment string) {
	t.Helper()
	if err := p.g.Model(&model.Account{}).Where("id = ?", account).Update("tax_treatment", treatment).Error; err != nil {
		t.Fatal(err)
	}
}

func summarize(t *testing.T, p *portfolio) *service.DashboardSummary {
	t.Helper()
	out, err := p.svc.Summarize(p.Context(), repository.PersonalBook(p.user), service.PeriodCurrentMonth)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func expectDec(t *testing.T, what string, got decimal.Decimal, want string) {
	t.Helper()
	if !got.Equal(decimal.RequireFromString(want)) {
		t.Errorf("%s = %s, want %s", what, got, want)
	}
}

// The worked example in the spec: two long holdings (+3,000 and −1,000), one
// short (+600), cash 2,000 and a card −500.
func TestAfterTax_WorkedExample(t *testing.T) {
	p := newPortfolio(t)
	grown := stockAsset(t, p.g, "PLONG")
	recent := stockAsset(t, p.g, "PSHORT")
	fell := stockAsset(t, p.g, "PLOSS")
	p.prices(grown, on(5, 1), "80")
	p.prices(recent, on(5, 1), "160")
	p.prices(fell, on(5, 1), "50")
	broker := p.account("Broker", "investment")
	p.entry(broker, p.usd, on(1, 2), "9500", model.KindOpeningBalance)
	p.trade(broker, on(3, 1), grown, "100", p.usd, "5000")
	p.trade(broker, on(2, 10), recent, "10", p.usd, "1000")
	p.trade(broker, on(3, 1), fell, "10", p.usd, "1500")
	// Put the two long purchases two years back.
	if err := p.g.Exec("UPDATE transactions SET transaction_date = ? WHERE account_id = ? AND asset_id IN ? AND transaction_date >= ?", time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC), broker, []int64{grown, fell}, on(1, 1)).Error; err != nil {
		t.Fatal(err)
	}
	card := p.account("Card", "credit_card")
	p.entry(card, p.usd, on(1, 2), "-500", model.KindOpeningBalance)
	p.settle()

	before := summarize(t, p)
	if before.AfterTax == nil || !before.AfterTax.NeedsRates {
		t.Fatalf("without rates: %+v", before.AfterTax)
	}
	setRates(t, p, "20", "35")
	after := summarize(t, p)
	at := after.AfterTax
	if at == nil || at.NeedsRates || !at.Complete {
		t.Fatalf("after rates: %+v", at)
	}
	expectDec(t, "net worth", decimal.RequireFromString(after.NetWorth), "11600")
	expectDec(t, "estimated tax", *at.EstimatedTax, "610")
	expectDec(t, "after tax", *at.AfterTax, "10990")
	expectDec(t, "long-term gain", at.LongTermGain, "2000")
	expectDec(t, "short-term gain", at.ShortTermGain, "600")
	expectDec(t, "unused loss", at.UnusedLoss, "0")
	if after.Income != before.Income || after.Spending != before.Spending {
		t.Errorf("income/spending changed: %s/%s vs %s/%s", after.Income, after.Spending, before.Income, before.Spending)
	}
	if len(at.Holdings) != 3 {
		t.Fatalf("holdings = %+v, want 3", at.Holdings)
	}
	wantGains := []string{"3000", "-1000", "600"}
	wantTerms := []string{"long", "long", "short"}
	for i, h := range at.Holdings {
		if h.Gain == nil || !h.Gain.Equal(decimal.RequireFromString(wantGains[i])) || h.Term != wantTerms[i] {
			t.Errorf("holding %d = %+v, want gain %s term %s", i, h, wantGains[i], wantTerms[i])
		}
		if h.AccountName != "Broker" {
			t.Errorf("holding %d account = %q", i, h.AccountName)
		}
	}
}

func TestAfterTax_NettingAndUnusedLoss(t *testing.T) {
	type tc struct {
		name                           string
		longCost, longVal              string
		shortCost, shortVal            string
		rates                          bool
		wantTax, wantAfter, wantUnused string
		needsRates                     bool
	}
	for _, tt := range []tc{
		{"long loss 400 against short gain 600", "1000", "600", "1000", "1600", true, "70", "2130", "0", false},
		{"long gain 2000 against short loss 500", "1000", "3000", "1000", "500", true, "300", "3200", "0", false},
		{"both losses", "1000", "600", "1000", "500", false, "0", "1100", "900", false},
		{"net gain without rates asks for them", "1000", "3000", "1000", "500", false, "", "", "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := newPortfolio(t)
			long := stockAsset(t, p.g, "PLONG"+strings.ReplaceAll(tt.name, " ", ""))
			short := stockAsset(t, p.g, "PSHORT")
			p.prices(long, on(5, 1), tt.longVal)
			p.prices(short, on(5, 1), tt.shortVal)
			broker := p.account("Broker", "investment")
			p.entry(broker, p.usd, on(1, 2), "2000", model.KindOpeningBalance)
			p.trade(broker, on(1, 2), long, "1", p.usd, tt.longCost)
			p.trade(broker, on(4, 1), short, "1", p.usd, tt.shortCost)
			if err := p.g.Exec("UPDATE transactions SET transaction_date = ? WHERE account_id = ? AND asset_id = ?", time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC), broker, long).Error; err != nil {
				t.Fatal(err)
			}
			p.settle()
			if tt.rates {
				setRates(t, p, "20", "35")
			}
			s := summarize(t, p)
			at := s.AfterTax
			if at.NeedsRates != tt.needsRates {
				t.Fatalf("needs rates = %v, want %v (%+v)", at.NeedsRates, tt.needsRates, at)
			}
			if tt.needsRates {
				if at.AfterTax != nil || at.EstimatedTax != nil {
					t.Errorf("missing rates gave numbers: %+v", at)
				}
				return
			}
			expectDec(t, "tax", *at.EstimatedTax, tt.wantTax)
			expectDec(t, "after", *at.AfterTax, tt.wantAfter)
			expectDec(t, "unused loss", at.UnusedLoss, tt.wantUnused)
		})
	}
}

func TestAfterTax_WithdrawalAndTaxFreeAccounts(t *testing.T) {
	p := newPortfolio(t)
	growth := stockAsset(t, p.g, "PGAIN")
	p.prices(growth, on(5, 1), "8000")
	retire := p.account("Retirement", "investment")
	roth := p.account("Roth", "investment")
	p.entry(retire, p.usd, on(1, 2), "10000", model.KindOpeningBalance)
	p.entry(roth, p.usd, on(1, 2), "1000", model.KindOpeningBalance)
	p.trade(roth, on(1, 2), growth, "1", p.usd, "1000")
	if err := p.g.Exec("UPDATE transactions SET transaction_date = ? WHERE account_id = ? AND asset_id = ?", time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC), roth, growth).Error; err != nil {
		t.Fatal(err)
	}
	setTreatment(t, p, retire, model.TaxTreatmentTaxedOnWithdrawal)
	setTreatment(t, p, roth, model.TaxTreatmentTaxFree)
	p.settle()
	setRates(t, p, "20", "35")
	s := summarize(t, p)
	at := s.AfterTax
	expectDec(t, "net worth", decimal.RequireFromString(s.NetWorth), "18000")
	expectDec(t, "tax", *at.EstimatedTax, "3500")
	expectDec(t, "after", *at.AfterTax, "14500")
	expectDec(t, "taxed withdrawal", at.TaxedWithdrawalValue, "10000")
	expectDec(t, "long gain of taxable accounts", at.LongTermGain, "0")
}

func TestAfterTax_UnknownCostIsPartialAndFillable(t *testing.T) {
	p := newPortfolio(t)
	stock := stockAsset(t, p.g, "PUNKNOWNTAX")
	p.prices(stock, on(5, 1), "100")
	broker := p.account("Broker", "investment")
	p.entry(broker, p.usd, on(1, 2), "1000", model.KindOpeningBalance)
	p.trade(broker, on(1, 2), stock, "5", p.usd, "500")
	transfer := p.entry(broker, stock, on(2, 2), "5", model.TransferCategorySlug)
	p.settle()
	setRates(t, p, "20", "35")
	s := summarize(t, p)
	at := s.AfterTax
	if at.Complete || len(at.UnknownCost) != 1 {
		t.Fatalf("unknown cost summary = %+v", at)
	}
	u := at.UnknownCost[0]
	if u.Symbol != "PUNKNOWNTAX" || !u.Value.Equal(decimal.NewFromInt(1000)) || len(u.Rows) != 1 || u.Rows[0].ID != transfer.ID {
		t.Fatalf("unknown entry = %+v, want one fillable row %d", u, transfer.ID)
	}
	if len(at.Holdings) != 0 {
		t.Errorf("unknown holding counted in gains: %+v", at.Holdings)
	}
	// Fill the total cost through the same records change the assistant uses.
	svc := records.New(p.g, nil)
	raw, _ := json.Marshal(map[string]any{"total_cost": "400"})
	if _, err := svc.Change(p.Context(), p.user, records.Request{Edits: []records.Edit{{Table: "transactions", Action: "update", ID: transfer.ID, Fields: raw}}}); err != nil {
		t.Fatalf("fill cost: %v", err)
	}
	after := summarize(t, p).AfterTax
	if !after.Complete || len(after.UnknownCost) != 0 || len(after.Holdings) != 1 {
		t.Fatalf("after filling = %+v", after)
	}
	h := after.Holdings[0]
	// 10 × 100 = 1000 value, 500 + 400 = 900 cost, gain 100.
	expectDec(t, "cost", *h.Cost, "900")
	expectDec(t, "gain", *h.Gain, "100")
	expectDec(t, "tax", *after.EstimatedTax, "35") // 5 short × 20 gain at 35%
}

func TestAfterTax_NoAfterTaxForHousehold(t *testing.T) {
	p := newPortfolio(t)
	broker := p.account("Broker", "investment")
	p.entry(broker, p.usd, on(1, 2), "100", model.KindOpeningBalance)
	p.settle()
	book := repository.PersonalBook(p.user)
	book.Shared = true
	s, err := p.svc.Summarize(p.Context(), book, service.PeriodCurrentMonth)
	if err != nil {
		t.Fatal(err)
	}
	if s.AfterTax != nil {
		t.Fatalf("household summary carried after tax: %+v", s.AfterTax)
	}
}

func TestSettings_TaxRatesValidationAndMCPChange(t *testing.T) {
	p := newPortfolio(t)
	svc := service.NewUserSettingsService(repository.NewUserSettingsRepository(p.g))
	for _, bad := range []string{"-1", "100.1"} {
		v := decimal.RequireFromString(bad)
		if _, err := svc.Update(p.Context(), p.user, service.UserSettingsChange{LongTermTaxRate: &v}); err == nil {
			t.Errorf("rate %s was accepted", bad)
		}
	}
	change := records.New(p.g, nil)
	raw, _ := json.Marshal(map[string]any{"long_term_tax_rate": "23.8", "short_term_tax_rate": "45.5"})
	if _, err := change.Change(p.Context(), p.user, records.Request{Edits: []records.Edit{{Table: "settings", Action: "update", ID: p.user, Fields: raw}}}); err != nil {
		t.Fatalf("mcp settings change: %v", err)
	}
	got, err := svc.Get(p.Context(), p.user)
	if err != nil {
		t.Fatal(err)
	}
	if got.LongTermTaxRate == nil || !got.LongTermTaxRate.Equal(decimal.RequireFromString("23.8")) ||
		got.ShortTermTaxRate == nil || !got.ShortTermTaxRate.Equal(decimal.RequireFromString("45.5")) {
		t.Fatalf("saved rates = %+v", got)
	}
	clear, _ := json.Marshal(map[string]any{"long_term_tax_rate": nil})
	if _, err := change.Change(p.Context(), p.user, records.Request{Edits: []records.Edit{{Table: "settings", Action: "update", ID: p.user, Fields: clear}}}); err != nil {
		t.Fatalf("clear rate: %v", err)
	}
	got, _ = svc.Get(p.Context(), p.user)
	if got.LongTermTaxRate != nil || got.ShortTermTaxRate == nil {
		t.Fatalf("cleared rate = %+v", got)
	}
}

func TestAccountService_TaxTreatment(t *testing.T) {
	p := newPortfolio(t)
	accounts := service.NewAccountService(p.g, repository.NewAccountRepository(p.g), repository.NewAssetRepository(p.g), repository.NewCurrentPositionRepository(p.g))
	broker := p.account("Broker", "investment")
	val := model.TaxTreatmentTaxFree
	got, err := accounts.Update(p.Context(), p.user, broker, service.UpdateAccountInput{TaxTreatment: &val})
	if err != nil || got.TaxTreatment == nil || *got.TaxTreatment != val {
		t.Fatalf("update tax = %+v err %v", got, err)
	}
	bad := "nope"
	if _, err := accounts.Update(p.Context(), p.user, broker, service.UpdateAccountInput{TaxTreatment: &bad}); err == nil {
		t.Fatal("invalid tax treatment accepted")
	}
}

func TestTransactionList_IncomeWithoutCloseCanFillTotalCost(t *testing.T) {
	p := newPortfolio(t)
	stock := stockAsset(t, p.g, "PNOCLOSE")
	broker := p.account("Broker", "investment")
	p.entry(broker, p.usd, on(1, 2), "1000", model.KindOpeningBalance)
	reward := p.entry(broker, stock, on(3, 16), "8", model.RewardsCategorySlug)
	employee := p.entry(broker, stock, on(4, 1), "2", model.InvestmentBuysCategorySlug)
	p.entry(broker, p.usd, on(4, 2), "100", "transfer")
	txSvc := service.NewTransactionService(
		repository.NewTransactionRepository(p.g),
		repository.NewAccountRepository(p.g),
		repository.NewCategoryRepository(p.g),
	).WithStatementPositions(p.g, repository.NewAssetRepository(p.g))
	fillable := func(id int64) bool {
		t.Helper()
		rows, _, err := txSvc.List(t.Context(), p.user, repository.TransactionFilter{TransactionID: &id})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || rows[0].ID != id {
			t.Fatalf("rows for %d = %+v", id, rows)
		}
		return rows[0].TotalCostFillable
	}
	if !fillable(reward.ID) {
		t.Error("reward without a close was not fillable")
	}
	if !fillable(employee.ID) {
		t.Error("employee purchase without a close was not fillable")
	}
	p.prices(stock, on(3, 16), "20", on(4, 1), "30")
	if fillable(reward.ID) {
		t.Error("reward with a close was still fillable")
	}
	if fillable(employee.ID) {
		t.Error("employee purchase with a close was still fillable")
	}
}

func TestAfterTax_UnknownRewardWithoutCloseCanBeFilled(t *testing.T) {
	p := newPortfolio(t)
	stock := stockAsset(t, p.g, "PUNKNOWNREWARD")
	p.prices(stock, on(5, 1), "100")
	broker := p.account("Broker", "investment")
	p.entry(broker, p.usd, on(1, 2), "1000", model.KindOpeningBalance)
	reward := p.entry(broker, stock, on(3, 16), "5", model.RewardsCategorySlug)
	p.settle()
	setRates(t, p, "20", "35")
	at := summarize(t, p).AfterTax
	if at.Complete || len(at.UnknownCost) != 1 {
		t.Fatalf("unknown reward summary = %+v", at)
	}
	u := at.UnknownCost[0]
	if len(u.Rows) != 1 || u.Rows[0].ID != reward.ID {
		t.Fatalf("unknown reward rows = %+v, want reward %d", u.Rows, reward.ID)
	}
	svc := records.New(p.g, nil)
	raw, _ := json.Marshal(map[string]any{"total_cost": "250"})
	if _, err := svc.Change(p.Context(), p.user, records.Request{Edits: []records.Edit{{Table: "transactions", Action: "update", ID: reward.ID, Fields: raw}}}); err != nil {
		t.Fatalf("fill reward cost: %v", err)
	}
	after := summarize(t, p).AfterTax
	if !after.Complete || len(after.UnknownCost) != 0 || len(after.Holdings) != 1 {
		t.Fatalf("after filling reward = %+v", after)
	}
	expectDec(t, "reward cost", *after.Holdings[0].Cost, "250")
	expectDec(t, "reward gain", *after.Holdings[0].Gain, "250")
}

func TestAfterTax_HoldingPeriodMixedLotsFIFO(t *testing.T) {
	t.Run("old and recent lots split into long and short gains", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "PMIXED")
		p.prices(stock, on(5, 1), "300")
		broker := p.account("Broker", "investment")
		p.entry(broker, p.usd, on(1, 2), "5000", model.KindOpeningBalance)
		p.trade(broker, time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC), stock, "10", p.usd, "1000")
		p.trade(broker, on(4, 1), stock, "10", p.usd, "3000")
		p.settle()
		setRates(t, p, "20", "35")
		at := summarize(t, p).AfterTax
		if len(at.Holdings) != 1 {
			t.Fatalf("holdings = %+v, want 1", at.Holdings)
		}
		h := at.Holdings[0]
		if h.Term != "mixed" {
			t.Errorf("term = %q, want mixed", h.Term)
		}
		expectDec(t, "average cost", *h.Cost, "4000")
		expectDec(t, "total gain", *h.Gain, "2000")
		expectDec(t, "long-term gain", *h.LongTermGain, "1000")
		expectDec(t, "short-term gain", *h.ShortTermGain, "1000")
		expectDec(t, "tax", *at.EstimatedTax, "550") // 1000×20% + 1000×35%
	})
	t.Run("sale before last year end comes out of the earliest lot", func(t *testing.T) {
		p := newPortfolio(t)
		stock := stockAsset(t, p.g, "PMIXEDSOLD")
		p.prices(stock, on(5, 1), "300")
		broker := p.account("Broker", "investment")
		p.entry(broker, p.usd, on(1, 2), "5000", model.KindOpeningBalance)
		p.trade(broker, time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC), stock, "10", p.usd, "1000")
		p.trade(broker, on(4, 1), stock, "10", p.usd, "2500")
		p.trade(broker, time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC), p.usd, "1200", stock, "5")
		p.settle()
		setRates(t, p, "20", "35")
		at := summarize(t, p).AfterTax
		h := at.Holdings[0]
		expectDec(t, "gain", *h.Gain, "1500")
		expectDec(t, "long-term gain", *h.LongTermGain, "500")
		expectDec(t, "short-term gain", *h.ShortTermGain, "1000")
		expectDec(t, "tax", *at.EstimatedTax, "450") // 500×20% + 1000×35%
	})
}

func TestAfterTax_SplitKeepsAcquisitionDate(t *testing.T) {
	p := newPortfolio(t)
	stock := stockAsset(t, p.g, "PSPLITTAX")
	p.prices(stock, on(5, 1), "100")
	broker := p.account("Broker", "investment")
	p.entry(broker, p.usd, on(1, 2), "1000", model.KindOpeningBalance)
	p.trade(broker, time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC), stock, "10", p.usd, "1000")
	p.entry(broker, stock, time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC), "10", model.StockSplitsCategorySlug)
	p.settle()
	setRates(t, p, "20", "35")
	at := summarize(t, p).AfterTax
	h := at.Holdings[0]
	if h.Term != "long" {
		t.Errorf("term after split = %q, want long", h.Term)
	}
	expectDec(t, "quantity", h.Quantity, "20")
	expectDec(t, "long-term gain", *h.LongTermGain, "1000")
	expectDec(t, "tax", *at.EstimatedTax, "200")
}
