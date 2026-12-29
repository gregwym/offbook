package plaid_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// A file is imported before the bank reports the same day in other parts. What
// the file has already does not count again.
func TestBankTradesThatAddUpToAFile(t *testing.T) {
	type part struct{ units, cash string }
	for _, c := range []struct {
		name       string
		file, bank []part
		waits      int
		legs       int64
	}{
		{"parts of one line", []part{{"10.75", "430.01"}}, []part{{"7.25", "290.004"}, {"3.5", "140.001"}}, 0, 2},
		{"one trade of two lines", []part{{"7.25", "290"}, {"3.5", "140"}}, []part{{"10.75", "430"}}, 0, 4},
		{"parts and a trade the file has not", []part{{"10.75", "430"}}, []part{{"14", "560"}}, 0, 4},
		{"three whole parts of one line", []part{{"19", "760"}}, []part{{"4", "160"}, {"9", "360"}, {"6", "240"}}, 0, 2},
		{"three parts of one sale", []part{{"-16.8", "-672"}}, []part{{"-2.4", "-96"}, {"-5.1", "-204"}, {"-9.3", "-372"}}, 0, 2},
		{"rounded cash", []part{{"3.127", "41.99"}}, []part{{"3.127", "41.98654"}}, 0, 2},
		{"parts with a fee wait", []part{{"10.75", "435"}}, []part{{"7.25", "290"}, {"3.5", "140"}}, 2, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newRedrawBook(t, 100)
			var before int64
			trades := func() (n int64) {
				if err := b.db.Model(&model.Transaction{}).Where("account_id=? AND kind=?", b.account.ID, model.KindTradeLeg).Count(&n).Error; err != nil {
					t.Fatal(err)
				}
				return n
			}
			before = trades()
			day := may2026(5, 8)
			var rows []ingestion.ParsedRow
			for i, p := range c.file {
				row := purchase(i+2, day, 0, 0)
				paid := decimal.RequireFromString(p.cash).Neg()
				row.Amount, row.Cash = decimal.RequireFromString(p.units), &paid
				if row.Amount.IsNegative() {
					row.Activity = "sell"
				}
				rows = append(rows, row)
			}
			b.bring("parts", service.ImportReview{}, rows...)
			reported := slices.Clone(b.f.transactions)
			for i, p := range c.bank {
				kind := "buy"
				if strings.HasPrefix(p.units, "-") {
					kind = "sell"
				}
				reported = append(reported, map[string]any{"investment_transaction_id": fmt.Sprint("p", i), "account_id": "sharetotal-account", "security_id": "st-stock", "date": day.Format(time.DateOnly), "name": "Trade",
					"type": kind, "subtype": kind, "quantity": decimal.RequireFromString(p.units).InexactFloat64(), "amount": decimal.RequireFromString(p.cash).InexactFloat64(), "price": 40, "fees": 0, "iso_currency_code": "USD"})
			}
			b.f.setTransactions(reported...)
			for range 2 { // a later poll says the same
				if err := b.f.sync(b.now); err != nil {
					t.Fatal(err)
				}
				if got := trades() - before; got != c.legs {
					t.Fatalf("%d trade entries, want %d", got, c.legs)
				}
			}
			evidence, err := b.svc.Evidence(t.Context(), b.uid, b.account.ID)
			if err != nil {
				t.Fatal(err)
			}
			evidence = slices.DeleteFunc(evidence, func(e service.ActivityEvidence) bool { return e.Outcome != model.SourceReview })
			if len(evidence) != c.waits {
				t.Fatalf("%d wait, want %d", len(evidence), c.waits)
			}
			if c.waits == 0 {
				return
			}
			// One answer is enough for all parts.
			e := evidence[0]
			if len(e.Candidates) != 1 {
				t.Fatalf("candidates %+v", e.Candidates)
			}
			if err := b.svc.ChooseEvidence(t.Context(), b.uid, b.account.ID, service.EvidenceChoice{ID: e.ID, Match: e.Candidates[0].ID, Version: e.Version}); err != nil {
				t.Fatal(err)
			}
			if err := b.f.sync(b.now); err != nil {
				t.Fatal(err)
			}
			if got := trades() - before; got != c.legs {
				t.Fatalf("%d trade entries after the answer, want %d", got, c.legs)
			}
			evidence, err = b.svc.Evidence(t.Context(), b.uid, b.account.ID)
			if err != nil {
				t.Fatal(err)
			}
			if slices.ContainsFunc(evidence, func(e service.ActivityEvidence) bool { return e.Outcome == model.SourceReview }) {
				t.Fatal("a part still waits")
			}
		})
	}
}
