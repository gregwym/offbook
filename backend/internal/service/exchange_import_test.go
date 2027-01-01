package service_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

// A bank and a file can differ by the fee of a trade. Where both list as many
// trades of the same units, day and direction, each trade has its entry, and the
// entry keeps its cash.
func TestAutoLinkTrades_Fees(t *testing.T) {
	line := func(cash string) string { return "2026-05-08,Buy Synthetic Index,buy,SIM,equity,2," + cash + "\n" }
	for name, c := range map[string]struct {
		bank, file             []string
		duplicate, fresh, asks int
	}{
		"the fee":                            {[]string{"-45"}, []string{"-45.50"}, 1, 0, 0},
		"the fee on the other side":          {[]string{"-45.50"}, []string{"-45"}, 1, 0, 0},
		"two trades, each with a fee":        {[]string{"-60", "-45"}, []string{"-45.50", "-60.60"}, 2, 0, 0},
		"two prices of which one is missing": {[]string{"-45"}, []string{"-45.50", "-46"}, 0, 0, 2},
		"two prices that the bank has both":  {[]string{"-45", "-45.50"}, []string{"-45.40"}, 0, 0, 1},
		"more than a fee":                    {[]string{"-45"}, []string{"-48"}, 0, 0, 1},
		"one trade is equal":                 {[]string{"-45"}, []string{"-45", "-45.50"}, 1, 1, 0},
	} {
		t.Run(name, func(t *testing.T) {
			b := newTradeBook(t)
			for i, cash := range c.bank {
				b.deliver(fmt.Sprint(i), "2", cash)
			}
			var rows strings.Builder
			for _, cash := range c.file {
				rows.WriteString(line(cash))
			}
			file := mustExtract(t, tradeFileHead+rows.String())
			preview := importAutoLinkFile(t, b.svc, b.uid, b.aid, "fees.csv", "fees", file, false, service.ImportReview{})
			asks := 0
			for _, r := range preview.Rows {
				if r.Status == service.ImportReviewRow {
					asks++
				}
			}
			if preview.DuplicateCount != c.duplicate || preview.NewCount != c.fresh || asks != c.asks {
				t.Fatalf("duplicate=%d new=%d asks=%d, want %d/%d/%d: %+v", preview.DuplicateCount, preview.NewCount, asks, c.duplicate, c.fresh, c.asks, preview.Rows)
			}
			if c.asks == 0 && c.fresh == 0 {
				_, saved := previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "fees.csv", file, service.ImportReview{})
				if saved.InsertedCount != 0 {
					t.Fatalf("inserted %d", saved.InsertedCount)
				}
				b.legs(int64(2 * len(c.bank)))
			}
		})
	}
}

// The history of an exchange, next to what the connection already gave: known
// entries are found once and nothing held today changes, because older lines come
// out of the opening.
func TestImport_ExchangeHistoryMeetsTheConnection(t *testing.T) {
	b := newTradeBook(t)
	b.deliver("convert", "2", "-45")
	observed := model.AccountBalanceObservation{UserID: b.uid, AccountID: b.aid, AssetID: b.sim, ObservedQuantity: decimal.NewFromInt(12), AsOf: tradeDay.AddDate(0, 0, 3), Source: "plaid"}
	if err := b.g.Create(&observed).Error; err != nil {
		t.Fatal(err)
	}
	name := "Opening balance"
	opening := model.Transaction{UserID: b.uid, AccountID: b.aid, AssetID: b.sim, Kind: model.KindOpeningBalance, Amount: decimal.NewFromInt(10), Description: &name, TransactionDate: tradeDay, Source: "system", CausedByObservationID: &observed.ID}
	if err := b.g.Create(&opening).Error; err != nil {
		t.Fatal(err)
	}
	const rows = "a5,2026-05-09 08:00:00 UTC,Reward,SIM,equity,0.25,USD,$22.50,$5.63,$5.63,$0.00,\n" +
		"a4,2026-05-08 08:00:00 UTC,Buy,SIM,equity,2,USD,$22.50,$45.00,$45.50,$0.50,Bought 2 SIM\n" +
		"a3,2026-04-03 08:00:00 UTC,Sell,SIM,equity,-1,USD,$20.00,$20.00,$19.80,$0.20,Sold 1 SIM\n" +
		"a2,2026-04-02 08:00:00 UTC,Reward,SIM,equity,0.5,USD,$20.00,$10.00,$10.00,$0.00,\n" +
		"a1,2026-04-01 08:00:00 UTC,Buy,SIM,equity,4,USD,$20.00,$80.00,$80.80,$0.80,Bought 4 SIM\n"
	file := mustExtract(t, "ID,Date,Activity,Asset,Asset Kind,Quantity,Currency,Price,Subtotal,Amount,Fees,Description\n"+rows)
	preview := importAutoLinkFile(t, b.svc, b.uid, b.aid, "exchange.csv", "exchange", file, false, service.ImportReview{})
	if preview.ErrorCount != 0 || preview.DuplicateCount != 1 || preview.NewCount != 4 {
		t.Fatalf("errors=%d duplicate=%d new=%d: %+v", preview.ErrorCount, preview.DuplicateCount, preview.NewCount, preview.Rows)
	}
	for _, m := range preview.Moved {
		if m.Symbol != "" {
			t.Errorf("%s goes from %s to %s, want it unchanged", m.Symbol, m.Before, m.After)
		}
	}
	previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "exchange.csv", file, service.ImportReview{})
	var held decimal.Decimal
	if err := b.g.Raw("SELECT SUM(amount) FROM transactions WHERE account_id = ? AND asset_id = ? AND deleted_at IS NULL", b.aid, b.sim).Scan(&held).Error; err != nil {
		t.Fatal(err)
	}
	if !held.Equal(decimal.NewFromInt(12)) {
		t.Errorf("held = %s, want the 12 that the connection reports", held)
	}
}

// A connection can label a coin as a currency. Its entries stay on that asset,
// so the lines of a file find them and ask for no asset type.
func TestImport_CoinThatTheConnectionLabelsAsMoney(t *testing.T) {
	b := newTradeBook(t)
	symbol := "QCOIN"
	coin := model.Asset{Symbol: symbol, Kind: model.AssetKindFiat, DisplayName: &symbol, Precision: 8}
	if err := b.g.Where("symbol = ? AND kind = ?", symbol, coin.Kind).FirstOrCreate(&coin).Error; err != nil {
		t.Fatal(err)
	}
	b.sim = coin.ID
	b.deliver("a", "2", "-45")
	for _, kind := range []string{"", "crypto"} {
		file := mustExtract(t, tradeFileHead+"2026-05-08,Buy a coin,buy,QCOIN,"+kind+",2,-45.50\n2026-05-07,Buy a coin,buy,QCOIN,"+kind+",1,-20\n")
		preview := importAutoLinkFile(t, b.svc, b.uid, b.aid, "coin.csv", "coin"+kind, file, false, service.ImportReview{})
		if preview.DuplicateCount != 1 || preview.NewCount != 1 || preview.ErrorCount != 0 || len(preview.AssetTypes) != 0 {
			t.Errorf("kind %q: %+v", kind, preview)
		}
	}
}
