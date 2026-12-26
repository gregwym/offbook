package plaid_test

import (
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// The statement is imported first, and the bank reports the same shares later
// in its own way. Neither a repeated poll nor an undone import counts them
// twice or loses them.
func TestSyncItem_ShareTotalsOfAnImportedStatement(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	type report struct {
		id     string
		day    string
		shares int
	}
	for _, tc := range []struct {
		name  string
		lines []int64
		bank  []report
		// linked counts the bank records that match, review those that wait.
		linked, review, booked int
		// moved is what all entries but the opening add up to.
		moved int64
		// undone is what is left of them after the import is undone.
		undone int64
		later  []report
		// again is what they add up to after importing once more without a
		// printed opening, if not moved. Lines on the day of the bank's own
		// first entry wait for the owner.
		again int64
	}{
		{"one total", []int64{10, 6, 4}, []report{{"t1", "2026-03-10", 20}}, 1, 0, 0, 20, 20, nil, 0},
		{"net of withheld shares", []int64{10, 6, -5}, []report{{"t1", "2026-03-10", 11}}, 1, 0, 0, 11, 11, nil, 0},
		{"arrivals only", []int64{10, 6, -5}, []report{{"t1", "2026-03-10", 16}}, 1, 0, 0, 11, 16, nil, 0},
		{"several for one line", []int64{20}, []report{{"t1", "2026-03-10", 12}, {"t2", "2026-03-10", 8}}, 2, 0, 0, 20, 20, nil, 0},
		{"posted a day later", []int64{10, 6, 4}, []report{{"t1", "2026-03-11", 20}}, 1, 0, 0, 20, 20, nil, 0},
		{"two reports could fit", []int64{10, 6, 4}, []report{{"t1", "2026-03-09", 20}, {"t2", "2026-03-11", 20}}, 0, 2, 0, 20, 0, nil, 0},
		{"another total", []int64{10, 6, 4}, []report{{"t1", "2026-03-10", 19}}, 0, 0, 1, 39, 19, nil, 19},
		{"a total and one more", []int64{10, 6, 4}, []report{{"t1", "2026-03-10", 20}, {"t2", "2026-04-10", 4}}, 1, 0, 1, 24, 24, nil, 0},
		{"a total and one like a line at once", []int64{10, 6, 4}, []report{{"t1", "2026-03-10", 20}, {"t2", "2026-03-10", 4}}, 1, 0, 1, 24, 24, nil, 0},
		{"one like a line, then the total", []int64{10, 6, 4}, []report{{"t2", "2026-03-10", 4}}, 1, 0, 1, 24, 24, []report{{"t1", "2026-03-10", 20}}, 0},
		{"a line in several and one more line", []int64{20, 8}, []report{{"t1", "2026-03-10", 12}, {"t2", "2026-03-10", 8}}, 2, 0, 0, 28, 20, nil, 0},
		{"one more like a line, later", []int64{10, 6, 4}, []report{{"t1", "2026-03-10", 20}}, 1, 0, 1, 24, 24, []report{{"t2", "2026-03-10", 4}}, 0},
	} {
		for _, proven := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, opening printed %t", tc.name, proven), func(t *testing.T) {
				b := newShareBook(t, now)
				ctx, db, f, acct, stock := t.Context(), b.db, b.f, b.account, b.stock
				load := func() int64 { return b.load(tc.lines, proven) }
				check := func(when string, moved, held int64) {
					t.Helper()
					var entries decimal.Decimal
					if err := db.Raw(`SELECT COALESCE(SUM(amount),0) FROM transactions WHERE account_id=? AND asset_id=? AND kind='flow' AND deleted_at IS NULL`, acct.ID, stock.ID).Scan(&entries).Error; err != nil {
						t.Fatal(err)
					}
					if !entries.Equal(decimal.NewFromInt(moved)) {
						t.Errorf("%s: entries add up to %s, want %d", when, entries, moved)
					}
					fold, err := b.transactions.FoldQuantity(ctx, b.uid, acct.ID, stock.ID)
					if err != nil || !fold.Equal(decimal.NewFromInt(held)) {
						t.Errorf("%s: shares = %s, err %v, want %d", when, fold, err, held)
					}
				}
				records := func(when string) {
					t.Helper()
					got := map[string]int{}
					var rows []model.SourceRecord
					if err := db.Where("account_id = ? AND source = 'plaid' AND current", acct.ID).Find(&rows).Error; err != nil {
						t.Fatal(err)
					}
					for _, r := range rows {
						got[r.Outcome]++
					}
					want := map[string]int{model.SourceLinked: tc.linked, model.SourceReview: tc.review, model.SourceBooked: tc.booked}
					maps.DeleteFunc(want, func(_ string, n int) bool { return n == 0 })
					if !maps.Equal(got, want) {
						t.Errorf("%s: bank records are %v, want %v", when, got, want)
					}
				}

				// A printed opening is a fact, so what only the bank reports later
				// shows as a difference.
				held := int64(100)
				if proven {
					held += tc.moved - sum(tc.lines)
				}
				again := tc.moved
				if !proven && tc.again != 0 {
					again = tc.again
				}
				job := load()
				check("after the import", sum(tc.lines), 100)
				var reported []map[string]any
				for _, polls := range [][]report{tc.bank, tc.later} {
					for _, r := range polls {
						reported = append(reported, b.report(r.id, r.day, r.shares))
					}
					f.setTransactions(reported...)
					if err := f.sync(now); err != nil {
						t.Fatal(err)
					}
				}
				for range 2 {
					check("after the sync", tc.moved, held)
					records("after the sync")
					if err := f.sync(now); err != nil {
						t.Fatal(err)
					}
				}
				for range 2 {
					look, err := b.svc.Reviewing(service.ImportReview{Preview: true}).UndoImport(ctx, b.uid, job)
					if err != nil {
						t.Fatalf("undo: %v", err)
					}
					if _, err := b.svc.Reviewing(service.ImportReview{Version: look.Version}).UndoImport(ctx, b.uid, job); err != nil {
						t.Fatalf("undo: %v", err)
					}
					check("after undo", tc.undone, held)
					if err := f.sync(now); err != nil {
						t.Fatal(err)
					}
					check("after undo and a sync", tc.undone, held)
					job = load()
					check("after importing again", again, held)
					records("after importing again")
				}
			})
		}
	}
}

func sum(shares []int64) (total int64) {
	for _, n := range shares {
		total += n
	}
	return total
}

// shareBook is an account whose bank reports 100 shares of one stock.
type shareBook struct {
	t            *testing.T
	db           *gorm.DB
	uid          int64
	f            *portfolioOpeningFixture
	account      *model.Account
	stock        *model.Asset
	transactions repository.TransactionRepository
	svc          *service.TransactionService
}

func newShareBook(t *testing.T, now time.Time) *shareBook {
	t.Helper()
	db := openPlaidTestDB(t)
	ctx := t.Context()
	uid := seedPlaidTestUser(t, db)
	f := newPortfolioOpeningFixture(t, db, uid, "sharetotal", now,
		[]map[string]any{portfolioSecurity("st-stock", "STKTOTAL", "equity")},
		[]map[string]any{portfolioHolding("sharetotal-account", "st-stock", 100, 10, 1000)})
	t.Cleanup(func() {
		for _, table := range []string{"source_records", "account_balance_observations", "positions", "transactions"} {
			if err := db.Exec("DELETE FROM "+table+" WHERE user_id = ?", uid).Error; err != nil {
				t.Errorf("clean %s: %v", table, err)
			}
		}
	})
	if err := f.sync(now); err != nil {
		t.Fatal(err)
	}
	accounts, assets := repository.NewAccountRepository(db), repository.NewAssetRepository(db)
	acct, err := accounts.FindByPlaidAccountID(ctx, uid, f.accountID)
	if err != nil {
		t.Fatal(err)
	}
	stock, err := assets.GetBySymbolKind(ctx, "STKTOTAL", model.AssetKindEquity)
	if err != nil {
		t.Fatal(err)
	}
	transactions := repository.NewTransactionRepository(db)
	svc := service.NewTransactionService(transactions, accounts, repository.NewCategoryRepository(db)).
		WithJobRepo(repository.NewIngestionJobRepository(db)).WithStatementPositions(db, assets)
	return &shareBook{t, db, uid, f, acct, stock, transactions, svc}
}

// load imports a file with these releases, all of one day.
func (b *shareBook) load(lines []int64, proven bool) int64 {
	t := b.t
	t.Helper()
	ext := &ingestion.Extraction{Source: "csv"}
	if proven {
		ext.Rows = append(ext.Rows, ingestion.ParsedRow{Line: 1, Date: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Amount: decimal.NewFromInt(100 - sum(lines)), Symbol: "STKTOTAL", AssetKind: model.AssetKindEquity, Activity: "opening", Description: "Opening value", Confidence: 1})
	}
	for i, shares := range lines {
		ext.Rows = append(ext.Rows, ingestion.ParsedRow{Line: i + 2, Date: time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC), Amount: decimal.NewFromInt(shares), Symbol: "STKTOTAL", AssetKind: model.AssetKindEquity, Activity: "transfer", Description: "Release", Confidence: 1})
	}
	doc := ingestion.Document{Filename: "releases.csv", Data: []byte("synthetic releases")}
	look, err := b.svc.Reviewing(service.ImportReview{Complete: true}).ImportDocument(t.Context(), b.uid, b.account.ID, doc, ext, false)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.svc.Reviewing(service.ImportReview{Complete: true, Version: look.Version}).ImportDocument(t.Context(), b.uid, b.account.ID, doc, ext, true)
	if err != nil {
		t.Fatal(err)
	}
	return *res.JobID
}

func (b *shareBook) report(id, day string, shares int) map[string]any {
	return map[string]any{
		"investment_transaction_id": id, "account_id": b.f.accountID, "security_id": "st-stock", "date": day, "name": "Distribution",
		"type": "transfer", "subtype": "transfer", "quantity": shares, "amount": 0, "price": 0, "fees": 0, "iso_currency_code": "USD",
	}
}

// A line that is the total of several bank entries supports each of them, but
// nothing else the bank reports for that day.
func TestSyncItem_CancelledPartOfAStatementTotal(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		later  int // reported after the import, if any
		cancel string
		shares int
		want   int64
	}{
		{"a part of it", 0, "t2", 8, 20},
		{"a part of it, with one more", 4, "t2", 8, 24},
		{"one more", 4, "t3", 4, 20},
		{"one more like a part", 8, "t3", 8, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newShareBook(t, now)
			reported := []map[string]any{b.report("t1", "2026-03-10", 12), b.report("t2", "2026-03-10", 8)}
			sync := func(when string, want int64) {
				t.Helper()
				b.f.setTransactions(reported...)
				for range 2 {
					if err := b.f.sync(now); err != nil {
						t.Fatal(err)
					}
					var shares decimal.Decimal
					if err := b.db.Raw(`SELECT COALESCE(SUM(amount),0) FROM transactions WHERE account_id=? AND asset_id=? AND kind='flow' AND deleted_at IS NULL`, b.account.ID, b.stock.ID).Scan(&shares).Error; err != nil {
						t.Fatal(err)
					}
					if !shares.Equal(decimal.NewFromInt(want)) {
						t.Errorf("%s: entries add up to %s, want %d", when, shares, want)
					}
				}
			}
			sync("before the import", 20)
			b.load([]int64{20}, false)
			if tc.later != 0 {
				reported = append(reported, b.report("t3", "2026-03-10", tc.later))
			}
			sync("after the import", 20+int64(tc.later))
			for _, id := range []string{"t1", "t2"} {
				var entry int64
				if err := b.db.Raw(`SELECT transaction_id FROM source_records WHERE account_id=? AND source_key=? AND current`, b.account.ID, id).Scan(&entry).Error; err != nil {
					t.Fatal(err)
				}
				records, _, err := sources.New(b.db).List(t.Context(), b.uid, b.account.ID, sources.Filter{TransactionID: entry, Limit: 10})
				if err != nil || len(records) != 2 {
					t.Errorf("%s: %d sources, err %v, want the bank and the statement", id, len(records), err)
				}
			}
			cancel := b.report("cancel", "2026-03-10", -tc.shares)
			cancel["type"], cancel["subtype"], cancel["cancel_transaction_id"] = "cancel", "cancel", tc.cancel
			reported = append(reported, cancel)
			sync("after the cancellation", tc.want)
		})
	}
}

// The entries that a bank's total stands for stay when the import is undone,
// so the history does not offer them.
func TestSyncItem_ShareTotalLeavesNothingToUndo(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	b := newShareBook(t, now)
	job := b.load([]int64{10, 6, 4, 3}, false)
	b.f.setTransactions(b.report("t1", "2026-03-10", 20), b.report("t2", "2026-03-10", 3))
	if err := b.f.sync(now); err != nil {
		t.Fatal(err)
	}
	live, err := b.transactions.CountLiveByImportJobs(t.Context(), b.uid, []int64{job})
	if err != nil || live[job] != 0 {
		t.Errorf("%d entries left to undo, err %v, want none", live[job], err)
	}
}
