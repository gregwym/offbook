package plaid_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
)

func TestVestingSourceSync(t *testing.T) {
	db := openPlaidTestDB(t)
	ctx := t.Context()
	uid := seedPlaidTestUser(t, db)
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	sec := []map[string]any{}
	for i := 1; i <= 5; i++ {
		sec = append(sec, map[string]any{
			"security_id": "rsu" + string(rune('0'+i)), "ticker_symbol": "VEST", "name": "Synthetic RSU", "type": "equity",
			"iso_currency_code": "USD", "isin": "US0000000001", "cusip": "000000001",
		})
	}
	holding := func(secID string, qty, value, vestedQty, vestedValue any) map[string]any {
		h := map[string]any{
			"account_id": "vest-account", "security_id": secID, "quantity": qty,
			"institution_price": 10, "institution_price_as_of": "2026-05-09",
			"institution_value": value, "iso_currency_code": "USD",
		}
		if vestedQty != "absent" {
			h["vested_quantity"] = vestedQty
		}
		if vestedValue != "absent" {
			h["vested_value"] = vestedValue
		}
		return h
	}
	// Five rows of the same ticker (separate security ids) merge into one asset.
	// Unique values sum to the reported account total (900...002). The trailing
	// duplicate is a semantic repeat of rsu1 and must not add units; the null row
	// leaves 10 units with unknown vesting.
	rows := []map[string]any{
		holding("rsu1", json.Number("40.000000000000000001"), json.Number("400.000000000000000001"), json.Number("40.000000000000000001"), json.Number("400.000000000000000001")),
		holding("rsu2", 20, json.Number("200.000000000000000001"), json.Number("10"), json.Number("100")),
		holding("rsu3", 20, json.Number("200"), json.Number("0"), json.Number("0")),
		holding("rsu4", 10, json.Number("100"), nil, nil),
		holding("rsu1", json.Number("40.000000000000000001"), json.Number("400.000000000000000001"), json.Number("40.000000000000000001"), json.Number("400.000000000000000001")),
	}
	// Keep reported total equal to the unique rows (900), matching the exact
	// values Plaid would return.
	total, err := decimal.NewFromString("900.000000000000000002")
	if err != nil {
		t.Fatal(err)
	}
	f := newPortfolioOpeningFixture(t, db, uid, "vest", now, sec, rows)
	f.subtype = "stock plan"
	f.total = json.Number(total.String())
	if err := f.sync(now); err != nil {
		t.Fatalf("sync holdings: %v", err)
	}
	accounts := repository.NewAccountRepository(db)
	acct, err := accounts.FindByPlaidAccountID(ctx, uid, f.accountID)
	if err != nil {
		t.Fatal(err)
	}
	var assetID int64
	if err := db.Raw(`SELECT id FROM assets WHERE symbol = 'VEST' AND kind = 'equity'`).Scan(&assetID).Error; err != nil || assetID == 0 {
		t.Fatalf("asset: %d %v", assetID, err)
	}

	// Raw read exposes exact decimals, explicit zero and missing fields.
	// A previous investment product record lets the live view read the
	// existing connection without adding another request type.
	var itemID int64
	if err := db.Raw(`SELECT id FROM plaid_items WHERE plaid_item_id = ? AND user_id = ?`, f.itemID, uid).Scan(&itemID).Error; err != nil || itemID == 0 {
		t.Fatalf("item id = %d %v", itemID, err)
	}
	if err := db.Exec(`INSERT INTO source_records (user_id, plaid_item_id, source, source_key, digest, product, event, booked_date, outcome, current, first_seen_at, last_seen_at)
		VALUES (?, ?, 'plaid', 'seed-investment', 'seed', 'investment', 'added', '2026-05-10', 'booked', false, now(), now())`, uid, itemID).Error; err != nil {
		t.Fatal(err)
	}
	live, err := f.svc.ReadLive(ctx, uid, plaidsvc.LiveQuery{AccountID: acct.ID, View: "holdings"})
	if err != nil {
		t.Fatalf("live read: %v", err)
	}
	raw, err := json.Marshal(live.Data)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Holdings []map[string]json.RawMessage `json:"holdings"`
		Accounts []map[string]any             `json:"accounts"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Holdings) != 5 {
		t.Fatalf("raw holdings = %d, want 5", len(decoded.Holdings))
	}
	if got := string(decoded.Holdings[0]["vested_quantity"]); got != `"40.000000000000000001"` {
		t.Errorf("raw vested_quantity = %s", got)
	}
	if got := string(decoded.Holdings[1]["vested_quantity"]); got != `"10"` {
		t.Errorf("raw second vested_quantity = %s", got)
	}
	if got := string(decoded.Holdings[2]["vested_quantity"]); got != `"0"` {
		t.Errorf("raw explicit zero = %s", got)
	}
	if _, present := decoded.Holdings[3]["vested_quantity"]; present {
		t.Errorf("null vested_quantity should be absent in raw view: %s", decoded.Holdings[3]["vested_quantity"])
	}
	if len(decoded.Accounts) == 0 || decoded.Accounts[0]["subtype"] != "stock plan" {
		t.Errorf("raw account subtype = %+v", decoded.Accounts)
	}

	// Normal sync saved the evidence and stock plan identity.
	var evidence []model.HoldingVestingEvidence
	if err := db.Where("account_id = ? AND asset_id = ?", acct.ID, assetID).Order("as_of, id").Find(&evidence).Error; err != nil {
		t.Fatal(err)
	}
	if len(evidence) != 1 {
		t.Fatalf("evidence rows = %d, want 1", len(evidence))
	}
	ev := evidence[0]
	if ev.State != model.VestingPartial || ev.Quantity == nil || ev.Quantity.String() != "90.000000000000000001" ||
		ev.VestedQuantity == nil || ev.VestedQuantity.String() != "50.000000000000000001" ||
		ev.UnvestedQuantity == nil || ev.UnvestedQuantity.String() != "30" ||
		ev.UnknownQuantity == nil || ev.UnknownQuantity.String() != "10" || !ev.StockPlan {
		t.Fatalf("evidence = %+v", ev)
	}
	var stockPlan bool
	if err := db.Raw(`SELECT stock_plan FROM holding_vesting_accounts WHERE account_id = ?`, acct.ID).Scan(&stockPlan).Error; err != nil || !stockPlan {
		t.Fatalf("stock plan profile = %t %v", stockPlan, err)
	}

	// The ledger position keeps the total, including unvested units.
	var positionQty string
	if err := db.Raw(`SELECT quantity::text FROM positions WHERE account_id = ? AND asset_id = ? AND deleted_at IS NULL`, acct.ID, assetID).Scan(&positionQty).Error; err != nil {
		t.Fatal(err)
	}
	if positionQty != "90.000000000000000001" {
		t.Fatalf("position total = %q, want 90.000000000000000001", positionQty)
	}
	var openingSum string
	if err := db.Raw(`SELECT COALESCE(SUM(amount), 0)::text FROM transactions WHERE account_id = ? AND asset_id = ? AND deleted_at IS NULL`, acct.ID, assetID).Scan(&openingSum).Error; err != nil {
		t.Fatal(err)
	}
	if openingSum != "90.000000000000000001" {
		t.Fatalf("ledger total = %q, want 90.000000000000000001", openingSum)
	}

	// Account detail values vested units only and marks unknown vesting partial.
	assets := repository.NewAssetRepository(db)
	positions := repository.NewCurrentPositionRepository(db)
	val := valuation.NewService(positions, repository.NewPriceRepository(db), assets, accounts)
	detail := service.NewAccountService(db, accounts, assets, positions).WithValuation(val)
	owner, err := detail.OwnerDetail(ctx, uid, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if owner.Balance.String() != "500.00000000000000001" || owner.BalanceComplete || !owner.VestingPartial {
		t.Errorf("account balance = %s complete=%t partial=%t", owner.Balance, owner.BalanceComplete, owner.VestingPartial)
	}
	if owner.Positions == nil || len(*owner.Positions) != 1 {
		t.Fatalf("positions = %+v", owner.Positions)
	}
	p := (*owner.Positions)[0]
	if p.Quantity.String() != "90.000000000000000001" || p.VestedQuantity == nil || p.VestedQuantity.String() != "50.000000000000000001" ||
		p.UnvestedQuantity == nil || p.UnvestedQuantity.String() != "30" ||
		p.UnknownVestingQuantity == nil || p.UnknownVestingQuantity.String() != "10" || p.VestingState != model.VestingPartial {
		t.Errorf("position detail = %+v", p)
	}
	if owner.HoldingSources == nil || len(owner.HoldingSources) != 4 {
		t.Fatalf("holding sources = %+v", owner.HoldingSources)
	}
	foundUnknown, foundZero, foundDuplicate := false, false, false
	for _, src := range owner.HoldingSources {
		switch {
		case src.VestingState == model.VestingUnknown && src.UnknownQuantity != nil && src.UnknownQuantity.String() == "10":
			foundUnknown = true
		case src.VestingState == model.VestingComplete && src.VestedQuantity != nil && src.VestedQuantity.IsZero() && src.UnvestedQuantity != nil && src.UnvestedQuantity.String() == "20":
			foundZero = true
		}
		var parts []map[string]any
		if err := json.Unmarshal(src.Parts, &parts); err != nil {
			t.Fatalf("parts = %s err=%v", src.Parts, err)
		}
		if len(parts) == 2 && parts[1]["reason"] == "duplicate" {
			foundDuplicate = true
			if parts[0]["vested_quantity"] != "40.000000000000000001" || parts[1]["vested_quantity"] != "40.000000000000000001" {
				t.Errorf("duplicate part evidence = %v", parts)
			}
		}
		for _, part := range parts {
			if part["quantity"] != nil && part["quantity"] == "20" && part["vested_quantity"] == "0" {
				foundZero = foundZero || true
			}
		}
	}
	if !foundUnknown || !foundZero || !foundDuplicate {
		t.Fatalf("source states unknown=%t zero=%t duplicate=%t: %+v", foundUnknown, foundZero, foundDuplicate, owner.HoldingSources)
	}

	// Summaries and allocation use the same counted value.
	dash := service.NewDashboardService(repository.NewDashboardRepository(db), val)
	dash.SetClock(func() time.Time { return now })
	summary, err := dash.Summarize(ctx, repository.PersonalBook(uid), service.PeriodCurrentMonth)
	if err != nil {
		t.Fatal(err)
	}
	if summary.NetWorth != "500.00000000000000001" || summary.NetWorthComplete {
		t.Errorf("summary net worth = %s complete=%t", summary.NetWorth, summary.NetWorthComplete)
	}
	allocation, err := dash.Allocation(ctx, repository.PersonalBook(uid))
	if err != nil {
		t.Fatal(err)
	}
	if len(allocation) != 1 || allocation[0].Value != "500.00000000000000001" || allocation[0].Complete {
		t.Errorf("allocation = %+v", allocation)
	}

	// Repeating the sync with the rows in another order changes nothing.
	reversed := make([]map[string]any, len(rows))
	for i := range rows {
		reversed[len(rows)-1-i] = rows[i]
	}
	f.setHoldings(reversed...)
	if err := f.sync(now); err != nil {
		t.Fatalf("repeat sync: %v", err)
	}
	if err := db.Where("account_id = ? AND asset_id = ?", acct.ID, assetID).Find(&evidence).Error; err != nil {
		t.Fatal(err)
	}
	if len(evidence) != 1 {
		t.Fatalf("repeat sync evidence rows = %d, want 1", len(evidence))
	}
	var ledgerRows int64
	if err := db.Model(&model.Transaction{}).Where("account_id = ? AND asset_id = ?", acct.ID, assetID).Count(&ledgerRows).Error; err != nil {
		t.Fatal(err)
	}
	if ledgerRows != 1 {
		t.Fatalf("repeat sync ledger rows = %d, want 1", ledgerRows)
	}
	again, err := detail.OwnerDetail(ctx, uid, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Balance.Equal(owner.Balance) || !strings.Contains(again.VestingReason, "Vesting") && again.VestingReason == "" {
		t.Errorf("repeat account = %s / %s", again.Balance, again.VestingReason)
	}
}
