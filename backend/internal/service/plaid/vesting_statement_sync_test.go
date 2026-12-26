package plaid_test

import (
	"fmt"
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

// A holding that the bank lists in rows that differ never opens the ledger, so
// reconciliation shows its reported total beside the ledger instead.
func TestReconciliationShowsHoldingReportedInParts(t *testing.T) {
	db := openPlaidTestDB(t)
	ctx := t.Context()
	uid := seedPlaidTestUser(t, db)
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	grant := func(qty, vested int) map[string]any {
		return map[string]any{
			"account_id": "parts-account", "security_id": "parts-share", "quantity": qty, "vested_quantity": vested, "vested_value": vested * 10,
			"institution_price": 10, "institution_price_as_of": "2026-05-09", "institution_value": qty * 10, "iso_currency_code": "USD",
		}
	}
	f := newPortfolioOpeningFixture(t, db, uid, "parts", now, []map[string]any{{
		"security_id": "parts-share", "ticker_symbol": "PARTS", "name": "Synthetic grants", "type": "equity", "iso_currency_code": "USD",
	}}, []map[string]any{grant(35, 35), grant(9, 0), grant(6, 0)})
	f.subtype = "stock plan"
	if err := f.sync(now); err != nil {
		t.Fatalf("sync: %v", err)
	}
	accounts, rows := repository.NewAccountRepository(db), repository.NewTransactionRepository(db)
	acct, err := accounts.FindByPlaidAccountID(ctx, uid, f.accountID)
	if err != nil {
		t.Fatal(err)
	}
	var assetID int64
	if err := db.Raw(`SELECT id FROM assets WHERE symbol = 'PARTS' AND kind = 'equity'`).Scan(&assetID).Error; err != nil || assetID == 0 {
		t.Fatalf("asset: %d %v", assetID, err)
	}
	recon := service.NewReconciliationService(rows, repository.NewBalanceObservationRepository(db), accounts, 0.05).WithDB(db)
	reported := func() (service.LedgerTotal, *service.HoldingReport) {
		t.Helper()
		report, err := recon.Report(ctx, uid, acct.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, total := range report.Totals {
			if total.AssetID == assetID {
				if total.Reported == nil || total.Reported.Quantity.String() != "50" || !total.Reported.AsOf.Equal(now) ||
					total.Reported.VestedQuantity == nil || total.Reported.VestedQuantity.String() != "35" {
					t.Fatalf("reported = %+v, want 50 units with 35 vested", total.Reported)
				}
				return total, total.Reported
			}
		}
		t.Fatalf("totals = %+v, want the reported holding", report.Totals)
		return service.LedgerTotal{}, nil
	}
	if total, got := reported(); !total.Posted.IsZero() || got.Difference != nil {
		t.Errorf("without entries: posted %s difference %v, want nothing to compare", total.Posted, got.Difference)
	}
	for _, step := range []struct{ amount, difference string }{
		{"30", "5"}, // five owned units are missing
		{"5", "0"},  // the owned units are all recorded
		{"15", "0"}, // the ledger carries the whole reported total
	} {
		if err := rows.Create(ctx, &model.Transaction{
			UserID: uid, AccountID: acct.ID, AssetID: assetID, Amount: decimal.RequireFromString(step.amount),
			Kind: model.KindFlow, Source: "manual", TransactionDate: now.AddDate(0, 0, -5),
		}); err != nil {
			t.Fatal(err)
		}
		if _, got := reported(); got.Difference == nil || got.Difference.String() != step.difference {
			t.Errorf("after %s more units: difference = %v, want %s", step.amount, got.Difference, step.difference)
		}
	}
}
