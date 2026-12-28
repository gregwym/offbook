package service_test

import (
	"encoding/json"
	"fmt"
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
	day := time.Date(2026, 5, 8, 0, 0, 0, 0, time.UTC)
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
	held, err := service.ReviewProviderActivity(b.t.Context(), b.g, &rec, security, money, nil)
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
		b.deliver("a", "2", "-45.01")
		file := mustExtract(t, tradeFileHead+buy)
		preview := importAutoLinkFile(t, b.svc, b.uid, b.aid, "fee.csv", "fee", file, false, service.ImportReview{})
		row := preview.Rows[0]
		if row.Status != service.ImportReviewRow || len(row.Candidates) != 1 || row.Candidates[0].Cash == nil || row.Candidates[0].Cash.String() != "-45.01" {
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
		if got := b.deliver("a", "2", "-45.01"); got != model.SourceReview {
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
		if got := b.deliver("a", "2", "-45.01"); got != model.SourceLinked {
			t.Fatalf("outcome %q after the choice, want linked", got)
		}
		b.legs(2)
	})
}
