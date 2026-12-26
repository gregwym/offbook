package plaid

import (
	"context"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// The security is stable across reordering. Quantities are evidence for this
// response only, never identifiers or inputs to a later response.
type holdingLink struct {
	AccountID        int64
	PlaidItemID      int64
	SecurityID       string
	Symbol           string
	SecurityName     string
	SourceAssetID    int64
	Ambiguous        bool
	AsOf             time.Time
	Present          bool
	Quantity         *decimal.Decimal
	Parts            []holdingPart `gorm:"type:jsonb;serializer:json"`
	VestedQuantity   *decimal.Decimal
	UnvestedQuantity *decimal.Decimal
	UnknownQuantity  *decimal.Decimal
	VestedValue      *decimal.Decimal
	VestingState     string
	VestingReason    string
	StockPlan        bool
	ConfirmedVesting
}

// ConfirmedVesting is the last complete split a source reported. A later report
// without one keeps it.
type ConfirmedVesting struct {
	ConfirmedQuantity       *decimal.Decimal
	ConfirmedVestedQuantity *decimal.Decimal
	ConfirmedAsOf           *time.Time
}

func (holdingLink) TableName() string { return "plaid_holding_links" }

type holdingPart struct {
	Quantity *decimal.Decimal `json:"quantity"`
	// What these units cost in the owner's primary currency, absent when unknown.
	Cost   *decimal.Decimal `json:"cost,omitempty"`
	Reason string           `json:"reason,omitempty"`
	// Vesting evidence as this source row reported it.
	VestedQuantity *decimal.Decimal `json:"vested_quantity,omitempty"`
	VestedValue    *decimal.Decimal `json:"vested_value,omitempty"`
	VestingState   string           `json:"vesting_state,omitempty"`
	VestingReason  string           `json:"vesting_reason,omitempty"`
}

type holdingGroup struct {
	ambiguous                  bool
	conflict, quantitiesDiffer bool
	rows                       []PlaidHolding
	parts                      []holdingPart
	quantity                   *decimal.Decimal
	price                      decimal.Decimal
	vestedQuantity             *decimal.Decimal
	unvestedQuantity           *decimal.Decimal
	unknownQuantity            *decimal.Decimal
	vestedValue                *decimal.Decimal
	vestingState               string
	vestingReason              string
	stockPlan                  bool
}

type rowVesting struct {
	tracked     bool
	state       string // complete, partial, unknown; empty for ordinary
	vested      *decimal.Decimal
	unvested    *decimal.Decimal
	unknown     *decimal.Decimal
	vestedValue *decimal.Decimal
	reason      string
	invalid     bool
}

func decPtr(d decimal.Decimal) *decimal.Decimal { return &d }

func inspectRowVesting(r PlaidHolding) rowVesting {
	hasFields := r.VestedQuantity != nil || r.VestedValue != nil
	if !r.StockPlanAccount && !hasFields {
		return rowVesting{}
	}
	if r.MissingQuantity {
		return rowVesting{tracked: true, state: model.VestingUnknown, reason: "Plaid did not report a quantity", invalid: true}
	}
	if r.VestedQuantity != nil {
		v := *r.VestedQuantity
		if v.IsNegative() {
			return rowVesting{tracked: true, state: model.VestingUnknown, reason: "Vested quantity is negative", invalid: true}
		}
		if v.GreaterThan(r.Quantity) {
			return rowVesting{tracked: true, state: model.VestingUnknown, reason: "Vested quantity is greater than the reported quantity", invalid: true}
		}
		if r.VestedValue != nil {
			vv := *r.VestedValue
			if vv.IsNegative() {
				return rowVesting{tracked: true, state: model.VestingUnknown, reason: "Vested value is negative", invalid: true}
			}
			if !r.MissingValue && vv.GreaterThan(r.InstitutionValue) {
				return rowVesting{tracked: true, state: model.VestingUnknown, reason: "Vested value is greater than the reported value", invalid: true}
			}
		}
		zero := decimal.Zero
		return rowVesting{
			tracked: true, state: model.VestingComplete,
			vested: decPtr(v), unvested: decPtr(r.Quantity.Sub(v)), unknown: &zero,
			vestedValue: r.VestedValue,
		}
	}
	if r.VestedValue != nil {
		vv := *r.VestedValue
		if vv.IsNegative() || (!r.MissingValue && vv.GreaterThan(r.InstitutionValue)) {
			return rowVesting{tracked: true, state: model.VestingUnknown, reason: "Vested value is outside the reported value", invalid: true}
		}
		return rowVesting{
			tracked: true, state: model.VestingPartial, unknown: decPtr(r.Quantity),
			vestedValue: decPtr(vv), reason: "Vested quantity is missing; only vested value was reported",
		}
	}
	return rowVesting{tracked: true, state: model.VestingUnknown, reason: "Vesting details missing from this report"}
}

// A ticker alone cannot establish identity across security IDs.
func sameInstrument(a, b PlaidSecurity) bool {
	if a.IsoCurrencyCode != b.IsoCurrencyCode || a.Type != b.Type {
		return false
	}
	isin := a.ISIN != "" && b.ISIN != ""
	cusip := a.CUSIP != "" && b.CUSIP != ""
	return (isin || cusip) && (!isin || a.ISIN == b.ISIN) && (!cusip || a.CUSIP == b.CUSIP)
}

func groupHoldings(rows []PlaidHolding, primary string) map[investmentSecurityKey]*holdingGroup {
	groups := make(map[investmentSecurityKey]*holdingGroup)
	for _, row := range rows {
		k := investmentSecurityKey{row.PlaidAccountID, row.PlaidSecurityID}
		if groups[k] == nil {
			groups[k] = &holdingGroup{}
		}
		groups[k].rows = append(groups[k].rows, row)
	}
	for _, g := range groups {
		g.measure(primary)
	}
	return groups
}

func vestingSignature(r PlaidHolding) string {
	var b strings.Builder
	if r.VestedQuantity != nil {
		b.WriteString("q=" + r.VestedQuantity.String())
	}
	b.WriteByte('|')
	if r.VestedValue != nil {
		b.WriteString("v=" + r.VestedValue.String())
	}
	if r.StockPlanAccount {
		b.WriteString("|plan")
	}
	return b.String()
}

func (g *holdingGroup) measure(primary string) {
	type signature struct {
		quantity, price, value, cost, currency, details string
		missingValue, missingCost                       bool
		vesting                                         string
	}
	seen := map[signature]bool{}
	var indices []int
	var qty, value decimal.Decimal
	currency := g.rows[0].IsoCurrencyCode
	priced, known := true, true
	g.parts = make([]holdingPart, len(g.rows))
	for _, r := range g.rows {
		if r.StockPlanAccount {
			g.stockPlan = true
		}
	}
	for i, r := range g.rows {
		if !r.MissingQuantity {
			g.parts[i].Quantity = &r.Quantity
		}
		if !r.MissingCost && (r.CostBasis.IsZero() || r.IsoCurrencyCode == primary) {
			g.parts[i].Cost = &r.CostBasis
		}
		vr := inspectRowVesting(r)
		g.parts[i].VestedQuantity = r.VestedQuantity
		g.parts[i].VestedValue = r.VestedValue
		g.parts[i].VestingState = vr.state
		g.parts[i].VestingReason = vr.reason
		if r.MissingQuantity {
			known = false
			g.conflict = true
			continue
		}
		k := signature{r.Quantity.String(), r.InstitutionPrice.String(), r.InstitutionValue.String(), r.CostBasis.String(), r.IsoCurrencyCode, r.details, r.MissingValue, r.MissingCost, vestingSignature(r)}
		if seen[k] {
			g.parts[i].Reason = "duplicate"
			continue
		}
		seen[k] = true
		if len(indices) > 0 {
			g.conflict = true
			if !r.Quantity.Equal(g.rows[indices[0]].Quantity) {
				g.quantitiesDiffer = true
			}
		}
		if currency != r.IsoCurrencyCode {
			known = false
		}
		indices = append(indices, i)
		qty = qty.Add(r.Quantity)
		value = value.Add(r.InstitutionValue)
		priced = priced && !r.MissingValue
	}
	if !known {
		g.measureVesting(indices, -1)
		return
	}
	totalIdx := -1
	// A total has to explain the entire remaining breakdown in both
	// units and money within ONE source, before any owner mapping.
	if len(indices) >= 3 && priced && !qty.IsZero() {
		for _, i := range indices {
			row := g.rows[i]
			if row.Quantity.Equal(qty.Sub(row.Quantity)) && row.InstitutionValue.Equal(value.Sub(row.InstitutionValue)) {
				qty, value = row.Quantity, row.InstitutionValue
				totalIdx = i
				g.parts[i].Reason = "total"
				for _, j := range indices {
					if j != i {
						g.parts[j].Reason = "included"
					}
				}
				break
			}
		}
	}
	g.measureVesting(indices, totalIdx)
	g.quantity = &qty
	if priced && !qty.IsZero() {
		g.price = value.DivRound(qty, 18)
	}
	if !priced {
		g.price = g.rows[0].InstitutionPrice
		for _, i := range indices {
			if !g.price.Equal(g.rows[i].InstitutionPrice) {
				g.price = decimal.Zero
				break
			}
		}
	}
	if !g.price.IsPositive() {
		g.price = decimal.Zero
	}
}

// measureVesting combines the evidence of the non-overlapping rows. A reported
// total is a summary, never extra units, and must agree with its parts when
// both state a vested quantity.
func (g *holdingGroup) measureVesting(indices []int, totalIdx int) {
	base := make([]int, 0, len(indices))
	for _, i := range indices {
		if i != totalIdx {
			base = append(base, i)
		}
	}
	var vSum, uSum, xSum decimal.Decimal
	knownRows, unknownRows, valueRows, ordinaryRows := 0, 0, 0, 0
	var vValue *decimal.Decimal
	var reasons []string
	addReason := func(s string) {
		if s != "" && !containsString(reasons, s) {
			reasons = append(reasons, s)
		}
	}
	for _, i := range base {
		vr := inspectRowVesting(g.rows[i])
		if !vr.tracked {
			ordinaryRows++
			vSum = vSum.Add(g.rows[i].Quantity)
			continue
		}
		switch vr.state {
		case model.VestingComplete:
			knownRows++
			vSum = vSum.Add(*vr.vested)
			uSum = uSum.Add(*vr.unvested)
			if vr.vestedValue != nil {
				if vValue == nil {
					vValue = new(decimal.Decimal)
				}
				*vValue = vValue.Add(*vr.vestedValue)
			}
		case model.VestingPartial:
			valueRows++
			xSum = xSum.Add(g.rows[i].Quantity)
			if vr.vestedValue != nil {
				if vValue == nil {
					vValue = new(decimal.Decimal)
				}
				*vValue = vValue.Add(*vr.vestedValue)
			}
			addReason(vr.reason)
		default:
			unknownRows++
			xSum = xSum.Add(g.rows[i].Quantity)
			addReason(vr.reason)
		}
	}
	baseTracked := knownRows > 0 || unknownRows > 0 || valueRows > 0
	baseState := ""
	if baseTracked {
		switch {
		case unknownRows == 0 && valueRows == 0:
			baseState = model.VestingComplete
		case knownRows+ordinaryRows == 0:
			baseState = model.VestingUnknown
		default:
			baseState = model.VestingPartial
		}
	}
	state := baseState
	hasVested := baseTracked && (knownRows+ordinaryRows > 0 || baseState == model.VestingComplete)
	hasUnvested := knownRows > 0
	totalTracked := false
	if totalIdx >= 0 {
		tr := inspectRowVesting(g.rows[totalIdx])
		totalTracked = tr.tracked
		if tr.tracked {
			totalQ := g.rows[totalIdx].Quantity
			applyTotal := func() {
				state = tr.state
				vSum, uSum, xSum = decimal.Zero, decimal.Zero, decimal.Zero
				hasVested, hasUnvested = false, false
				vValue = tr.vestedValue
				if tr.vested != nil {
					vSum, hasVested = *tr.vested, true
				}
				if tr.unvested != nil {
					uSum, hasUnvested = *tr.unvested, true
				}
				if tr.unknown != nil {
					xSum = *tr.unknown
				}
				if tr.tracked && tr.reason != "" {
					addReason(tr.reason)
				}
			}
			switch {
			case !baseTracked:
				if tr.invalid {
					state = model.VestingUnknown
					vSum, uSum, xSum = decimal.Zero, decimal.Zero, totalQ
					hasVested, hasUnvested = false, false
					vValue = nil
					addReason(tr.reason)
				} else {
					reasons = nil
					applyTotal()
				}
			case tr.invalid:
				state = model.VestingUnknown
				vSum, uSum, xSum = decimal.Zero, decimal.Zero, totalQ
				hasVested, hasUnvested = false, false
				vValue = nil
				addReason(tr.reason)
			case tr.state == model.VestingComplete:
				disagree := false
				if hasVested && tr.vested != nil {
					lower := vSum
					upper := totalQ.Sub(uSum)
					disagree = tr.vested.LessThan(lower) || tr.vested.GreaterThan(upper)
				}
				if disagree {
					state = model.VestingUnknown
					vSum, uSum, xSum = decimal.Zero, decimal.Zero, totalQ
					hasVested, hasUnvested = false, false
					vValue = nil
					reasons = []string{"Reported total and its parts disagree on vesting"}
				} else if baseState != model.VestingComplete {
					reasons = nil
					applyTotal()
				}
			case tr.state == model.VestingPartial && baseState == model.VestingUnknown:
				reasons = nil
				applyTotal()
			}
		}
	}
	if !baseTracked && !totalTracked {
		return
	}
	g.vestingState = state
	g.vestingReason = strings.Join(reasons, "; ")
	switch state {
	case model.VestingComplete:
		g.vestedQuantity = decPtr(vSum)
		g.unvestedQuantity = decPtr(uSum)
		g.unknownQuantity = decPtr(decimal.Zero)
	case model.VestingUnknown:
		g.unknownQuantity = decPtr(xSum)
		if hasVested {
			g.vestedQuantity = decPtr(vSum)
		}
		if hasUnvested {
			g.unvestedQuantity = decPtr(uSum)
		}
	default:
		if hasVested {
			g.vestedQuantity = decPtr(vSum)
		}
		if hasUnvested {
			g.unvestedQuantity = decPtr(uSum)
		}
		g.unknownQuantity = decPtr(xSum)
	}
	g.vestedValue = vValue
}

func containsString(list []string, value string) bool {
	for _, s := range list {
		if s == value {
			return true
		}
	}
	return false
}

// Save a fresh set for each returned account. A missing source retains its
// owner's choice, but cannot contribute its old units to a new snapshot.
func storeHoldingLinks(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, accounts map[string]accountRef, snapshot HoldingsResult, groups map[investmentSecurityKey]*holdingGroup, securities map[string]PlaidSecurity, assets map[investmentSecurityKey]int64, asOf time.Time) error {
	byAccount := make(map[string][]holdingLink)
	for id, b := range snapshot.PortfolioBalances {
		if b.confirmedEmpty() {
			byAccount[id] = nil
		}
	}
	type evidenceAcc struct {
		quantity  *decimal.Decimal
		vested    *decimal.Decimal
		unvested  *decimal.Decimal
		unknown   *decimal.Decimal
		vestedVal *decimal.Decimal
		currency  string
		state     string
		reason    string
		stockPlan bool
	}
	evidence := map[repository.VestingKey]*evidenceAcc{}
	mergeEvidence := func(key repository.VestingKey, g *holdingGroup, currency string) {
		acc := evidence[key]
		if acc == nil {
			acc = &evidenceAcc{}
			evidence[key] = acc
		}
		res := rowVesting{tracked: true, state: g.vestingState, vested: g.vestedQuantity, unvested: g.unvestedQuantity, unknown: g.unknownQuantity, vestedValue: g.vestedValue, reason: g.vestingReason}
		if acc.state == "" {
			acc.quantity = cloneDecimal(g.quantity)
			acc.vested, acc.unvested, acc.unknown = cloneDecimal(res.vested), cloneDecimal(res.unvested), cloneDecimal(res.unknown)
			acc.vestedVal = cloneDecimal(res.vestedValue)
			acc.currency, acc.state, acc.reason, acc.stockPlan = currency, res.state, res.reason, g.stockPlan
			return
		}
		if acc.quantity == nil || g.quantity == nil {
			acc.quantity = nil
		} else {
			sum := acc.quantity.Add(*g.quantity)
			acc.quantity = &sum
		}
		addKnown := func(dst **decimal.Decimal, add *decimal.Decimal) {
			if add == nil {
				return
			}
			if *dst == nil {
				v := *add
				*dst = &v
				return
			}
			sum := (*dst).Add(*add)
			*dst = &sum
		}
		addKnown(&acc.vested, res.vested)
		addKnown(&acc.unvested, res.unvested)
		if acc.unknown == nil || res.unknown == nil {
			if acc.state == model.VestingComplete {
				zero := decimal.Zero
				acc.unknown = &zero
			}
		} else {
			sum := acc.unknown.Add(*res.unknown)
			acc.unknown = &sum
		}
		if res.vestedValue != nil {
			if acc.vestedVal == nil {
				acc.vestedVal = cloneDecimal(res.vestedValue)
			} else {
				sum := acc.vestedVal.Add(*res.vestedValue)
				acc.vestedVal = &sum
			}
		}
		if acc.state == model.VestingComplete && res.state == model.VestingComplete {
			// Both complete; keep complete.
		} else if acc.state == model.VestingUnknown && res.state == model.VestingUnknown {
			acc.state = model.VestingUnknown
		} else {
			acc.state = model.VestingPartial
		}
		if res.reason != "" && !strings.Contains(acc.reason, res.reason) {
			if acc.reason == "" {
				acc.reason = res.reason
			} else {
				acc.reason += "; " + res.reason
			}
		}
		acc.stockPlan = acc.stockPlan || g.stockPlan
	}
	reporting := map[repository.VestingKey]bool{}
	for k, g := range groups {
		if g.vestingState != "" {
			reporting[repository.VestingKey{AccountID: accounts[k.accountID].ID, AssetID: assets[k]}] = true
		}
	}
	for k, g := range groups {
		ref := accounts[k.accountID]
		sec := securities[k.securityID]
		id := assets[k]
		if ref.ID == 0 || id == 0 {
			continue
		}
		if _, ok := byAccount[k.accountID]; !ok {
			byAccount[k.accountID] = nil
		}
		if SecurityKind(sec.Type, sec.IsCashEquivalent) == model.AssetKindFiat || k.securityID == "" {
			continue
		}
		key := repository.VestingKey{AccountID: ref.ID, AssetID: id}
		if g.vestingState == "" {
			// Ordinary reports without vesting stay untracked. Once an asset has
			// vesting evidence, a report that omits it is missing evidence, not
			// proof that the old split still stands. The same goes for a report
			// next to one of the same asset that has the fields.
			tracked := reporting[key]
			if !tracked {
				if err := tx.WithContext(ctx).Raw(`SELECT EXISTS(SELECT 1 FROM holding_vesting_evidence WHERE account_id = ? AND asset_id = ?)`, ref.ID, id).Scan(&tracked).Error; err != nil {
					return err
				}
			}
			if tracked {
				missing := *g
				missing.vestingState, missing.unknownQuantity = model.VestingUnknown, cloneDecimal(g.quantity)
				missing.vestingReason = "Vesting details missing from this report"
				g = &missing
			}
		}
		confirmed := ConfirmedVesting{g.quantity, g.vestedQuantity, &asOf}
		if g.vestingState != model.VestingComplete || g.quantity == nil {
			confirmed = ConfirmedVesting{}
			if err := tx.WithContext(ctx).Raw(`SELECT confirmed_quantity, confirmed_vested_quantity, confirmed_as_of
				FROM plaid_holding_links WHERE account_id = ? AND security_id = ? AND confirmed_as_of <= ?`, ref.ID, k.securityID, asOf).Scan(&confirmed).Error; err != nil {
				return err
			}
		}
		byAccount[k.accountID] = append(byAccount[k.accountID], holdingLink{
			AccountID: ref.ID, PlaidItemID: item.ID, SecurityID: k.securityID, Symbol: SecuritySymbol(sec), SecurityName: sec.Name, SourceAssetID: id,
			Ambiguous: g.ambiguous, AsOf: asOf, Present: true, Quantity: g.quantity, Parts: g.parts,
			VestedQuantity: g.vestedQuantity, UnvestedQuantity: g.unvestedQuantity, UnknownQuantity: g.unknownQuantity,
			VestedValue: g.vestedValue, VestingState: g.vestingState, VestingReason: g.vestingReason, StockPlan: g.stockPlan,
			ConfirmedVesting: confirmed,
		})
		if g.vestingState == "" {
			continue
		}
		// The asset's evidence adds up its sources, so a source without a split
		// adds its own last confirmed units, as the current holdings do.
		if g.vestedQuantity == nil && g.unvestedQuantity == nil && g.quantity != nil {
			split := repository.ApplyVesting(*g.quantity, g.stockPlan, repository.SourceVesting(model.HoldingVestingEvidence{
				AsOf: asOf, Quantity: g.quantity, State: g.vestingState, Reason: g.vestingReason,
			}, confirmed.ConfirmedQuantity, confirmed.ConfirmedVestedQuantity, confirmed.ConfirmedAsOf), asOf)
			if split.CountedQuantity.IsPositive() {
				kept := *g
				kept.vestedQuantity, kept.unknownQuantity, kept.vestingState = &split.CountedQuantity, &split.UnknownQuantity, split.State
				g = &kept
			}
		}
		currency := ""
		if len(g.rows) > 0 {
			currency = g.rows[0].IsoCurrencyCode
		}
		// Evidence stays with the reported asset, like the ledger. A manual match
		// is applied when the current holdings are read.
		mergeEvidence(key, g, currency)
	}
	for account, rows := range byAccount {
		id := accounts[account].ID
		if id == 0 {
			if err := tx.WithContext(ctx).Model(&model.Account{}).Select("id").Where("user_id=? AND plaid_item_id=? AND plaid_account_id=?", item.UserID, item.PlaidItemID, account).Scan(&id).Error; err != nil {
				return err
			}
			if id == 0 {
				continue
			}
		}
		var newer bool
		if err := tx.WithContext(ctx).Raw("SELECT EXISTS(SELECT 1 FROM plaid_holding_links WHERE account_id=? AND as_of>?)", id, asOf).Scan(&newer).Error; err != nil {
			return err
		}
		if newer {
			continue
		}
		if err := tx.WithContext(ctx).Model(&holdingLink{}).Where("account_id=? AND present", id).Updates(map[string]any{
			"present": false, "as_of": asOf, "quantity": nil, "parts": "[]",
			"vested_quantity": nil, "unvested_quantity": nil, "unknown_quantity": nil, "vested_value": nil,
			"vesting_state": "", "vesting_reason": "", "stock_plan": false,
		}).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			continue
		}
		if err := tx.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "account_id"}, {Name: "security_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"plaid_item_id", "symbol", "security_name", "source_asset_id", "ambiguous", "as_of", "present", "quantity", "parts", "vested_quantity", "unvested_quantity", "unknown_quantity", "vested_value", "vesting_state", "vesting_reason", "stock_plan", "confirmed_quantity", "confirmed_vested_quantity", "confirmed_as_of"}),
		}).Create(&rows).Error; err != nil {
			return err
		}
	}
	for plaidID, stockPlan := range snapshot.StockPlanAccounts {
		if !stockPlan {
			continue
		}
		if ref := accounts[plaidID]; ref.ID != 0 {
			if err := repository.MarkStockPlanAccount(ctx, tx, item.UserID, ref.ID, "plaid"); err != nil {
				return err
			}
		}
	}
	for _, g := range groups {
		if !g.stockPlan {
			continue
		}
		ref := accounts[g.rows[0].PlaidAccountID]
		if ref.ID != 0 {
			if err := repository.MarkStockPlanAccount(ctx, tx, item.UserID, ref.ID, "plaid"); err != nil {
				return err
			}
		}
	}
	for key, acc := range evidence {
		row := &model.HoldingVestingEvidence{
			UserID: item.UserID, AccountID: key.AccountID, AssetID: key.AssetID, AsOf: asOf, Source: "plaid",
			Quantity: acc.quantity, VestedQuantity: acc.vested, UnvestedQuantity: acc.unvested,
			UnknownQuantity: acc.unknown, VestedValue: acc.vestedVal, Currency: acc.currency,
			State: acc.state, Reason: acc.reason, StockPlan: acc.stockPlan,
		}
		if row.State == "" {
			row.State = model.VestingUnknown
		}
		if err := repository.RecordHoldingVestingEvidence(ctx, tx, row); err != nil {
			return err
		}
	}
	return nil
}

func cloneDecimal(d *decimal.Decimal) *decimal.Decimal {
	if d == nil {
		return nil
	}
	v := *d
	return &v
}
