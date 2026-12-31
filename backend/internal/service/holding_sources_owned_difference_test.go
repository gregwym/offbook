package service_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

type ownedDiffFixture struct {
	t       *testing.T
	p       *portfolio
	account int64
	item    model.PlaidItem
	at      time.Time
}

func newOwnedDiffFixture(t *testing.T, symbol string) *ownedDiffFixture {
	t.Helper()
	p := newPortfolio(t)
	f := &ownedDiffFixture{t: t, p: p, at: time.Now().UTC().Add(-time.Hour).Truncate(time.Second)}
	f.item = model.PlaidItem{UserID: p.user, PlaidItemID: symbol + "-item", AccessTokenEnc: []byte("fixture")}
	if err := p.g.Create(&f.item).Error; err != nil {
		t.Fatal(err)
	}
	f.account = linkedBrokerage(t, p.g, p.user, symbol, symbol+"-item")
	t.Cleanup(func() {
		p.g.Unscoped().Where("account_id = ?", f.account).Delete(&model.Position{})
		p.g.Unscoped().Exec(`DELETE FROM plaid_holding_links WHERE account_id = ?`, f.account)
		p.g.Unscoped().Where("account_id = ?", f.account).Delete(&model.HoldingVestingEvidence{})
		p.g.Unscoped().Exec(`DELETE FROM activity_asset_choices WHERE account_id = ?`, f.account)
		p.g.Unscoped().Where("user_id = ? AND plaid_item_id = ?", p.user, f.item.PlaidItemID).Delete(&model.PlaidItem{})
	})
	return f
}

type ownedDiffVesting struct {
	vested, unvested, unknown *string
	state                     string
	stockPlan                 bool
}

func ptrText(v string) *string { return &v }

func (f *ownedDiffFixture) addLink(assetID int64, symbol, securityID, quantity string, vesting ownedDiffVesting) {
	f.t.Helper()
	nullable := func(p *string) any {
		if p == nil {
			return nil
		}
		return *p
	}
	parts := fmt.Sprintf(`[{"quantity":"%s"}]`, quantity)
	if err := f.p.g.Exec(`INSERT INTO plaid_holding_links
		(account_id, plaid_item_id, security_id, symbol, security_name, source_asset_id, ambiguous, as_of, present, quantity, parts,
		 vested_quantity, unvested_quantity, unknown_quantity, vesting_state, stock_plan)
		VALUES (?, ?, ?, ?, ?, ?, false, ?, true, CAST(? AS numeric), CAST(? AS jsonb),
		        CAST(? AS numeric), CAST(? AS numeric), CAST(? AS numeric), ?, ?)`,
		f.account, f.item.ID, securityID, symbol, symbol, assetID, f.at, quantity, parts,
		nullable(vesting.vested), nullable(vesting.unvested), nullable(vesting.unknown), vesting.state, vesting.stockPlan).Error; err != nil {
		f.t.Fatalf("insert holding link: %v", err)
	}
}

func (f *ownedDiffFixture) addEvidence(assetID int64, asOf time.Time, quantity string, vested, unvested, unknown *string, state, reason string, stockPlan bool) {
	f.t.Helper()
	row := &model.HoldingVestingEvidence{
		UserID: f.p.user, AccountID: f.account, AssetID: assetID, AsOf: asOf, Source: "plaid",
		Quantity: decp(quantity), State: state, Reason: reason, StockPlan: stockPlan,
	}
	if vested != nil {
		row.VestedQuantity = decp(*vested)
	}
	if unvested != nil {
		row.UnvestedQuantity = decp(*unvested)
	}
	if unknown != nil {
		row.UnknownQuantity = decp(*unknown)
	}
	if err := f.p.g.Create(row).Error; err != nil {
		f.t.Fatalf("insert vesting evidence: %v", err)
	}
}

func (f *ownedDiffFixture) observe(assetID int64, quantity string, at time.Time) *model.AccountBalanceObservation {
	f.t.Helper()
	o := &model.AccountBalanceObservation{
		UserID: f.p.user, AccountID: f.account, AssetID: assetID,
		ObservedQuantity: decimal.RequireFromString(quantity), AsOf: at, Source: "plaid",
	}
	if err := f.p.g.Create(o).Error; err != nil {
		f.t.Fatalf("insert observation: %v", err)
	}
	return o
}

func (f *ownedDiffFixture) addFlow(assetID int64, amount string, day time.Time) {
	f.t.Helper()
	row := &model.Transaction{
		UserID: f.p.user, AccountID: f.account, AssetID: assetID,
		Amount: decimal.RequireFromString(amount), Kind: model.KindFlow, Source: "manual", TransactionDate: day,
	}
	if err := f.p.g.Create(row).Error; err != nil {
		f.t.Fatalf("insert flow: %v", err)
	}
}

func (f *ownedDiffFixture) setPosition(assetID int64, quantity string) {
	f.t.Helper()
	position := &model.Position{
		UserID: f.p.user, AccountID: f.account, AssetID: assetID, Quantity: decimal.RequireFromString(quantity),
	}
	if err := repository.NewPositionRepository(f.p.g).Upsert(f.t.Context(), position); err != nil {
		f.t.Fatalf("upsert position: %v", err)
	}
}

func (f *ownedDiffFixture) setLedger(assetID int64, quantity string) {
	f.t.Helper()
	f.addFlow(assetID, quantity, f.at.Add(-24*time.Hour))
	f.setPosition(assetID, quantity)
}

func (f *ownedDiffFixture) accountService() *service.AccountService {
	return service.NewAccountService(f.p.g, repository.NewAccountRepository(f.p.g), repository.NewAssetRepository(f.p.g), repository.NewPositionRepository(f.p.g))
}

func (f *ownedDiffFixture) sources() []service.HoldingSource {
	f.t.Helper()
	owner, err := f.accountService().OwnerDetail(f.t.Context(), f.p.user, f.account)
	if err != nil {
		f.t.Fatalf("owner detail: %v", err)
	}
	return owner.HoldingSources
}

func (f *ownedDiffFixture) sourceDifference(assetID int64) (*decimal.Decimal, int) {
	f.t.Helper()
	var difference *decimal.Decimal
	count := 0
	for _, source := range f.sources() {
		if source.TargetID != nil && *source.TargetID == assetID && source.TargetDifference != nil {
			difference = source.TargetDifference
			count++
		}
	}
	return difference, count
}

func (f *ownedDiffFixture) reconciliationDifference(assetID int64) *decimal.Decimal {
	f.t.Helper()
	svc := service.NewReconciliationService(
		repository.NewTransactionRepository(f.p.g),
		repository.NewBalanceObservationRepository(f.p.g),
		repository.NewAccountRepository(f.p.g), 0.01,
	).WithDB(f.p.g)
	report, err := svc.Report(f.t.Context(), f.p.user, f.account)
	if err != nil {
		f.t.Fatalf("reconciliation report: %v", err)
	}
	for _, total := range report.Totals {
		if total.AssetID == assetID && total.Reported != nil {
			return total.Reported.Difference
		}
	}
	f.t.Fatalf("no reported holding for asset %d: %+v", assetID, report.Totals)
	return nil
}

func wantOwnedDifference(t *testing.T, what string, got *decimal.Decimal, want string) {
	t.Helper()
	if want == "" {
		if got != nil {
			t.Errorf("%s = %s, want no difference", what, got)
		}
		return
	}
	if got == nil || !got.Equal(decimal.RequireFromString(want)) {
		t.Errorf("%s = %v, want %s", what, got, want)
	}
}

func TestReportedHoldingsUseOwnedDifference(t *testing.T) {
	t.Run("vested shares match the ledger", func(t *testing.T) {
		f := newOwnedDiffFixture(t, "VDIFFA")
		stock := stockAsset(t, f.p.g, "VESTDIFFA")
		f.addLink(stock, "VESTDIFFA", "lot-a", "100", ownedDiffVesting{ptrText("40"), ptrText("60"), ptrText("0"), model.VestingComplete, true})
		f.addEvidence(stock, f.at, "100", ptrText("40"), ptrText("60"), ptrText("0"), model.VestingComplete, "", true)
		f.observe(stock, "100", f.at)
		f.setLedger(stock, "40")

		page, count := f.sourceDifference(stock)
		wantOwnedDifference(t, "reported holdings difference", page, "0")
		if count != 1 {
			t.Errorf("sources with a target difference = %d, want 1", count)
		}
		wantOwnedDifference(t, "reconciliation difference", f.reconciliationDifference(stock), "0")
	})

	t.Run("missing owned shares is the difference", func(t *testing.T) {
		f := newOwnedDiffFixture(t, "VDIFFB")
		stock := stockAsset(t, f.p.g, "VESTDIFFB")
		f.addLink(stock, "VESTDIFFB", "lot-b", "100", ownedDiffVesting{ptrText("40"), ptrText("60"), ptrText("0"), model.VestingComplete, true})
		f.addEvidence(stock, f.at, "100", ptrText("40"), ptrText("60"), ptrText("0"), model.VestingComplete, "", true)
		f.observe(stock, "100", f.at)
		f.setLedger(stock, "35")

		wantOwnedDifference(t, "reported holdings difference", firstDifference(t, f, stock), "5")
		wantOwnedDifference(t, "reconciliation difference", f.reconciliationDifference(stock), "5")
	})

	t.Run("unknown vesting hides the difference", func(t *testing.T) {
		f := newOwnedDiffFixture(t, "VDIFFC")
		stock := stockAsset(t, f.p.g, "VESTDIFFC")
		f.addLink(stock, "VESTDIFFC", "lot-c", "100", ownedDiffVesting{nil, nil, ptrText("100"), model.VestingUnknown, true})
		f.addEvidence(stock, f.at, "100", nil, nil, ptrText("100"), model.VestingUnknown, "Vesting details missing from this report", true)
		f.observe(stock, "100", f.at)
		f.setLedger(stock, "40")

		page, count := f.sourceDifference(stock)
		wantOwnedDifference(t, "reported holdings difference", page, "")
		if count != 0 {
			t.Errorf("sources with a target difference = %d, want 0", count)
		}
		wantOwnedDifference(t, "reconciliation difference", f.reconciliationDifference(stock), "")
	})

	t.Run("ordinary holding without vesting keeps total less ledger", func(t *testing.T) {
		f := newOwnedDiffFixture(t, "VDIFFD")
		stock := stockAsset(t, f.p.g, "VESTDIFFD")
		f.addLink(stock, "VESTDIFFD", "lot-d", "4", ownedDiffVesting{})
		f.observe(stock, "4", f.at)
		f.setLedger(stock, "6")

		wantOwnedDifference(t, "reported holdings difference", firstDifference(t, f, stock), "-2")
		wantOwnedDifference(t, "reconciliation difference", f.reconciliationDifference(stock), "-2")
	})

	t.Run("two sources add up once", func(t *testing.T) {
		f := newOwnedDiffFixture(t, "VDIFFE")
		stock := stockAsset(t, f.p.g, "VESTDIFFE")
		f.addLink(stock, "VESTDIFFE", "lot-e1", "60", ownedDiffVesting{ptrText("40"), ptrText("20"), ptrText("0"), model.VestingComplete, true})
		f.addLink(stock, "VESTDIFFE", "lot-e2", "40", ownedDiffVesting{ptrText("0"), ptrText("40"), ptrText("0"), model.VestingComplete, true})
		f.addEvidence(stock, f.at, "100", ptrText("40"), ptrText("60"), ptrText("0"), model.VestingComplete, "", true)
		f.observe(stock, "100", f.at)
		f.setLedger(stock, "35")

		page, count := f.sourceDifference(stock)
		wantOwnedDifference(t, "reported holdings difference", page, "5")
		if count != 1 {
			t.Errorf("sources with a target difference = %d, want 1", count)
		}
		wantOwnedDifference(t, "reconciliation difference", f.reconciliationDifference(stock), "5")
	})
}

func firstDifference(t *testing.T, f *ownedDiffFixture, assetID int64) *decimal.Decimal {
	t.Helper()
	difference, _ := f.sourceDifference(assetID)
	return difference
}

func TestReportedHoldingsOwnedDifferenceFollowsLedgerAndVesting(t *testing.T) {
	t.Run("old ledger that holds unvested shares matches the bank total", func(t *testing.T) {
		f := newOwnedDiffFixture(t, "VDIFFOLD")
		stock := stockAsset(t, f.p.g, "VESTOLD")
		f.addLink(stock, "VESTOLD", "lot-old", "100", ownedDiffVesting{ptrText("40"), ptrText("60"), ptrText("0"), model.VestingComplete, true})
		f.addEvidence(stock, f.at, "100", ptrText("40"), ptrText("60"), ptrText("0"), model.VestingComplete, "", true)
		obs := f.observe(stock, "100", f.at)
		opening := &model.Transaction{
			UserID: f.p.user, AccountID: f.account, AssetID: stock, Amount: decimal.RequireFromString("100"),
			Kind: model.KindOpeningBalance, Source: "system", TransactionDate: f.at.Add(-24 * time.Hour), CausedByObservationID: &obs.ID,
		}
		if err := f.p.g.Create(opening).Error; err != nil {
			t.Fatal(err)
		}
		f.setPosition(stock, "100")

		wantOwnedDifference(t, "reported holdings difference", firstDifference(t, f, stock), "0")
		wantOwnedDifference(t, "reconciliation difference", f.reconciliationDifference(stock), "0")
	})

	t.Run("newly vested units are a difference until their entry arrives", func(t *testing.T) {
		f := newOwnedDiffFixture(t, "VDIFFVEST")
		stock := stockAsset(t, f.p.g, "VESTCHANGE")
		at2 := f.at.Add(30 * time.Minute)
		f.addLink(stock, "VESTCHANGE", "lot-vest", "100", ownedDiffVesting{ptrText("50"), ptrText("50"), ptrText("0"), model.VestingComplete, true})
		f.addEvidence(stock, f.at, "100", ptrText("40"), ptrText("60"), ptrText("0"), model.VestingComplete, "", true)
		f.observe(stock, "100", at2)
		f.setLedger(stock, "40")

		wantOwnedDifference(t, "reported holdings difference before vesting", firstDifference(t, f, stock), "0")
		wantOwnedDifference(t, "reconciliation difference before vesting", f.reconciliationDifference(stock), "0")

		f.addEvidence(stock, at2, "100", ptrText("50"), ptrText("50"), ptrText("0"), model.VestingComplete, "", true)
		wantOwnedDifference(t, "reported holdings difference after vesting", firstDifference(t, f, stock), "10")
		wantOwnedDifference(t, "reconciliation difference after vesting", f.reconciliationDifference(stock), "10")

		f.addFlow(stock, "10", at2.Add(-time.Minute))
		f.setPosition(stock, "50")
		wantOwnedDifference(t, "reported holdings difference after entry", firstDifference(t, f, stock), "0")
		wantOwnedDifference(t, "reconciliation difference after entry", f.reconciliationDifference(stock), "0")
	})
}

func TestReportedHoldingsMatchPreviewUsesOwnedDifference(t *testing.T) {
	f := newOwnedDiffFixture(t, "VDIFFPREV")
	stock := stockAsset(t, f.p.g, "VESTPREV")
	f.addLink(stock, "VESTPREV", "lot-prev", "100", ownedDiffVesting{ptrText("40"), ptrText("60"), ptrText("0"), model.VestingComplete, true})
	f.addEvidence(stock, f.at, "100", ptrText("40"), ptrText("60"), ptrText("0"), model.VestingComplete, "", true)
	f.observe(stock, "100", f.at)
	f.setLedger(stock, "40")

	unknown := stockAsset(t, f.p.g, "UNKPREV")
	f.addLink(unknown, "UNKPREV", "lot-unk", "20", ownedDiffVesting{nil, nil, ptrText("20"), model.VestingUnknown, true})
	f.addEvidence(unknown, f.at, "20", nil, nil, ptrText("20"), model.VestingUnknown, "Vesting details missing from this report", true)
	f.observe(unknown, "20", f.at)
	f.setLedger(unknown, "10")

	old := f.p.coin("OLDVDIFF")
	f.p.entry(f.account, old, f.at.Add(-72*time.Hour), "5", "")

	findOld := func() service.HoldingSource {
		t.Helper()
		for _, source := range f.sources() {
			if source.ActivityOnly {
				return source
			}
		}
		t.Fatal("missing historical activity source")
		return service.HoldingSource{}
	}
	source := findOld()
	if source.MatchDifferences == nil {
		t.Fatalf("historical source has no match previews: %+v", source)
	}
	preview, ok := source.MatchDifferences[stock]
	if !ok {
		t.Fatalf("missing preview for %d in %+v", stock, source.MatchDifferences)
	}
	wantOwnedDifference(t, "preview against complete vesting", preview, "-5")
	unknownPreview, ok := source.MatchDifferences[unknown]
	if !ok || unknownPreview != nil {
		t.Fatalf("preview against unknown vesting = %v (present %t), want present and unknown", unknownPreview, ok)
	}

	svc := f.accountService()
	assetID := stock
	if err := svc.ChooseHolding(f.t.Context(), f.p.user, f.account, service.HoldingChoice{
		ID: source.ID, AsOf: source.AsOf, Previous: source.ChosenAssetID, AssetID: &assetID,
	}); err != nil {
		t.Fatalf("match historical source: %v", err)
	}
	wantOwnedDifference(t, "difference after matching", firstDifference(t, f, stock), "-5")

	matched := findOld()
	clear := int64(0)
	if err := svc.ChooseHolding(f.t.Context(), f.p.user, f.account, service.HoldingChoice{
		ID: matched.ID, AsOf: matched.AsOf, Previous: matched.ChosenAssetID, AssetID: &clear,
	}); err != nil {
		t.Fatalf("unmatch historical source: %v", err)
	}
	wantOwnedDifference(t, "difference after matching back", firstDifference(t, f, stock), "0")
}
