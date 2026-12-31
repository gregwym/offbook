package service

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

// AfterTaxSummary estimates what the personal net worth would be after tax if
// every taxable holding were sold and every taxed retirement account emptied
// today at the owner's combined rates (#1261).
type AfterTaxSummary struct {
	Currency     string           `json:"currency"`
	NetWorth     decimal.Decimal  `json:"net_worth"`
	EstimatedTax *decimal.Decimal `json:"estimated_tax,omitempty"`
	AfterTax     *decimal.Decimal `json:"after_tax,omitempty"`
	// NeedsRates is true when the estimate depends on a tax rate the owner has
	// not set yet; AfterTax is then absent and the page asks for the rates.
	NeedsRates bool `json:"needs_rates"`
	// Complete is false while a taxable holding's cost is unknown; the rest
	// is still estimated and marked partial.
	Complete      bool             `json:"complete"`
	LongTermRate  *decimal.Decimal `json:"long_term_rate,omitempty"`
	ShortTermRate *decimal.Decimal `json:"short_term_rate,omitempty"`
	// LongTermGain and ShortTermGain are the net taxable-account gains.
	LongTermGain  decimal.Decimal `json:"long_term_gain"`
	ShortTermGain decimal.Decimal `json:"short_term_gain"`
	// UnusedLoss is the loss left after netting; it lowers no other income.
	UnusedLoss decimal.Decimal `json:"unused_loss"`
	// TaxedLongTermGain, TaxedShortTermGain and TaxedWithdrawalValue are the
	// amounts the estimate charges tax on.
	TaxedLongTermGain    decimal.Decimal   `json:"taxed_long_term_gain"`
	TaxedShortTermGain   decimal.Decimal   `json:"taxed_short_term_gain"`
	TaxedWithdrawalValue decimal.Decimal   `json:"taxed_withdrawal_value"`
	Holdings             []AfterTaxHolding `json:"holdings"`
	UnknownCost          []AfterTaxUnknown `json:"unknown_cost"`
}

// AfterTaxHolding is one non-cash holding in the detail's list.
type AfterTaxHolding struct {
	AccountID     int64            `json:"account_id"`
	AccountName   string           `json:"account_name"`
	AssetID       int64            `json:"asset_id"`
	Symbol        string           `json:"symbol"`
	AccountType   string           `json:"account_type"`
	Treatment     string           `json:"tax_treatment"`
	Quantity      decimal.Decimal  `json:"quantity"`
	Value         decimal.Decimal  `json:"value"`
	Cost          *decimal.Decimal `json:"cost,omitempty"`
	Gain          *decimal.Decimal `json:"gain,omitempty"`
	Term          string           `json:"term,omitempty"`
	LongTermGain  *decimal.Decimal `json:"long_term_gain,omitempty"`
	ShortTermGain *decimal.Decimal `json:"short_term_gain,omitempty"`
}

// AfterTaxFillRow is one single-sided inflow that can carry a total cost.
type AfterTaxFillRow struct {
	ID          int64           `json:"id"`
	Date        string          `json:"date"`
	Description string          `json:"description,omitempty"`
	Amount      decimal.Decimal `json:"amount"`
}

// AfterTaxUnknown is a taxable holding whose cost is unknown and left out of
// the gain estimate.
type AfterTaxUnknown struct {
	AccountID   int64             `json:"account_id"`
	AccountName string            `json:"account_name"`
	AssetID     int64             `json:"asset_id"`
	Symbol      string            `json:"symbol"`
	Value       decimal.Decimal   `json:"value"`
	Rows        []AfterTaxFillRow `json:"rows"`
}

func absDecimal(d decimal.Decimal) decimal.Decimal {
	if d.IsNegative() {
		return d.Neg()
	}
	return d
}

// afterTax computes the estimate from the same current holdings and values as
// the pre-tax headline.
func (s *DashboardService) afterTax(ctx context.Context, book repository.Book, netWorth decimal.Decimal, holdings []repository.Holding, currency model.Asset) (*AfterTaxSummary, error) {
	userID := book.CurrencyOf
	settings, err := s.repo.TaxSettings(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("after tax: settings: %w", err)
	}
	var longRate, shortRate *decimal.Decimal
	if settings != nil {
		longRate, shortRate = settings.LongTermTaxRate, settings.ShortTermTaxRate
	}
	txRepo, priceRepo := s.repo.CostSources()
	at := s.now()
	entries, err := s.repo.PortfolioEntries(ctx, book.Balances, at)
	if err != nil {
		return nil, fmt.Errorf("after tax: entries: %w", err)
	}
	byKey := map[holdingKey][]repository.PortfolioEntry{}
	for _, e := range entries {
		k := holdingKey{e.AccountID, e.AssetID}
		byKey[k] = append(byKey[k], e)
	}

	out := &AfterTaxSummary{
		Currency: currency.Symbol, NetWorth: netWorth, Complete: true,
		LongTermRate: longRate, ShortTermRate: shortRate,
		Holdings: []AfterTaxHolding{}, UnknownCost: []AfterTaxUnknown{},
	}
	longGain, shortGain := decimal.Zero, decimal.Zero
	withdrawalValue := decimal.Zero
	type accountTotal struct {
		treatment string
		value     decimal.Decimal
	}
	accountTotals := map[int64]*accountTotal{}

	for _, h := range holdings {
		if !model.IsPortfolioAccountType(h.AccountType) {
			continue
		}
		qty := h.CountedQuantityValue()
		if !qty.IsPositive() {
			continue
		}
		priced, err := s.val.Value(ctx, model.Position{AssetID: h.AssetID, Quantity: qty}, at, currency.ID)
		if err != nil {
			continue
		}
		treatment := h.TaxTreatment
		if treatment == "" {
			treatment = model.TaxTreatmentTaxable
		}
		if accountTotals[h.AccountID] == nil {
			accountTotals[h.AccountID] = &accountTotal{treatment: treatment}
		}
		accountTotals[h.AccountID].value = accountTotals[h.AccountID].value.Add(priced.Value)
		if model.AllocationKind(h.Kind, h.Symbol) == model.AssetKindFiat {
			continue
		}
		cost, err := PositionCost(ctx, s.repo.DB(), txRepo, priceRepo, model.Position{
			UserID: userID, AccountID: h.AccountID, AssetID: h.AssetID, Quantity: h.Quantity,
			CostBasis: h.CostBasis, Mapped: h.Mapped, UnitsDiffer: h.UnitsDiffer,
			VestingTracked: h.VestingTracked, VestedQuantity: h.CountedQuantity, UnvestedQuantity: h.UnvestedQuantity,
			UnknownVestingQuantity: h.UnknownVestingQuantity, VestingState: h.VestingState, VestingReason: h.VestingReason,
		}, currency.ID)
		if err != nil {
			return nil, fmt.Errorf("after tax: cost %d/%d: %w", h.AccountID, h.AssetID, err)
		}
		longQty, shortQty := holdingPeriodQuantities(byKey[holdingKey{h.AccountID, h.AssetID}], qty, at)

		row := AfterTaxHolding{
			AccountID: h.AccountID, AccountName: h.AccountName, AssetID: h.AssetID, Symbol: h.Symbol,
			AccountType: h.AccountType, Treatment: treatment, Quantity: qty, Value: priced.Value,
		}
		row.Term = termOf(longQty, shortQty)

		if cost == nil && treatment == model.TaxTreatmentTaxable {
			out.Complete = false
			unknown := AfterTaxUnknown{AccountID: h.AccountID, AccountName: h.AccountName, AssetID: h.AssetID, Symbol: h.Symbol, Value: priced.Value, Rows: []AfterTaxFillRow{}}
			recomputed, err := valuation.Recompute(ctx, txRepo, priceRepo, userID, h.AccountID, h.AssetID, currency.ID)
			if err != nil {
				return nil, fmt.Errorf("after tax: unknown cost rows: %w", err)
			}
			briefs, err := s.repo.TransactionBriefs(ctx, userID, recomputed.UnknownInflows)
			if err != nil {
				return nil, fmt.Errorf("after tax: fill rows: %w", err)
			}
			for _, b := range briefs {
				desc := ""
				if b.Description != nil {
					desc = *b.Description
				}
				unknown.Rows = append(unknown.Rows, AfterTaxFillRow{ID: b.ID, Date: b.TransactionDate.Format(time.DateOnly), Description: desc, Amount: b.Amount})
			}
			out.UnknownCost = append(out.UnknownCost, unknown)
			continue
		}
		if cost != nil {
			gain := priced.Value.Sub(*cost)
			row.Cost, row.Gain = cost, &gain
			unitValue := priced.Value.Div(qty)
			unitCost := cost.Div(qty)
			lg := longQty.Mul(unitValue.Sub(unitCost))
			sg := shortQty.Mul(unitValue.Sub(unitCost))
			if !longQty.IsZero() || !shortQty.IsZero() {
				row.LongTermGain, row.ShortTermGain = &lg, &sg
			}
			if treatment == model.TaxTreatmentTaxable {
				longGain = longGain.Add(lg)
				shortGain = shortGain.Add(sg)
			}
		}
		out.Holdings = append(out.Holdings, row)
	}

	for _, a := range accountTotals {
		if a.treatment == model.TaxTreatmentTaxedOnWithdrawal && a.value.IsPositive() {
			withdrawalValue = withdrawalValue.Add(a.value)
		}
	}

	out.LongTermGain, out.ShortTermGain = longGain, shortGain
	net := longGain.Add(shortGain)
	longPortion, shortPortion := decimal.Zero, decimal.Zero
	if longGain.IsPositive() && shortGain.IsPositive() {
		longPortion, shortPortion = longGain, shortGain
	} else if net.IsPositive() {
		if longGain.IsPositive() {
			longPortion = net
		} else {
			shortPortion = net
		}
	}
	if net.IsNegative() {
		out.UnusedLoss = net.Neg()
	}
	out.TaxedLongTermGain, out.TaxedShortTermGain, out.TaxedWithdrawalValue = longPortion, shortPortion, withdrawalValue

	needsLong := longPortion.IsPositive() && longRate == nil
	needsShort := (shortPortion.IsPositive() || withdrawalValue.IsPositive()) && shortRate == nil
	out.NeedsRates = needsLong || needsShort
	if !out.NeedsRates {
		tax := decimal.Zero
		if longPortion.IsPositive() {
			tax = tax.Add(longPortion.Mul(*longRate).Div(decimal.NewFromInt(100)))
		}
		if shortPortion.IsPositive() {
			tax = tax.Add(shortPortion.Mul(*shortRate).Div(decimal.NewFromInt(100)))
		}
		if withdrawalValue.IsPositive() {
			tax = tax.Add(withdrawalValue.Mul(*shortRate).Div(decimal.NewFromInt(100)))
		}
		tax = tax.Round(2)
		after := netWorth.Sub(tax)
		out.EstimatedTax, out.AfterTax = &tax, &after
	}

	slices.SortFunc(out.UnknownCost, func(a, b AfterTaxUnknown) int {
		return compareMoney(b.Value, a.Value, func() int { return strings.Compare(a.Symbol, b.Symbol) })
	})
	sort.SliceStable(out.Holdings, func(i, j int) bool {
		a, b := out.Holdings[i], out.Holdings[j]
		ag, bg := decimal.Zero, decimal.Zero
		if a.Gain != nil {
			ag = absDecimal(*a.Gain)
		}
		if b.Gain != nil {
			bg = absDecimal(*b.Gain)
		}
		if (a.Gain == nil) != (b.Gain == nil) {
			return a.Gain != nil
		}
		if !ag.Equal(bg) {
			return ag.GreaterThan(bg)
		}
		if !a.Value.Equal(b.Value) {
			return a.Value.GreaterThan(b.Value)
		}
		return strings.Compare(a.Symbol, b.Symbol) < 0
	})
	return out, nil
}

func compareMoney(a, b decimal.Decimal, tie func() int) int {
	if a.GreaterThan(b) {
		return -1
	}
	if a.LessThan(b) {
		return 1
	}
	return tie()
}

func termOf(longQty, shortQty decimal.Decimal) string {
	switch {
	case longQty.IsPositive() && shortQty.IsPositive():
		return "mixed"
	case shortQty.IsPositive():
		return "short"
	case longQty.IsPositive():
		return "long"
	}
	return ""
}

// taxLot is a remaining batch of units and when it was acquired. noDate marks
// an opening or adjustment, which counts as long-term.
type taxLot struct {
	qty      decimal.Decimal
	acquired time.Time
	noDate   bool
}

// holdingPeriodQuantities splits the units held now into long-term and
// short-term quantities by FIFO from the ledger. Received-and-disposed same-day
// batches cancel first; splits keep the acquisition dates of existing lots.
func holdingPeriodQuantities(entries []repository.PortfolioEntry, counted decimal.Decimal, now time.Time) (longQty, shortQty decimal.Decimal) {
	if !counted.IsPositive() {
		return decimal.Zero, decimal.Zero
	}
	var lots []taxLot
	addLot := func(qty decimal.Decimal, day time.Time, noDate bool) {
		if qty.IsPositive() {
			lots = append(lots, taxLot{qty: qty, acquired: day, noDate: noDate})
		}
	}
	consume := func(qty decimal.Decimal) {
		for qty.IsPositive() && len(lots) > 0 {
			take := decimal.Min(qty, lots[0].qty)
			lots[0].qty = lots[0].qty.Sub(take)
			qty = qty.Sub(take)
			if !lots[0].qty.IsPositive() {
				lots = lots[1:]
			}
		}
	}
	totalLots := func() decimal.Decimal {
		total := decimal.Zero
		for _, l := range lots {
			total = total.Add(l.qty)
		}
		return total
	}
	isSplit := func(e repository.PortfolioEntry) bool {
		return e.Kind == model.KindFlow && e.PairID == nil &&
			(e.Slug == model.StockSplitsCategorySlug || e.ParentSlug == model.StockSplitsCategorySlug)
	}
	isNewCosted := func(e repository.PortfolioEntry) bool {
		if e.Kind != model.KindFlow || e.PairID != nil || !e.Amount.IsPositive() || isSplit(e) {
			return false
		}
		return e.HasTotalCost || e.Slug == model.IncomeCategorySlug || e.ParentSlug == model.IncomeCategorySlug ||
			e.Slug == model.InvestmentBuysCategorySlug || e.ParentSlug == model.InvestmentBuysCategorySlug
	}

	type dayGroup struct {
		day     time.Time
		entries []repository.PortfolioEntry
	}
	var days []dayGroup
	for _, e := range entries {
		if len(days) == 0 || !days[len(days)-1].day.Equal(e.Day) {
			days = append(days, dayGroup{day: e.Day})
		}
		days[len(days)-1].entries = append(days[len(days)-1].entries, e)
	}
	for _, g := range days {
		newQty := decimal.Zero
		var outflows []repository.PortfolioEntry
		var others []repository.PortfolioEntry
		for _, e := range g.entries {
			switch {
			case isSplit(e):
				others = append(others, e)
			case e.Amount.IsNegative():
				outflows = append(outflows, e)
			case isNewCosted(e):
				newQty = newQty.Add(e.Amount)
			default:
				others = append(others, e)
			}
		}
		// The day's outflows consume its newly received costed units first.
		for _, o := range outflows {
			out := o.Amount.Abs()
			if newQty.IsPositive() {
				take := decimal.Min(out, newQty)
				newQty = newQty.Sub(take)
				out = out.Sub(take)
			}
			if out.IsPositive() {
				consume(out)
			}
		}
		addLot(newQty, g.day, false)
		for _, e := range others {
			if isSplit(e) {
				before := totalLots()
				if !before.IsPositive() {
					if e.Amount.IsPositive() {
						addLot(e.Amount, g.day, true)
					}
					continue
				}
				factor := before.Add(e.Amount).Div(before)
				if factor.IsNegative() {
					factor = decimal.Zero
				}
				for i := range lots {
					lots[i].qty = lots[i].qty.Mul(factor)
				}
				continue
			}
			if e.Amount.IsPositive() {
				noDate := e.Kind == model.KindOpeningBalance || e.Kind == model.KindAdjustment
				addLot(e.Amount, g.day, noDate)
			}
		}
	}

	cutoff := now.UTC().AddDate(-1, 0, 0)
	remaining := counted
	for _, l := range lots {
		if !remaining.IsPositive() {
			break
		}
		take := decimal.Min(remaining, l.qty)
		if l.noDate || !l.acquired.After(cutoff) {
			longQty = longQty.Add(take)
		} else {
			shortQty = shortQty.Add(take)
		}
		remaining = remaining.Sub(take)
	}
	if remaining.IsPositive() {
		// Units not in the ledger's dated lots (for example from a reported
		// holding) have no date and count as long-term.
		longQty = longQty.Add(remaining)
	}
	return longQty, shortQty
}
