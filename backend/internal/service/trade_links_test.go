package service_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/service"
)

const tradeFileHead = "Date,Description,Activity,Asset,Asset Kind,Quantity,Amount\n"

var tradeDay = time.Date(2026, 5, 8, 0, 0, 0, 0, time.UTC)

type tradeBook struct {
	t        *testing.T
	svc      *service.TransactionService
	g        *gorm.DB
	uid, aid int64
	usd, sim int64
}

func newTradeBook(t *testing.T) tradeBook {
	t.Helper()
	svc, uid, _, g := newAutoLinkSvc(t)
	assets := repository.NewAssetRepository(g)
	usd, err := assets.GetBySymbolKind(t.Context(), "USD", model.AssetKindFiat)
	if err != nil {
		t.Fatal(err)
	}
	sim, err := assets.EnsureBySymbolKind(t.Context(), "SIM", model.AssetKindEquity, "Synthetic Index")
	if err != nil {
		t.Fatal(err)
	}
	a := model.Account{UserID: uid, Name: "Synthetic Brokerage", InstitutionSlug: "manual", AccountType: "investment", Currency: "USD", PrimaryQuoteAssetID: usd.ID}
	if err := g.Create(&a).Error; err != nil {
		t.Fatal(err)
	}
	return tradeBook{t, svc, g, uid, a.ID, usd.ID, sim.ID}
}

// deliver sends one bank trade, and says how it was filed.
func (b tradeBook) deliver(key, units, cash string) string {
	b.t.Helper()
	day := tradeDay
	item := model.PlaidItem{UserID: b.uid, PlaidItemID: fmt.Sprintf("trades-%d", b.aid), AccessTokenEnc: []byte("x"), Status: "active", LastSyncStatus: "ok"}
	if err := b.g.Where("plaid_item_id = ?", item.PlaidItemID).FirstOrCreate(&item).Error; err != nil {
		b.t.Fatal(err)
	}
	name := "BOT SIM"
	leg := func(asset int64, amount string) *model.Transaction {
		return &model.Transaction{UserID: b.uid, AccountID: b.aid, AssetID: asset, Kind: model.KindTradeLeg, Amount: decimal.RequireFromString(amount), Description: &name, TransactionDate: day, Source: model.SourcePlaid}
	}
	security, money := leg(b.sim, units), leg(b.usd, cash)
	now := time.Now().UTC()
	rec := model.SourceRecord{UserID: b.uid, AccountID: &b.aid, PlaidItemID: &item.ID, Source: model.SourcePlaid, SourceKey: key, Digest: units + cash,
		Product: "investment", Event: "added", BookedDate: day.Format(time.DateOnly), FirstSeenAt: now, LastSeenAt: now}
	held, err := service.ReviewProviderActivity(b.t.Context(), b.g, &rec, security, money, nil, false)
	if err != nil {
		b.t.Fatal(err)
	}
	if held == nil {
		if err := repository.NewTransactionRepository(b.g).CreateTradePair(b.t.Context(), security, money); err != nil {
			b.t.Fatal(err)
		}
		rec.Current, rec.Outcome, rec.TransactionID, rec.CashTransactionID = true, model.SourceBooked, &security.ID, &money.ID
		rec.AssetID, rec.Amount = b.sim, security.Amount
	}
	original, err := json.Marshal(held)
	if err != nil {
		b.t.Fatal(err)
	}
	if err := sources.New(b.g).Save(b.t.Context(), &rec, sources.Saved{Original: string(original)}); err != nil {
		b.t.Fatal(err)
	}
	return rec.Outcome
}

func (b tradeBook) legs(want int64) {
	b.t.Helper()
	var n int64
	if err := b.g.Model(&model.Transaction{}).Where("account_id=? AND kind=?", b.aid, model.KindTradeLeg).Count(&n).Error; err != nil {
		b.t.Fatal(err)
	}
	if n != want {
		b.t.Fatalf("trade legs = %d, want %d", n, want)
	}
}

// One trade that a bank and a file both list counts once, in either order. The
// day, units and cash have to be the same.
func TestAutoLinkTrades(t *testing.T) {
	const buy = "2026-05-08,Buy Synthetic Index,buy,SIM,equity,2,-45\n"

	t.Run("bank first", func(t *testing.T) {
		b := newTradeBook(t)
		b.deliver("a", "2", "-45")
		file := mustExtract(t, tradeFileHead+buy)
		preview, committed := previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "one.csv", file, service.ImportReview{})
		if preview.DuplicateCount != 1 || preview.Rows[0].Match == 0 || len(preview.Moved) != 0 || committed.InsertedCount != 0 {
			t.Fatalf("preview %+v moved %+v inserted %d", preview.Rows, preview.Moved, committed.InsertedCount)
		}
		b.legs(2)
	})

	t.Run("two equal trades and one bank entry", func(t *testing.T) {
		b := newTradeBook(t)
		b.deliver("a", "2", "-45")
		preview, _ := previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "two.csv", mustExtract(t, tradeFileHead+buy+buy), service.ImportReview{})
		if preview.DuplicateCount != 1 || preview.NewCount != 1 {
			t.Fatalf("duplicate=%d new=%d, want 1/1", preview.DuplicateCount, preview.NewCount)
		}
		if len(preview.Moved) != 2 || preview.Moved[0].Symbol != "SIM" || preview.Moved[0].After.String() != "4" || preview.Moved[1].Symbol != "" || preview.Moved[1].After.String() != "-90" {
			t.Fatalf("moved %+v", preview.Moved)
		}
		b.legs(4)
		again := importAutoLinkFile(t, b.svc, b.uid, b.aid, "two.csv", "two.csv-synthetic", mustExtract(t, tradeFileHead+buy+buy), false, service.ImportReview{})
		if again.NewCount != 0 || again.DuplicateCount != 2 {
			t.Fatalf("again new=%d duplicate=%d, want 0/2", again.NewCount, again.DuplicateCount)
		}
	})

	t.Run("different cash asks, and the owner can say it is the same", func(t *testing.T) {
		b := newTradeBook(t)
		b.deliver("a", "2", "-48")
		file := mustExtract(t, tradeFileHead+buy)
		preview := importAutoLinkFile(t, b.svc, b.uid, b.aid, "fee.csv", "fee", file, false, service.ImportReview{})
		row := preview.Rows[0]
		if row.Status != service.ImportReviewRow || len(row.Candidates) != 1 || row.Candidates[0].Cash == nil || row.Candidates[0].Cash.String() != "-48" {
			t.Fatalf("row %+v", row)
		}
		review := service.ImportReview{Matches: map[int]int64{row.Line: row.Candidates[0].ID}}
		_, committed := previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "fee.csv", file, review)
		if committed.InsertedCount != 0 || committed.DuplicateCount != 1 {
			t.Fatalf("inserted=%d duplicate=%d", committed.InsertedCount, committed.DuplicateCount)
		}
		b.legs(2)
	})

	t.Run("file first", func(t *testing.T) {
		b := newTradeBook(t)
		previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "one.csv", mustExtract(t, tradeFileHead+buy), service.ImportReview{})
		for _, step := range []struct{ key, cash, want string }{
			{"a", "-45", model.SourceLinked},
			{"a", "-45", model.SourceLinked},    // the same record again
			{"b", "-45", model.SourceBooked},    // a second trade
			{"c", "-45.01", model.SourceBooked}, // the file's entry is taken
		} {
			if got := b.deliver(step.key, "2", step.cash); got != step.want {
				t.Fatalf("%+v: outcome %q", step, got)
			}
		}
		b.legs(6)
	})

	t.Run("file first with different cash waits", func(t *testing.T) {
		b := newTradeBook(t)
		previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "one.csv", mustExtract(t, tradeFileHead+buy), service.ImportReview{})
		if got := b.deliver("a", "2", "-48"); got != model.SourceReview {
			t.Fatalf("outcome %q, want review", got)
		}
		b.legs(2)
		evidence, err := b.svc.Evidence(t.Context(), b.uid, b.aid)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range evidence {
			if e.Outcome != model.SourceReview {
				continue
			}
			if len(e.Candidates) != 1 || e.Candidates[0].Cash == nil || e.Candidates[0].Cash.String() != "-45" {
				t.Fatalf("candidates %+v", e.Candidates)
			}
			if err := b.svc.ChooseEvidence(t.Context(), b.uid, b.aid, service.EvidenceChoice{ID: e.ID, Match: e.Candidates[0].ID, Version: e.Version}); err != nil {
				t.Fatal(err)
			}
		}
		if got := b.deliver("a", "2", "-48"); got != model.SourceLinked {
			t.Fatalf("outcome %q after the choice, want linked", got)
		}
		b.legs(2)
	})

	t.Run("file first with a fee", func(t *testing.T) {
		b := newTradeBook(t)
		previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "one.csv", mustExtract(t, tradeFileHead+buy), service.ImportReview{})
		for range 2 { // and the same record again
			if got := b.deliver("a", "2", "-45.50"); got != model.SourceLinked {
				t.Fatalf("outcome %q, want linked", got)
			}
		}
		b.legs(2)
	})
}

// A file can round what the bank reports in full, and list as one trade what
// the bank reports in parts, or the other way round.
func TestTradeTotalsOfAFile(t *testing.T) {
	line := func(units, cash string) string {
		activity := "buy"
		if strings.HasPrefix(units, "-") {
			activity = "sell"
		}
		return fmt.Sprintf("2026-05-08,Synthetic Index,%s,SIM,equity,%s,%s\n", activity, units, cash)
	}
	for _, c := range []struct {
		name  string
		bank  [][2]string
		file  string
		moved string
		legs  int64
	}{
		{"rounded cash", [][2]string{{"3.127", "-41.98654"}}, line("3.127", "-41.99"), "", 2},
		{"one line for two bank trades", [][2]string{{"7.25", "-290.004"}, {"3.5", "-140.001"}}, line("10.75", "-430.01"), "", 4},
		{"two lines for one bank trade", [][2]string{{"10.75", "-430"}}, line("7.25", "-290") + line("3.5", "-140"), "", 2},
		{"one line for three bank trades of whole units", [][2]string{{"4", "-88"}, {"9", "-198"}, {"6", "-132"}}, line("19", "-418"), "", 6},
		{"one line for two bank sales", [][2]string{{"-8", "264"}, {"-17", "561"}}, line("-25", "825"), "", 4},
		{"three lines for one bank sale", [][2]string{{"-16.8", "151.2"}}, line("-2.4", "21.6") + line("-5.1", "45.9") + line("-9.3", "83.7"), "", 2},
		{"a purchase and a sale do not add up to a line", [][2]string{{"30", "-660"}, {"-11", "242"}}, line("19", "-418"), "38", 6},
		{"next to a trade of its own", [][2]string{{"7.25", "-290"}, {"3.5", "-140"}}, line("10.75", "-430") + line("2", "-82"), "12.75", 6},
		{"two trades of the same day and units", [][2]string{{"2", "-80"}}, line("2", "-80") + line("2", "-80"), "4", 4},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newTradeBook(t)
			for i, trade := range c.bank {
				b.deliver(fmt.Sprint("t", i), trade[0], trade[1])
			}
			file := mustExtract(t, tradeFileHead+c.file)
			preview, _ := previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "parts.csv", file, service.ImportReview{})
			moved := ""
			if len(preview.Moved) > 0 {
				moved = preview.Moved[0].After.String()
			}
			if moved != c.moved || preview.ErrorCount != 0 {
				t.Fatalf("moved to %q, want %q: %+v", moved, c.moved, preview.Rows)
			}
			b.legs(c.legs)
			again := importAutoLinkFile(t, b.svc, b.uid, b.aid, "parts.csv", "parts.csv-synthetic", file, false, service.ImportReview{})
			if again.NewCount != 0 || again.ErrorCount != 0 || again.DuplicateCount != len(again.Rows) {
				t.Fatalf("again %+v", again.Rows)
			}
			// The bank says the same again.
			for i, trade := range c.bank {
				if got := b.deliver(fmt.Sprint("t", i), trade[0], trade[1]); got == model.SourceReview {
					t.Fatalf("trade %d waits", i)
				}
			}
		})
	}

	t.Run("the bank has a part of an order", func(t *testing.T) {
		b := newTradeBook(t)
		b.deliver("whole", "4", "-40.4")
		b.deliver("part", "3", "-30.303")
		file := mustExtract(t, tradeFileHead+line("4", "-40.40")+line("10", "-101.01"))
		preview, committed := previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "parts.csv", file, service.ImportReview{})
		row := preview.Rows[1]
		if row.Status != service.ImportNew || row.Listed == nil || row.Listed.String() != "10" || row.Amount.String() != "7" || row.Cash.String() != "-70.707" ||
			preview.Moved[0].After.String() != "14" || preview.Moved[1].After.String() != "-141.41" || committed.InsertedCount != 2 {
			t.Fatalf("row %+v moved %+v inserted %d", row, preview.Moved, committed.InsertedCount)
		}
		b.legs(6)
		again := importAutoLinkFile(t, b.svc, b.uid, b.aid, "parts.csv", "parts.csv-synthetic", file, false, service.ImportReview{})
		if again.NewCount != 0 || again.DuplicateCount != 2 {
			t.Fatalf("again %+v", again.Rows)
		}
		// Another file with the same trades finds all parts of the order.
		other := importAutoLinkFile(t, b.svc, b.uid, b.aid, "other.csv", "other", file, false, service.ImportReview{})
		if other.NewCount != 0 || other.DuplicateCount != 2 {
			t.Fatalf("other %+v", other.Rows)
		}
		// The bank sends the rest later.
		if got := b.deliver("rest", "7", "-70.707"); got != model.SourceLinked {
			t.Fatalf("the rest is %s", got)
		}
		b.legs(6)
	})
	t.Run("undo takes back only what the import added", func(t *testing.T) {
		b := newTradeBook(t)
		b.deliver("part", "3", "-30.303")
		_, r := previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "parts.csv", mustExtract(t, tradeFileHead+line("10", "-101.01")), service.ImportReview{})
		b.legs(4)
		live, err := repository.NewTransactionRepository(b.g).CountLiveByImportJobs(t.Context(), b.uid, []int64{*r.JobID})
		if err != nil || live[*r.JobID] != 2 {
			t.Fatalf("live %v: %v", live, err)
		}
		undone, err := b.svc.UndoImport(t.Context(), b.uid, *r.JobID)
		if err != nil || undone.RowsUndone != 2 {
			t.Fatalf("undone %+v: %v", undone, err)
		}
		b.legs(2)
	})

	fee := line("10.75", "-435")
	t.Run("a fee asks once, and the owner can say it is the same", func(t *testing.T) {
		b := newTradeBook(t)
		b.deliver("a", "7.25", "-290")
		b.deliver("b", "3.5", "-140")
		file := mustExtract(t, tradeFileHead+fee)
		preview := importAutoLinkFile(t, b.svc, b.uid, b.aid, "fee.csv", "fee", file, false, service.ImportReview{})
		row := preview.Rows[0]
		if row.Status != service.ImportReviewRow || len(row.Candidates) != 1 || len(row.Candidates[0].Entries) != 2 || row.Candidates[0].Cash.String() != "-430" {
			t.Fatalf("row %+v", row)
		}
		_, committed := previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "fee.csv", file, service.ImportReview{Matches: map[int]int64{row.Line: row.Candidates[0].ID}})
		if committed.InsertedCount != 0 || committed.DuplicateCount != 1 {
			t.Fatalf("inserted=%d duplicate=%d", committed.InsertedCount, committed.DuplicateCount)
		}
		b.legs(4)
	})
	t.Run("or that it is another trade", func(t *testing.T) {
		b := newTradeBook(t)
		b.deliver("a", "7.25", "-290")
		b.deliver("b", "3.5", "-140")
		file := mustExtract(t, tradeFileHead+fee)
		_, committed := previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "fee.csv", file, service.ImportReview{Matches: map[int]int64{2: -1}})
		if committed.InsertedCount != 2 {
			t.Fatalf("inserted=%d", committed.InsertedCount)
		}
		b.legs(6)
	})
	for _, same := range []bool{true, false} {
		t.Run(fmt.Sprintf("or decide after the import, same=%v", same), func(t *testing.T) {
			b := newTradeBook(t)
			b.deliver("a", "10.75", "-435")
			file := mustExtract(t, tradeFileHead+line("7.25", "-290")+line("3.5", "-140"))
			_, committed := previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "fee.csv", file, service.ImportReview{Matches: map[int]int64{2: 0, 3: 0}})
			if committed.InsertedCount != 0 {
				t.Fatalf("inserted=%d", committed.InsertedCount)
			}
			waiting := func() (out []service.ActivityEvidence) {
				evidence, err := b.svc.Evidence(t.Context(), b.uid, b.aid)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range evidence {
					if e.Outcome == model.SourceReview {
						out = append(out, e)
					}
				}
				return out
			}
			open := waiting()
			if len(open) != 2 || len(open[0].Candidates) != 1 || open[0].Candidates[0].Total.String() != "10.75" {
				t.Fatalf("waiting %+v", open)
			}
			match, legs := open[0].Candidates[0].ID, int64(2)
			if !same {
				match, legs = -1, 6
			}
			if err := b.svc.ChooseEvidence(t.Context(), b.uid, b.aid, service.EvidenceChoice{ID: open[0].ID, Match: match, Version: open[0].Version}); err != nil {
				t.Fatal(err)
			}
			if left := waiting(); len(left) != 0 {
				t.Fatalf("one answer decides for both lines, %d wait", len(left))
			}
			b.legs(legs)
		})
	}
}
