package plaid_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

func statementDecimal(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

func TestStatementVestingReportedHoldingsAggregatesSources(t *testing.T) {
	db := openPlaidTestDB(t)
	ctx := t.Context()
	uid := seedPlaidTestUser(t, db)
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	sec := []map[string]any{}
	for lot := 1; lot <= 2; lot++ {
		sec = append(sec, map[string]any{
			"security_id": "agg-lot" + string(rune('0'+lot)), "ticker_symbol": "AGGSTMT", "name": "Synthetic aggregate lot",
			"type": "equity", "iso_currency_code": "USD", "isin": "US0000000012", "cusip": "000000012",
		})
	}
	holding := func(lot, qty int) map[string]any {
		return map[string]any{
			"account_id": "aggstmt-account", "security_id": "agg-lot" + string(rune('0'+lot)), "quantity": qty,
			"institution_price": 10, "institution_price_as_of": "2026-05-09", "institution_value": qty * 10, "iso_currency_code": "USD",
		}
	}
	f := newPortfolioOpeningFixture(t, db, uid, "aggstmt", now, sec, []map[string]any{holding(1, 20), holding(2, 30)})
	f.subtype = "stock plan"
	if err := f.sync(now); err != nil {
		t.Fatalf("sync: %v", err)
	}
	accounts := repository.NewAccountRepository(db)
	acct, err := accounts.FindByPlaidAccountID(ctx, uid, f.accountID)
	if err != nil {
		t.Fatal(err)
	}
	var assetID int64
	if err := db.Raw(`SELECT id FROM assets WHERE symbol = 'AGGSTMT' AND kind = 'equity'`).Scan(&assetID).Error; err != nil || assetID == 0 {
		t.Fatalf("asset: %d %v", assetID, err)
	}
	asOf := time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)
	if err := db.Create(&model.HoldingVestingEvidence{
		UserID: uid, AccountID: acct.ID, AssetID: assetID, AsOf: asOf, Source: model.VestingSourceStatement,
		Quantity: statementDecimal("50"), VestedQuantity: statementDecimal("35"), UnvestedQuantity: statementDecimal("15"),
		UnknownQuantity: statementDecimal("0"), State: model.VestingComplete,
	}).Error; err != nil {
		t.Fatal(err)
	}
	assets := repository.NewAssetRepository(db)
	positions := repository.NewCurrentPositionRepository(db)
	val := valuation.NewService(positions, repository.NewPriceRepository(db), assets, accounts)
	detail := service.NewAccountService(db, accounts, assets, positions).WithValuation(val)
	owner, err := detail.OwnerDetail(ctx, uid, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	var pos service.AccountPosition
	for _, p := range *owner.Positions {
		if p.AssetID == assetID {
			pos = p
		}
	}
	if pos.AssetID == 0 || pos.Quantity.String() != "50" || pos.VestedQuantity == nil || pos.VestedQuantity.String() != "35" ||
		pos.UnvestedQuantity == nil || pos.UnvestedQuantity.String() != "15" || pos.VestingState != model.VestingComplete {
		t.Errorf("position = %+v, want the statement split of the 50 reported units", pos)
	}
	targetCount := 0
	members := 0
	for _, source := range owner.HoldingSources {
		if source.TargetID == nil || *source.TargetID != assetID || source.ActivityOnly {
			continue
		}
		members++
		if source.TargetVesting != nil {
			targetCount++
			tv := source.TargetVesting
			if tv.VestingState != model.VestingComplete || tv.VestedQuantity == nil || tv.VestedQuantity.String() != "35" ||
				tv.UnvestedQuantity == nil || tv.UnvestedQuantity.String() != "15" || tv.UnknownQuantity == nil || !tv.UnknownQuantity.IsZero() {
				t.Errorf("target vesting = %+v", tv)
			}
		}
		if source.VestingState == model.VestingUnknown || source.VestingState == model.VestingPartial {
			t.Errorf("source still shows stale vesting: %+v", source)
		}
	}
	if members != 2 {
		t.Fatalf("reported source members = %d, want 2; sources=%+v", members, owner.HoldingSources)
	}
	if targetCount != 1 {
		t.Errorf("target vesting present on %d sources, want once at the target level", targetCount)
	}
}

func TestStatementVestingNewerCompletePlaidThenMissingFields(t *testing.T) {
	db := openPlaidTestDB(t)
	ctx := t.Context()
	uid := seedPlaidTestUser(t, db)
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	sec := []map[string]any{{
		"security_id": "seqvest-sec", "ticker_symbol": "SEQVEST", "name": "Synthetic sequenced vesting", "type": "equity",
		"iso_currency_code": "USD",
	}}
	holding := func(withFields bool) map[string]any {
		h := map[string]any{
			"account_id": "seqvest-account", "security_id": "seqvest-sec", "quantity": 50,
			"institution_price": 10, "institution_price_as_of": "2026-05-09", "institution_value": 500, "iso_currency_code": "USD",
		}
		if withFields {
			h["vested_quantity"] = 40
			h["vested_value"] = 400
		}
		return h
	}
	f := newPortfolioOpeningFixture(t, db, uid, "seqvest", now, sec, []map[string]any{holding(true)})
	if err := f.sync(now); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	accounts := repository.NewAccountRepository(db)
	acct, err := accounts.FindByPlaidAccountID(ctx, uid, f.accountID)
	if err != nil {
		t.Fatal(err)
	}
	var assetID int64
	if err := db.Raw(`SELECT id FROM assets WHERE symbol = 'SEQVEST' AND kind = 'equity'`).Scan(&assetID).Error; err != nil || assetID == 0 {
		t.Fatalf("asset: %d %v", assetID, err)
	}
	if err := db.Create(&model.HoldingVestingEvidence{
		UserID: uid, AccountID: acct.ID, AssetID: assetID, AsOf: now.Add(-24 * time.Hour), Source: model.VestingSourceStatement,
		Quantity: statementDecimal("50"), VestedQuantity: statementDecimal("35"), UnvestedQuantity: statementDecimal("15"),
		UnknownQuantity: statementDecimal("0"), State: model.VestingComplete,
	}).Error; err != nil {
		t.Fatal(err)
	}
	f.setHoldings(holding(false))
	if err := f.sync(now.Add(24 * time.Hour)); err != nil {
		t.Fatalf("missing-fields sync: %v", err)
	}
	assets := repository.NewAssetRepository(db)
	positions := repository.NewCurrentPositionRepository(db)
	val := valuation.NewService(positions, repository.NewPriceRepository(db), assets, accounts)
	detail := service.NewAccountService(db, accounts, assets, positions).WithValuation(val)
	owner, err := detail.OwnerDetail(ctx, uid, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if owner.Balance.String() != "400" || !owner.BalanceComplete || owner.VestingPartial {
		t.Errorf("balance after missing report = %s complete=%t partial=%t, want 400 complete", owner.Balance, owner.BalanceComplete, owner.VestingPartial)
	}
	var pos service.AccountPosition
	for _, p := range *owner.Positions {
		if p.AssetID == assetID {
			pos = p
		}
	}
	if pos.AssetID == 0 || pos.VestingState != model.VestingComplete || pos.VestedQuantity == nil || pos.VestedQuantity.String() != "40" ||
		pos.UnvestedQuantity == nil || pos.UnvestedQuantity.String() != "10" ||
		pos.UnknownVestingQuantity == nil || !pos.UnknownVestingQuantity.IsZero() {
		t.Errorf("position after missing report = %+v, want newer complete Plaid split 40 vested and 10 unvested", pos)
	}
	var source *service.HoldingSource
	for i := range owner.HoldingSources {
		if owner.HoldingSources[i].TargetID != nil && *owner.HoldingSources[i].TargetID == assetID && !owner.HoldingSources[i].ActivityOnly {
			source = &owner.HoldingSources[i]
		}
	}
	if source == nil || source.VestingState != model.VestingComplete || source.VestedQuantity == nil || source.VestedQuantity.String() != "40" ||
		source.UnvestedQuantity == nil || source.UnvestedQuantity.String() != "10" ||
		source.UnknownQuantity == nil || !source.UnknownQuantity.IsZero() {
		t.Errorf("reported holding after missing report = %+v, want the complete 40/10 split", source)
	}
}

// One of two current sources reports its split, the other omits the fields.
// The statement still covers the whole asset, so the current holding, the
// reported holdings and the closed day all keep the statement split.
func TestStatementVestingMixedSourcesKeepStatement(t *testing.T) {
	db := openPlaidTestDB(t)
	ctx := t.Context()
	uid := seedPlaidTestUser(t, db)
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	sec := []map[string]any{}
	for _, id := range []string{"mixvest-lot1", "mixvest-lot2"} {
		sec = append(sec, map[string]any{
			"security_id": id, "ticker_symbol": "MIXVEST", "name": "Synthetic mixed lot",
			"type": "equity", "iso_currency_code": "USD", "isin": "US0000000020", "cusip": "000000020",
		})
	}
	holding := func(id string, qty int) map[string]any {
		return map[string]any{
			"account_id": "mixvest-account", "security_id": id, "quantity": qty,
			"institution_price": 10, "institution_price_as_of": "2026-05-09", "institution_value": qty * 10, "iso_currency_code": "USD",
		}
	}
	reported := holding("mixvest-lot1", 20)
	reported["vested_quantity"], reported["vested_value"] = 20, 200
	f := newPortfolioOpeningFixture(t, db, uid, "mixvest", now, sec, []map[string]any{holding("mixvest-lot1", 20), holding("mixvest-lot2", 30)})
	f.subtype = "stock plan"
	if err := f.sync(now); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	accounts := repository.NewAccountRepository(db)
	acct, err := accounts.FindByPlaidAccountID(ctx, uid, f.accountID)
	if err != nil {
		t.Fatal(err)
	}
	var assetID int64
	if err := db.Raw(`SELECT id FROM assets WHERE symbol = 'MIXVEST' AND kind = 'equity'`).Scan(&assetID).Error; err != nil || assetID == 0 {
		t.Fatalf("asset: %d %v", assetID, err)
	}
	if err := db.Create(&model.HoldingVestingEvidence{
		UserID: uid, AccountID: acct.ID, AssetID: assetID, AsOf: now.Add(time.Hour), Source: model.VestingSourceStatement,
		Quantity: statementDecimal("50"), VestedQuantity: statementDecimal("35"), UnvestedQuantity: statementDecimal("15"),
		UnknownQuantity: statementDecimal("0"), State: model.VestingComplete,
	}).Error; err != nil {
		t.Fatal(err)
	}
	synced := now.Add(24 * time.Hour)
	f.setHoldings(reported, holding("mixvest-lot2", 30))
	if err := f.sync(synced); err != nil {
		t.Fatalf("mixed sync: %v", err)
	}

	timeline, err := repository.LoadVestingTimeline(ctx, db, repository.Accounts(acct.ID))
	if err != nil {
		t.Fatal(err)
	}
	for _, mapped := range []bool{true, false} {
		split := timeline.Split(decimal.NewFromInt(50), acct.ID, assetID, true, synced.Add(time.Hour), mapped)
		if split.State != model.VestingComplete || split.CountedQuantity.String() != "35" || split.UnvestedQuantity.String() != "15" || !split.UnknownQuantity.IsZero() {
			t.Errorf("split (mapped=%t) = %+v, want 35 vested and 15 unvested", mapped, split)
		}
	}
	assets := repository.NewAssetRepository(db)
	positions := repository.NewCurrentPositionRepository(db)
	val := valuation.NewService(positions, repository.NewPriceRepository(db), assets, accounts)
	owner, err := service.NewAccountService(db, accounts, assets, positions).WithValuation(val).OwnerDetail(ctx, uid, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if owner.Balance.String() != "350" || !owner.BalanceComplete || owner.VestingPartial {
		t.Errorf("balance = %s complete=%t partial=%t, want 350 complete", owner.Balance, owner.BalanceComplete, owner.VestingPartial)
	}
	summaries := 0
	for _, source := range owner.HoldingSources {
		if source.VestingState == model.VestingUnknown || source.VestingState == model.VestingPartial {
			t.Errorf("source still shows stale vesting: %+v", source)
		}
		if tv := source.TargetVesting; tv != nil {
			summaries++
			if tv.VestedQuantity.String() != "35" || tv.UnvestedQuantity.String() != "15" || !tv.UnknownQuantity.IsZero() {
				t.Errorf("reported holdings = %+v, want 35 vested and 15 unvested", tv)
			}
		}
	}
	if summaries != 1 {
		t.Errorf("reported holdings show the asset split %d times, want once", summaries)
	}
}

// Two older complete bank reports do not outrank a newer statement. Reported
// holdings must show the same split as the current holding, and return to the
// bank's own split once every source reports again after the statement. The
// order in which the statement and the later reports arrive does not matter.
func TestStatementVestingReportedHoldingsFollowNewestEvidence(t *testing.T) {
	for _, tc := range []struct {
		name string
		lots []int
		// The bank repeats its numbers before the statement is imported.
		importedLast bool
	}{
		{"two sources", []int{20, 30}, false}, {"one source", []int{50}, false},
		{"two sources, statement imported last", []int{20, 30}, true}, {"one source, statement imported last", []int{50}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openPlaidTestDB(t)
			ctx := t.Context()
			uid := seedPlaidTestUser(t, db)
			now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
			tag := len(tc.lots)
			if tc.importedLast {
				tag += 2
			}
			item := fmt.Sprintf("newvest%d", tag)
			symbol := fmt.Sprintf("NEWVEST%d", tag)
			var securities, holdings []map[string]any
			for i, quantity := range tc.lots {
				id := fmt.Sprintf("%s-lot%d", item, i)
				vested := quantity * 3 / 5
				securities = append(securities, map[string]any{
					"security_id": id, "ticker_symbol": symbol, "name": "Synthetic dated lot", "type": "equity",
					"iso_currency_code": "USD", "isin": fmt.Sprintf("US000000003%d", tag), "cusip": fmt.Sprintf("00000003%d", tag),
				})
				holdings = append(holdings, map[string]any{
					"account_id": item + "-account", "security_id": id, "quantity": quantity,
					"institution_price": 10, "institution_price_as_of": "2026-05-09", "institution_value": quantity * 10, "iso_currency_code": "USD",
					"vested_quantity": vested, "vested_value": vested * 10,
				})
			}
			f := newPortfolioOpeningFixture(t, db, uid, item, now, securities, holdings)
			f.subtype = "stock plan"
			if err := f.sync(now); err != nil {
				t.Fatalf("first sync: %v", err)
			}
			accounts := repository.NewAccountRepository(db)
			acct, err := accounts.FindByPlaidAccountID(ctx, uid, f.accountID)
			if err != nil {
				t.Fatal(err)
			}
			var assetID int64
			if err := db.Raw(`SELECT id FROM assets WHERE symbol = ? AND kind = 'equity'`, symbol).Scan(&assetID).Error; err != nil || assetID == 0 {
				t.Fatalf("asset: %d %v", assetID, err)
			}
			assets := repository.NewAssetRepository(db)
			positions := repository.NewCurrentPositionRepository(db)
			val := valuation.NewService(positions, repository.NewPriceRepository(db), assets, accounts)
			detail := service.NewAccountService(db, accounts, assets, positions).WithValuation(val)
			check := func(step, vested, unvested, vestedValue string) {
				t.Helper()
				owner, err := detail.OwnerDetail(ctx, uid, acct.ID)
				if err != nil {
					t.Fatal(err)
				}
				for _, p := range *owner.Positions {
					if p.AssetID == assetID && (p.VestedQuantity == nil || p.VestedQuantity.String() != vested || p.UnvestedQuantity == nil || p.UnvestedQuantity.String() != unvested) {
						t.Errorf("%s: current holding = %+v, want %s vested and %s unvested", step, p, vested, unvested)
					}
				}
				// What the detail sheet lists for the asset: one shared split, or
				// the split of each source.
				gotVested, gotUnvested, gotValue := decimal.Zero, decimal.Zero, decimal.Zero
				members := 0
				for _, source := range owner.HoldingSources {
					if source.TargetID == nil || *source.TargetID != assetID || source.ActivityOnly {
						continue
					}
					members++
					if tv := source.TargetVesting; tv != nil {
						gotVested, gotUnvested = gotVested.Add(*tv.VestedQuantity), gotUnvested.Add(*tv.UnvestedQuantity)
					}
					if source.VestedQuantity != nil {
						gotVested, gotUnvested = gotVested.Add(*source.VestedQuantity), gotUnvested.Add(*source.UnvestedQuantity)
					}
					if source.VestedValue != nil {
						gotValue = gotValue.Add(*source.VestedValue)
					}
				}
				if members != len(tc.lots) || gotVested.String() != vested || gotUnvested.String() != unvested || gotValue.String() != vestedValue {
					t.Errorf("%s: reported holdings (%d sources) = %s vested, %s unvested, bank vested value %s; want %s, %s, %s",
						step, members, gotVested, gotUnvested, gotValue, vested, unvested, vestedValue)
				}
			}
			check("bank only", "30", "20", "300")
			if tc.importedLast {
				if err := f.sync(now.Add(24 * time.Hour)); err != nil {
					t.Fatalf("repeated sync: %v", err)
				}
				check("bank repeats", "30", "20", "300")
			}
			if err := db.Create(&model.HoldingVestingEvidence{
				UserID: uid, AccountID: acct.ID, AssetID: assetID, AsOf: now.Add(time.Hour), Source: model.VestingSourceStatement,
				Quantity: statementDecimal("50"), VestedQuantity: statementDecimal("35"), UnvestedQuantity: statementDecimal("15"),
				UnknownQuantity: statementDecimal("0"), State: model.VestingComplete,
			}).Error; err != nil {
				t.Fatal(err)
			}
			if !tc.importedLast {
				check("newer statement", "35", "15", "0")
				if err := f.sync(now.Add(24 * time.Hour)); err != nil {
					t.Fatalf("later sync: %v", err)
				}
			}
			check("newer bank reports", "30", "20", "300")
			timeline, err := repository.LoadVestingTimeline(ctx, db, repository.Accounts(acct.ID))
			if err != nil {
				t.Fatal(err)
			}
			for _, day := range []struct {
				at     time.Time
				vested string
			}{{now.Add(2 * time.Hour), "35"}, {now.Add(25 * time.Hour), "30"}} {
				if split := timeline.Split(decimal.NewFromInt(50), acct.ID, assetID, true, day.at, false); split.CountedQuantity.String() != day.vested || !split.UnknownQuantity.IsZero() {
					t.Errorf("closed day at %s = %+v, want %s vested", day.at, split, day.vested)
				}
			}
		})
	}
}

// reportedFixture is a stock plan account whose bank reports one stock in the
// given rows.
type reportedFixture struct {
	*portfolioOpeningFixture
	account, assetID int64
	at               time.Time
	rows             repository.TransactionRepository
	reports          repository.BalanceObservationRepository
	recon            *service.ReconciliationService
}

func newReportedFixture(t *testing.T, holdings ...map[string]any) *reportedFixture {
	t.Helper()
	db := openPlaidTestDB(t)
	uid := seedPlaidTestUser(t, db)
	accounts := repository.NewAccountRepository(db)
	f := &reportedFixture{
		at:   time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC),
		rows: repository.NewTransactionRepository(db), reports: repository.NewBalanceObservationRepository(db),
	}
	f.recon = service.NewReconciliationService(f.rows, f.reports, accounts, 0.05).WithDB(db)
	f.portfolioOpeningFixture = newPortfolioOpeningFixture(t, db, uid, "parts", f.at, []map[string]any{{
		"security_id": "parts-share", "ticker_symbol": "PARTS", "name": "Synthetic grants", "type": "equity", "iso_currency_code": "USD",
	}}, holdings)
	f.subtype = "stock plan"
	if err := f.sync(f.at); err != nil {
		t.Fatalf("sync: %v", err)
	}
	acct, err := accounts.FindByPlaidAccountID(t.Context(), uid, f.accountID)
	if err != nil {
		t.Fatal(err)
	}
	f.account = acct.ID
	if err := db.Raw(`SELECT id FROM assets WHERE symbol = 'PARTS' AND kind = 'equity'`).Scan(&f.assetID).Error; err != nil || f.assetID == 0 {
		t.Fatalf("asset: %d %v", f.assetID, err)
	}
	return f
}

// grantRow is one reported row. A negative vested quantity is left out.
func grantRow(quantity, vested int) map[string]any {
	row := map[string]any{
		"account_id": "parts-account", "security_id": "parts-share", "quantity": quantity,
		"institution_price": 10, "institution_price_as_of": "2026-05-09", "institution_value": quantity * 10, "iso_currency_code": "USD",
	}
	if vested >= 0 {
		row["vested_quantity"], row["vested_value"] = vested, vested*10
	}
	return row
}

func (f *reportedFixture) enter(amount string, day time.Time) {
	f.t.Helper()
	if err := f.rows.Create(f.t.Context(), &model.Transaction{
		UserID: f.userID, AccountID: f.account, AssetID: f.assetID, Amount: decimal.RequireFromString(amount),
		Kind: model.KindFlow, Source: "manual", TransactionDate: day,
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *reportedFixture) report() (*service.ReconciliationReport, service.LedgerTotal) {
	f.t.Helper()
	report, err := f.recon.Report(f.t.Context(), f.userID, f.account)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, total := range report.Totals {
		if total.AssetID == f.assetID && total.Reported != nil {
			return report, total
		}
	}
	f.t.Fatalf("totals = %+v, want the reported holding", report.Totals)
	return nil, service.LedgerTotal{}
}

// compares reads a total as "quantity vested unvested, ledger difference".
func compares(total service.LedgerTotal) string {
	r := total.Reported
	difference := "unknown"
	if r.Difference != nil {
		difference = r.Difference.String()
	}
	return fmt.Sprintf("%s %s %s, %s %s", r.Quantity, r.VestedQuantity, r.UnvestedQuantity, r.Ledger, difference)
}

// A holding that the bank lists in rows that differ never opens the ledger, so
// reconciliation shows its reported total beside the ledger instead.
func TestReconciliationShowsHoldingReportedInParts(t *testing.T) {
	f := newReportedFixture(t, grantRow(35, 35), grantRow(9, 0), grantRow(6, 0))
	is := func(when, want string) service.LedgerTotal {
		t.Helper()
		report, total := f.report()
		if got := compares(total); got != want || !total.Reported.AsOf.Equal(f.at) || total.Reported.ObservationID != nil {
			t.Errorf("%s: %s in %+v, want %s without a checkpoint", when, got, total.Reported, want)
		}
		if report.NeedsAttention {
			t.Errorf("%s: asks for an adjustment that cannot be posted", when)
		}
		return total
	}
	if total := is("without entries", "50 35 15, 0 unknown"); total.Entries != 0 || !total.Posted.IsZero() {
		t.Errorf("total = %+v, want no entries", total)
	}
	before, after := f.at.AddDate(0, 0, -5), f.at.AddDate(0, 0, 1)
	f.enter("30", before)
	is("five owned units are missing", "50 35 15, 30 5")
	report, _ := f.report()
	if related := report.Related[f.assetID]; len(related) != 1 || related[0].Amount.String() != "30" {
		t.Errorf("related = %+v, want the entry to review", related)
	}
	f.enter("4", after)
	if total := is("an entry after the report", "50 35 15, 30 5"); total.Posted.String() != "34" {
		t.Errorf("posted today = %s, want 34", total.Posted)
	}
	f.enter("5", before)
	is("the owned units are all recorded", "50 35 15, 35 0")
	f.enter("15", before)
	is("entries of the whole total are 15 too many", "50 35 15, 50 -15")
	f.enter("-50", before)
	if total := is("the entries add up to nothing", "50 35 15, 0 35"); total.Entries != 5 {
		t.Errorf("entries = %d, want 5", total.Entries)
	}

	// An older statement keeps its own figures and its own adjustment.
	insert := func(day time.Time, quantity int64) *model.AccountBalanceObservation {
		t.Helper()
		o := &model.AccountBalanceObservation{UserID: f.userID, AccountID: f.account, AssetID: f.assetID, AsOf: day, Source: "statement", ReportKind: "position", ObservedQuantity: decimal.NewFromInt(quantity)}
		if err := f.reports.Insert(t.Context(), o); err != nil {
			t.Fatal(err)
		}
		return o
	}
	stated := insert(time.Date(2026, 5, 8, 0, 0, 0, 0, time.UTC), 33)
	if err := repository.RecordHoldingVestingEvidence(t.Context(), f.db, &model.HoldingVestingEvidence{
		UserID: f.userID, AccountID: f.account, AssetID: f.assetID, AsOf: stated.AsOf, Source: model.VestingSourceStatement, Currency: "USD",
		Quantity: statementDecimal("48"), VestedQuantity: statementDecimal("33"), UnvestedQuantity: statementDecimal("15"), UnknownQuantity: statementDecimal("0"), State: model.VestingComplete,
	}); err != nil {
		t.Fatal(err)
	}
	report, total := f.report()
	if got := compares(total); got != "50 35 15, 0 35" || total.Reported.ObservationID != nil {
		t.Errorf("beside an older statement: %s in %+v", got, total.Reported)
	}
	older := report.Checkpoints[slices.IndexFunc(report.Checkpoints, func(cp service.ReconciliationCheckpoint) bool { return cp.AssetID == f.assetID })]
	if !older.CanConfirm || older.Difference.String() != "33" {
		t.Errorf("older statement = %+v, want its own 33 to confirm", older)
	}
	newer := insert(time.Date(2026, 5, 12, 0, 0, 0, 0, time.UTC), 40)
	if _, total = f.report(); total.Reported.ObservationID == nil || *total.Reported.ObservationID != newer.ID || total.Reported.Source != "statement" {
		t.Errorf("reported = %+v, want the newer statement", total.Reported)
	}

	// Without vesting details nobody knows how many units are owned.
	f.setHoldings(grantRow(35, -1), grantRow(9, -1), grantRow(7, -1))
	f.at = f.at.AddDate(0, 0, 4)
	if err := f.sync(f.at); err != nil {
		t.Fatal(err)
	}
	_, total = f.report()
	if got := compares(total); got != "51 0 0, 4 unknown" || total.Reported.VestingState != model.VestingUnknown {
		t.Errorf("vesting unknown: %s in %+v", got, total.Reported)
	}
}

// next makes the bank report the given rows four days later.
func (f *reportedFixture) next(holdings ...map[string]any) {
	f.t.Helper()
	f.at = f.at.AddDate(0, 0, 4)
	f.setHoldings(holdings...)
	if err := f.sync(f.at); err != nil {
		f.t.Fatal(err)
	}
}

// settle confirms the adjustment of the newest report as the page offers it.
func (f *reportedFixture) settle(report *service.ReconciliationReport) (offered bool, err error) {
	f.t.Helper()
	i := slices.IndexFunc(report.Checkpoints, func(cp service.ReconciliationCheckpoint) bool { return cp.AssetID == f.assetID && cp.Latest })
	if i < 0 {
		f.t.Fatalf("checkpoints = %+v, want the newest report", report.Checkpoints)
	}
	cp := report.Checkpoints[i]
	accounts := service.NewAccountService(f.db, repository.NewAccountRepository(f.db), repository.NewAssetRepository(f.db), repository.NewPositionRepository(f.db))
	_, err = accounts.ConfirmDifference(f.t.Context(), f.userID, f.account, service.DifferencePreview{
		AssetID: f.assetID, ObservationID: cp.ObservationID, Difference: &cp.Difference, Current: &cp.Current,
	})
	return cp.CanConfirm, err
}

// A ledger of only the owned units is right, also when the bank reports them in
// one row with the awards: no adjustment may add the awards to it.
func TestReconciliationNeverAddsAwards(t *testing.T) {
	f := newReportedFixture(t, grantRow(35, 35))
	f.next(grantRow(50, 35))
	report, total := f.report()
	if got := compares(total); got != "50 35 15, 35 0" || report.NeedsAttention || total.Reported.ObservationID == nil {
		t.Errorf("only owned units: %s, attention %v", got, report.NeedsAttention)
	}
	flags, err := f.recon.AttentionSummaries(t.Context(), f.userID)
	if err != nil || len(flags) != 0 {
		t.Errorf("attention = %+v %v, want none", flags, err)
	}
	f.enter("-5", f.at.AddDate(0, 0, -2))
	report, total = f.report()
	if got := compares(total); got != "50 35 15, 30 5" {
		t.Errorf("five owned units are missing: %s", got)
	}
	if flags, err = f.recon.AttentionSummaries(t.Context(), f.userID); err != nil || flags[f.account].Delta.String() != "5" {
		t.Errorf("attention = %+v %v, want 5", flags, err)
	}
	if offered, err := f.settle(report); offered || !errors.Is(err, service.ErrDifferenceChanged) {
		t.Errorf("adjustment offered %v, confirm = %v, want it refused", offered, err)
	}
}

// An opening from one row holds its awards too. They stay out of every later
// difference until they vest, and ordinary entries never count as awards.
func TestReconciliationKeepsAwardsOfOpening(t *testing.T) {
	one := func(quantity, vested int) []map[string]any { return []map[string]any{grantRow(quantity, vested)} }
	for _, tc := range []struct {
		name            string
		opened          []map[string]any
		later           [][]map[string]any
		entered, wanted string
		attention       string
		offered         bool
	}{
		{"nothing changed", one(50, 35), nil, "", "50 35 15, 50 0", "", false},
		{"an owned unit is missing", one(50, 35), [][]map[string]any{one(51, 36)}, "", "51 36 15, 50 1", "1", true},
		{"an owned unit too many", one(50, 35), [][]map[string]any{one(50, 35)}, "1", "50 35 15, 51 -1", "-1", true},
		{"awards vested", one(50, 35), [][]map[string]any{one(50, 40)}, "", "50 40 10, 50 0", "", false},
		{"new awards", one(50, 35), [][]map[string]any{one(60, 35)}, "", "60 35 25, 50 0", "", false},
		{"new awards after all vested", one(50, 35), [][]map[string]any{one(50, 50), one(60, 50)}, "", "60 50 10, 50 0", "", false},
		{"opened with owned units", one(35, 35), [][]map[string]any{one(50, 35)}, "15", "50 35 15, 50 -15", "-15", false},
		{"opened with fewer awards", one(20, 10), [][]map[string]any{one(50, 35)}, "30", "50 35 15, 50 -5", "-5", false},
		{"opened before vesting was known", one(40, -1), [][]map[string]any{one(50, 35)}, "10", "50 35 15, 50 0", "", false},
		{"vesting still unknown", one(50, -1), [][]map[string]any{one(51, -1)}, "", "51 0 0, 50 unknown", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newReportedFixture(t, tc.opened...)
			for _, holdings := range tc.later {
				f.next(holdings...)
			}
			if tc.entered != "" {
				f.enter(tc.entered, f.at.AddDate(0, 0, -2))
			}
			report, total := f.report()
			if got := compares(total); got != tc.wanted || report.NeedsAttention != (tc.attention != "") {
				t.Errorf("%s, attention %v, want %s", got, report.NeedsAttention, tc.wanted)
			}
			flags, err := f.recon.AttentionSummaries(t.Context(), f.userID)
			if flag, ok := flags[f.account]; err != nil || ok != (tc.attention != "") || (ok && flag.Delta.String() != tc.attention) {
				t.Errorf("attention = %+v %v, want %q", flags, err, tc.attention)
			}
			offered, err := f.settle(report)
			if offered != tc.offered || (err == nil) != tc.offered {
				t.Fatalf("adjustment offered %v, confirm = %v, want %v", offered, err, tc.offered)
			}
			if tc.offered {
				if _, total = f.report(); !total.Reported.Difference.IsZero() {
					t.Errorf("after the adjustment: %s", compares(total))
				}
			}
		})
	}
}
