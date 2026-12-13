package household_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/mcpserver/mcpservertest"
	"github.com/gregwym/offbook/backend/internal/model"
)

func TestMCPUnified_CorrectionPreview(t *testing.T) {
	_, db := newAggregator(t)
	owner := seedUser(t, db, "correction")
	first := seedAccount(t, db, owner, "first")
	second := seedAccount(t, db, owner, "second")
	foreign := seedAccount(t, db, seedUser(t, db, "foreign"), "unavailable")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	asset := model.Asset{Symbol: fmt.Sprintf("UNIT%d", owner), Kind: model.AssetKindCrypto, QuoteCurrencyAssetID: &first.PrimaryQuoteAssetID}
	must(db.Create(&asset).Error)
	t.Cleanup(func() { db.Delete(&asset) })
	day := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	row := func(a *model.Account, id int64, kind, amount string, pending bool) int64 {
		t.Helper()
		source := "system"
		if kind == model.KindFlow {
			source = "manual"
		}
		note := "private-text"
		entry := model.Transaction{UserID: a.UserID, AccountID: a.ID, AssetID: id, TransactionDate: day,
			Amount: decimal.RequireFromString(amount), Kind: kind, Source: source, Pending: pending, Notes: &note}
		must(db.Create(&entry).Error)
		t.Cleanup(func() { db.Unscoped().Delete(&entry) })
		return entry.ID
	}
	usd := first.PrimaryQuoteAssetID
	opening := row(first, asset.ID, model.KindOpeningBalance, "100", false)
	debit := row(first, asset.ID, model.KindFlow, "-11.250000000000000001", false)
	pending := row(first, asset.ID, model.KindFlow, "3", true)
	adjustment := row(first, asset.ID, model.KindAdjustment, "5", false)
	cash := row(second, usd, model.KindAdjustment, "-2", false)
	other := row(foreign, usd, model.KindAdjustment, "7", false)
	observed := &model.AccountBalanceObservation{UserID: owner, AccountID: second.ID, AssetID: usd, ObservedQuantity: decimal.Zero, AsOf: day, Source: "plaid"}
	must(db.Create(observed).Error)
	t.Cleanup(func() { db.Delete(observed) })
	cs := openReadOnlyKey(t, db, owner, model.MCPUnified)
	type selection struct {
		Action string `json:"action"`
		ID     int64  `json:"transaction_id"`
	}
	read := func(bad bool, items ...selection) string {
		t.Helper()
		out, err := cs.CallTool(t.Context(), mcpservertest.Action("read_correction_preview", map[string]any{"items": items}))
		if err != nil || out.IsError != bad {
			t.Fatalf("unexpected preview %v %v", out, err)
		}
		raw, err := json.Marshal(out)
		must(err)
		if strings.Contains(string(raw), "private-") || strings.Contains(string(raw), foreign.Name) {
			t.Fatal("private data in preview")
		}
		body, err := json.Marshal(out.StructuredContent)
		must(err)
		return string(body)
	}
	offset := selection{"offset", debit}
	remove := selection{"withdraw_adjustment", adjustment}
	bank := selection{"withdraw_adjustment", cash}
	preview := func() string { return read(false, offset, remove, bank) }
	expect := func(body string, values ...string) {
		t.Helper()
		for _, value := range values {
			if !strings.Contains(body, value) {
				t.Fatalf("missing %s in %s", value, body)
			}
		}
	}
	p := preview()
	expect(p, `"delta":"11.250000000000000001"`, `"posted_before":"93.749999999999999999"`, `"posted_after":"100"`,
		`"including_pending_before":"96.749999999999999999"`, `"including_pending_after":"103"`,
		`"reported_quantity":null`, `"reported_quantity":"0"`, `"net_worth_delta":null`, `"net_worth_delta":"2"`, `"digest":"`)
	digest := func(body string) string {
		var result struct{ Data struct{ Digest string } }
		must(json.Unmarshal([]byte(body), &result))
		if len(result.Data.Digest) != 64 {
			t.Fatal("missing preview digest")
		}
		return result.Data.Digest
	}
	if digest(p) != digest(preview()) {
		t.Fatal("unstable preview")
	}
	price := &model.Price{AssetID: asset.ID, QuoteAssetID: usd, Price: decimal.NewFromInt(2), Source: "manual", AsOf: time.Now().UTC().Add(-time.Minute)}
	must(db.Create(price).Error)
	t.Cleanup(func() { db.Delete(price) })
	priced := preview()
	expect(priced, `"net_worth_delta":"12.500000000000000002"`)
	if digest(p) == digest(priced) {
		t.Fatal("price change ignored")
	}
	for _, bad := range []selection{offset, {"offset", pending}, {"withdraw_adjustment", opening}, {"withdraw_adjustment", other}, {"offset", adjustment}, {"arbitrary", cash}} {
		read(true, offset, bad)
	}
	read(true, []selection{}...)
	must(db.Model(&model.Transaction{}).Where("id=?", debit).Update("amount", "-10").Error)
	if digest(preview()) == digest(priced) {
		t.Fatal("edited original ignored")
	}
	var n int64
	must(db.Model(&model.Transaction{}).Where("user_id=?", owner).Count(&n).Error)
	if n != 5 {
		t.Fatal("preview changed the ledger")
	}
	must(db.Table("correction_receipts").Where("user_id=?", owner).Count(&n).Error)
	if n != 0 {
		t.Fatal("preview created a receipt")
	}
	changes := fmt.Sprintf(`[{"action":"offset","original_id":%d}]`, debit)
	must(db.Exec(`INSERT INTO correction_receipts(user_id,operation_hash,request_digest,changes)
 VALUES(?,decode(repeat('00',32),'hex'),decode(repeat('00',32),'hex'),?::jsonb)`, owner, changes).Error)
	read(true, offset)
	read(false, remove)
}
