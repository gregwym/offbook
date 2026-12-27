package plaid_test

import (
	"database/sql"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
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
		// Several bank records for one line are not compared.
		{"several for one line", []int64{20}, []report{{"t1", "2026-03-10", 12}, {"t2", "2026-03-10", 8}}, 0, 0, 2, 40, 20, nil, 20},
		{"arrivals a day later, of one line", []int64{16, -5}, []report{{"t1", "2026-03-11", 16}}, 1, 0, 0, 11, 16, nil, 0},
		{"withheld shares a day earlier", []int64{16, -5}, []report{{"t1", "2026-03-10", 16}, {"t2", "2026-03-09", -5}}, 2, 0, 0, 11, 11, nil, 0},
		{"one line that two reports could fit", []int64{16}, []report{{"t1", "2026-03-09", 16}, {"t2", "2026-03-11", 16}}, 0, 2, 0, 16, 0, nil, 0},
		{"one line and three days", []int64{16}, []report{{"t1", "2026-03-13", 16}}, 0, 0, 1, 32, 16, nil, 0},
		{"posted a day later", []int64{10, 6, 4}, []report{{"t1", "2026-03-11", 20}}, 1, 0, 0, 20, 20, nil, 0},
		{"two reports could fit", []int64{10, 6, 4}, []report{{"t1", "2026-03-09", 20}, {"t2", "2026-03-11", 20}}, 0, 2, 0, 20, 0, nil, 0},
		{"another total", []int64{10, 6, 4}, []report{{"t1", "2026-03-10", 19}}, 0, 0, 1, 39, 19, nil, 19},
		{"a total and one more", []int64{10, 6, 4}, []report{{"t1", "2026-03-10", 20}, {"t2", "2026-04-10", 4}}, 1, 0, 1, 24, 24, nil, 0},
		{"a total and one like a line at once", []int64{10, 6, 4}, []report{{"t1", "2026-03-10", 20}, {"t2", "2026-03-10", 4}}, 1, 0, 1, 24, 24, nil, 0},
		{"one like a line, then the total", []int64{10, 6, 4}, []report{{"t2", "2026-03-10", 4}}, 1, 0, 1, 24, 24, []report{{"t1", "2026-03-10", 20}}, 0},
		{"one more like a line, later", []int64{10, 6, 4}, []report{{"t1", "2026-03-10", 20}}, 1, 0, 1, 24, 24, []report{{"t2", "2026-03-10", 4}}, 0},
	} {
		for _, proven := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, opening printed %t", tc.name, proven), func(t *testing.T) {
				b := newShareBook(t, now)
				ctx, db, f, acct, stock := t.Context(), b.db, b.f, b.account, b.stock
				load := func() int64 { return b.load(tc.lines, proven) }
				check := func(when string, moved, held int64) {
					t.Helper()
					if entries := b.moved(); !entries.Equal(decimal.NewFromInt(moved)) {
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
					b.undo(job)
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
	repeats      bool // load gives each line another one that repeats it
}

func newShareBook(t *testing.T, now time.Time) *shareBook {
	t.Helper()
	return newShareBookOf(t, now, []map[string]any{portfolioSecurity("st-stock", "STKTOTAL", "equity")}, []map[string]any{portfolioHolding("sharetotal-account", "st-stock", 100, 10, 1000)})
}

// newShareBookOf is synced once, with what the bank reports then. The first
// security is the stock.
func newShareBookOf(t *testing.T, now time.Time, securities, holdings []map[string]any, reported ...map[string]any) *shareBook {
	t.Helper()
	db := openPlaidTestDB(t)
	ctx := t.Context()
	uid := seedPlaidTestUser(t, db)
	f := newPortfolioOpeningFixture(t, db, uid, "sharetotal", now, securities, holdings)
	f.setTransactions(reported...)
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
	stock, err := assets.GetBySymbolKind(ctx, securities[0]["ticker_symbol"].(string), model.AssetKindEquity)
	if err != nil {
		t.Fatal(err)
	}
	transactions := repository.NewTransactionRepository(db)
	svc := service.NewTransactionService(transactions, accounts, repository.NewCategoryRepository(db)).
		WithJobRepo(repository.NewIngestionJobRepository(db)).WithStatementPositions(db, assets)
	return &shareBook{t, db, uid, f, acct, stock, transactions, svc, false}
}

// load imports a file with these releases, each so many days after 10 March.
func (b *shareBook) load(lines []int64, proven bool, days ...int) int64 {
	t := b.t
	t.Helper()
	ext := &ingestion.Extraction{Source: "csv"}
	if proven {
		ext.Rows = append(ext.Rows, ingestion.ParsedRow{Line: 1, Date: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), Amount: decimal.NewFromInt(100 - sum(lines)), Symbol: "STKTOTAL", AssetKind: model.AssetKindEquity, Activity: "opening", Description: "Opening value", Confidence: 1})
	}
	for i, shares := range lines {
		day := 10
		if len(days) > 0 {
			day += days[i]
		}
		if b.repeats {
			again := ingestion.ParsedRow{Line: i + 102, RepeatOf: i + 2, Date: time.Date(2026, 3, day, 0, 0, 0, 0, time.UTC), Amount: decimal.NewFromInt(shares), Symbol: "STKTOTAL", AssetKind: model.AssetKindEquity, Activity: "transfer", Description: "Release", Confidence: 1}
			ext.Repeats = append(ext.Repeats, again)
		}
		ext.Rows = append(ext.Rows, ingestion.ParsedRow{Line: i + 2, Date: time.Date(2026, 3, day, 0, 0, 0, 0, time.UTC), Amount: decimal.NewFromInt(shares), Symbol: "STKTOTAL", AssetKind: model.AssetKindEquity, Activity: "transfer", Description: "Release", Confidence: 1})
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

// What a bank takes back leaves the lines of the statement alone, and takes
// away only what nothing else shows.
func TestSyncItem_CancelledShareTotal(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name         string
		before, late []int // shares the bank reports before and after the import
		cancel       int
		want, undone int64
	}{
		{"the total", nil, []int{20}, 20, 20, 0},
		{"the total, with one more", nil, []int{20, 4}, 20, 24, 4},
		{"one more", nil, []int{20, 4}, 4, 20, 20},
		{"one more, reported before the statement", []int{4}, []int{20}, 4, 20, 20},
		{"one more, reported after the statement and the total", []int{20}, []int{4}, 4, 20, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newShareBook(t, now)
			reported := []map[string]any{b.report("earlier", "2026-02-10", 5)}
			sync := func(when string, want int64) {
				t.Helper()
				want += 5
				b.f.setTransactions(reported...)
				for range 2 {
					if err := b.f.sync(now); err != nil {
						t.Fatal(err)
					}
					if got := b.moved(); !got.Equal(decimal.NewFromInt(want)) {
						t.Errorf("%s: entries add up to %s, want %d", when, got, want)
					}
				}
			}
			report := func(shares []int) (total int64) {
				for _, n := range shares {
					reported = append(reported, b.report(fmt.Sprint("t", n), "2026-03-10", n))
					total += int64(n)
				}
				return total
			}
			total := report(tc.before)
			sync("before the import", total)
			job := b.load([]int64{10, 6, 4}, false)
			total += report(tc.late)
			sync("after the import", total)
			var entry int64
			if err := b.db.Raw(`SELECT transaction_id FROM source_records WHERE account_id=? AND source_key=? AND current`, b.account.ID, "t20").Scan(&entry).Error; err != nil {
				t.Fatal(err)
			}
			records, _, err := sources.New(b.db).List(t.Context(), b.uid, b.account.ID, sources.Filter{TransactionID: entry, Limit: 10})
			if err != nil || len(records) < 2 {
				t.Errorf("%d sources, err %v, want the bank and the statement", len(records), err)
			}
			reported = append(reported, b.cancel(fmt.Sprint("t", tc.cancel), tc.cancel))
			sync("after the cancellation", tc.want)
			b.undo(job)
			sync("after undo", tc.undone)
		})
	}
}

// TestSyncItem_ShareTotalsInAnyOrder makes up what happened on a day, lets
// the bank and a statement tell it in any order, and after each step compares
// the ledger with what happened.
func TestSyncItem_ShareTotalsInAnyOrder(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	rng := rand.New(rand.NewPCG(20261226, 1))
	for n := range 60 {
		// No selection of these adds up to another one.
		var lines []int64
		for i, shares := range []int64{1, 3, 7, 15, 31} {
			if rng.IntN(2) == 0 || i > 2 && len(lines) < 2 {
				if i < 3 && rng.IntN(3) == 0 {
					shares = -shares
				}
				lines = append(lines, shares)
			}
		}
		rng.Shuffle(len(lines), func(i, j int) { lines[i], lines[j] = lines[j], lines[i] })
		type record struct {
			id     string
			day    int
			shares int64
			covers []int64 // the lines it is the total of, or the only one
		}
		var bank []record
		totals := map[string][]int64{}
		mode := []string{"net", "sides", "arrivals", "lines", "other"}[rng.IntN(5)]
		for _, l := range lines {
			side := "in"
			if l < 0 {
				side = "out"
			}
			switch {
			case mode == "net":
				totals["net"] = append(totals["net"], l)
			case mode == "sides" || mode == "arrivals" && l > 0:
				totals[side] = append(totals[side], l)
			case mode == "lines":
				bank = append(bank, record{shares: l})
			}
		}
		for _, side := range []string{"net", "in", "out"} {
			switch covers := totals[side]; {
			case len(covers) > 0:
				bank = append(bank, record{day: []int{0, 0, 0, -2, -1, 1, 2}[rng.IntN(7)], shares: sum(covers), covers: covers})
			}
		}
		if mode == "other" {
			bank = append(bank, record{shares: 500})
		}
		// Other shares of the day, which can be as many as a line has.
		if rng.IntN(2) == 0 {
			bank = append(bank, record{shares: lines[rng.IntN(len(lines))]})
		}
		if rng.IntN(3) == 0 {
			bank = append(bank, record{shares: 1000})
		}
		rng.Shuffle(len(bank), func(i, j int) { bank[i], bank[j] = bank[j], bank[i] })
		for i := range bank {
			bank[i].id = fmt.Sprint("r", i)
		}

		// The statement comes at any time. Then either it is undone and
		// imported again, or the bank takes something back and may report it
		// again under another ID.
		steps := []string{"import"}
		for range bank {
			steps = append(steps, "report")
		}
		rng.Shuffle(len(steps), func(i, j int) { steps[i], steps[j] = steps[j], steps[i] })
		if rng.IntN(2) == 0 {
			at := 1 + slices.Index(steps, "import") + rng.IntN(len(steps)-slices.Index(steps, "import"))
			steps = slices.Insert(steps, at, "undo")
			steps = slices.Insert(steps, at+1+rng.IntN(len(steps)-at), "import")
		} else {
			steps = append(steps, "cancel")
			if rng.IntN(2) == 0 {
				steps = append(steps, "restore")
			}
		}
		steps = append(steps, "edit")

		t.Run(fmt.Sprintf("%d %s %v %s", n, mode, lines, strings.Join(steps, " ")), func(t *testing.T) {
			b := newShareBook(t, now)
			// The day is not the first one that the bank knows.
			reported := []map[string]any{b.report("earlier", "2026-02-10", 5)}
			b.f.setTransactions(reported...)
			if err := b.f.sync(now); err != nil {
				t.Fatal(err)
			}
			var live []record
			var job, edited int64
			var gone record
			imported := false
			// want counts each event once, however many sources show it.
			want := func() int64 {
				total := 5 + edited
				left := map[int64]int{}
				if imported {
					for _, l := range lines {
						left[l]++
					}
				}
				for _, r := range live {
					covers := r.covers
					if !imported || len(covers) == 0 {
						continue
					}
					for _, l := range covers {
						left[l]--
						total += l
					}
				}
				seen := map[int64]int{}
				for _, r := range live {
					if !imported || len(r.covers) == 0 {
						seen[r.shares]++
					}
				}
				for shares, n := range seen {
					left[shares] = max(left[shares], n)
				}
				for shares, n := range left {
					total += shares * int64(n)
				}
				return total
			}
			next := 0
			report := func(r record) {
				reported = append(reported, b.report(r.id, fmt.Sprintf("2026-03-%02d", 10+r.day), int(r.shares)))
				live = append(live, r)
			}
			for i, step := range steps {
				switch step {
				case "report":
					report(bank[next])
					next++
				case "import":
					job, imported = b.load(lines, false), true
				case "undo":
					b.undo(job)
					imported = false
				case "cancel":
					// Which of two equal records a line stood for is not known,
					// nor what a lone one is once the total is gone.
					k := slices.IndexFunc(live, func(r record) bool {
						return !slices.ContainsFunc(live, func(o record) bool {
							return o.id != r.id && (o.shares == r.shares || slices.Contains(r.covers, o.shares))
						})
					})
					if k < 0 {
						continue
					}
					gone = live[k]
					live = slices.Delete(live, k, k+1)
					reported = append(reported, b.cancel(gone.id, int(gone.shares)))
				case "restore":
					if gone.id == "" {
						continue
					}
					gone.id += "-again"
					report(gone)
				case "edit":
					var id int64
					if err := b.db.Raw(`SELECT id FROM transactions WHERE account_id=? AND kind='flow' AND source<>'plaid' AND deleted_at IS NULL ORDER BY id LIMIT 1`, b.account.ID).Scan(&id).Error; err != nil {
						t.Fatal(err)
					}
					if id == 0 {
						continue
					}
					if err := b.db.Exec(`UPDATE transactions SET amount=amount+100, updated_at=now() WHERE id=?`, id).Error; err != nil {
						t.Fatal(err)
					}
					edited = 100
				}
				b.f.setTransactions(reported...)
				var before string
				for again := range 3 {
					if again > 0 || step == "report" || step == "cancel" || step == "restore" {
						if err := b.f.sync(now); err != nil {
							t.Fatal(err)
						}
					}
					if got := b.moved(); !got.Equal(decimal.NewFromInt(want())) {
						t.Fatalf("step %d %s, sync %d: entries add up to %s, want %d; the bank reported %+v", i, step, again, got, want(), live)
					}
					var lost int64
					if err := b.db.Raw(`SELECT COUNT(*) FROM transactions t WHERE account_id=? AND asset_id=? AND kind='flow' AND deleted_at IS NULL
						AND NOT EXISTS (SELECT 1 FROM source_records s WHERE s.current AND (s.transaction_id=t.id OR s.total_of @> to_jsonb(t.id)))`, b.account.ID, b.stock.ID).Scan(&lost).Error; err != nil || lost != 0 {
						t.Fatalf("step %d %s: %d entries without a source, err %v", i, step, lost, err)
					}
					after := b.state()
					if again > 1 && after != before {
						t.Fatalf("step %d %s: another sync changed\n%s\nto\n%s", i, step, before, after)
					}
					before = after
				}
			}
		})
	}
}

// moved is what the entries of the stock add up to, without the opening.
func (b *shareBook) moved() (shares decimal.Decimal) {
	b.t.Helper()
	if err := b.db.Raw(`SELECT COALESCE(SUM(amount),0) FROM transactions WHERE account_id=? AND asset_id=? AND kind='flow' AND deleted_at IS NULL`, b.account.ID, b.stock.ID).Scan(&shares).Error; err != nil {
		b.t.Fatal(err)
	}
	return shares
}

// state lists the entries and what stands behind them.
func (b *shareBook) state() (out string) {
	b.t.Helper()
	if err := b.db.Raw(`SELECT string_agg(line, E'\n' ORDER BY line) FROM (
		SELECT concat_ws(' ', 'entry', id, source, amount) AS line FROM transactions WHERE account_id=@id AND deleted_at IS NULL
		UNION ALL SELECT concat_ws(' ', 'record', source_key, amount, outcome, transaction_id, total_of) FROM source_records WHERE account_id=@id AND current) x`, sql.Named("id", b.account.ID)).Scan(&out).Error; err != nil {
		b.t.Fatal(err)
	}
	return out
}

func (b *shareBook) undo(job int64) {
	b.t.Helper()
	look, err := b.svc.Reviewing(service.ImportReview{Preview: true}).UndoImport(b.t.Context(), b.uid, job)
	if err != nil {
		b.t.Fatalf("undo: %v", err)
	}
	if _, err := b.svc.Reviewing(service.ImportReview{Version: look.Version}).UndoImport(b.t.Context(), b.uid, job); err != nil {
		b.t.Fatalf("undo: %v", err)
	}
}

func (b *shareBook) cancel(id string, shares int) map[string]any {
	row := b.report("cancel-"+id, "2026-03-10", -shares)
	row["type"], row["subtype"], row["cancel_transaction_id"] = "cancel", "cancel", id
	return row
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

// answer says of a record that waits or is matched that it is so many shares of the other side
// on this day of March, or no shares there if day is 0. A line is named by its
// day, too.
func (b *shareBook) answer(source string, day int, shares int64, match int, total int64) {
	b.t.Helper()
	rows, err := b.svc.Evidence(b.t.Context(), b.uid, b.account.ID)
	if err != nil {
		b.t.Fatal(err)
	}
	for _, e := range rows {
		if e.Outcome != model.SourceReview && e.Outcome != model.SourceLinked || e.Source != source || e.BookedDate != fmt.Sprintf("2026-03-%02d", day) || !e.Amount.Equal(decimal.NewFromInt(shares)) {
			continue
		}
		choice := service.EvidenceChoice{ID: e.ID, Match: -1, Version: e.Version}
		if match != 0 {
			i := slices.IndexFunc(e.Candidates, func(c service.Candidate) bool {
				return c.Day == fmt.Sprintf("2026-03-%02d", match) && c.Total != nil && c.Total.Equal(decimal.NewFromInt(total))
			})
			if i < 0 {
				b.t.Fatalf("%d shares on day %d cannot be %d on day %d: %+v", shares, day, total, match, e.Candidates)
			}
			choice.Match = e.Candidates[i].ID
		}
		if err := b.svc.ChooseEvidence(b.t.Context(), b.uid, b.account.ID, choice); err != nil {
			b.t.Fatal(err)
		}
		return
	}
	b.t.Fatalf("no question about %s %d on day %d\n%s", source, shares, day, b.state())
}

// A statement has releases on two days next to each other, and what the bank
// reports fits both. Whichever comes first, the owner is asked about each
// record, and the answers make the shares right.
func TestSyncItem_SharesThatFitTwoDays(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	const line, bank = "csv", model.SourcePlaid
	type answer struct {
		source string
		day    int
		shares int64
		match  int
		total  int64
	}
	for _, tc := range []struct {
		name string
		bank []int
		// waiting is how many shares count while the owner has to choose, if
		// the statement came first and if the bank did.
		waiting [2]int64
		first   []answer // if the statement came first
		second  []answer // if the bank did
		want    int64
	}{
		{"a total or the next day's line, the total", []int{16}, [2]int64{32, 16},
			[]answer{{bank, 12, 16, 10, 16}}, []answer{{line, 10, 10, 12, 16}, {line, 11, 16, 0, 0}}, 32},
		{"a total or the next day's line, the line", []int{16}, [2]int64{32, 16},
			[]answer{{bank, 12, 16, 11, 16}}, []answer{{line, 11, 16, 12, 16}, {line, 10, 10, 0, 0}, {line, 10, 6, 0, 0}}, 32},
		{"every line two days later", []int{16, 10, 6}, [2]int64{32, 32},
			[]answer{{bank, 12, 16, 11, 16}, {bank, 12, 10, 10, 10}, {bank, 12, 6, 10, 6}},
			[]answer{{line, 11, 16, 12, 16}, {line, 10, 10, 12, 10}, {line, 10, 6, 12, 6}}, 32},
		{"a total and one more", []int{16, 10}, [2]int64{32, 26},
			[]answer{{bank, 12, 16, 10, 16}, {bank, 12, 10, 0, 0}}, []answer{{line, 10, 10, 12, 16}, {line, 11, 16, 0, 0}}, 42},
		{"the next day's line and one of two", []int{16, 10}, [2]int64{32, 26},
			[]answer{{bank, 12, 16, 11, 16}, {bank, 12, 10, 10, 10}}, []answer{{line, 11, 16, 12, 16}, {line, 10, 10, 12, 10}, {line, 10, 6, 0, 0}}, 32},
	} {
		for _, order := range []string{"statement first", "statement, then one by one", "bank first"} {
			t.Run(tc.name+", "+order, func(t *testing.T) {
				b := newShareBook(t, now)
				reported := []map[string]any{b.report("earlier", "2026-02-10", 5)}
				sync := func() {
					t.Helper()
					b.f.setTransactions(reported...)
					if err := b.f.sync(now); err != nil {
						t.Fatal(err)
					}
				}
				check := func(when string, want, asks int64) {
					t.Helper()
					var open int64
					if err := b.db.Raw(`SELECT COUNT(*) FROM source_records WHERE account_id=? AND current AND outcome='pending_review'`, b.account.ID).Scan(&open).Error; err != nil {
						t.Fatal(err)
					}
					if got := b.moved(); !got.Equal(decimal.NewFromInt(want+5)) || (open > 0) != (asks > 0) {
						t.Fatalf("%s: %s shares with %d questions, want %d\n%s", when, got, open, want+5, b.state())
					}
				}
				sync()
				statement := func() { b.load([]int64{10, 6, 16}, false, 0, 0, 1) }
				answers, waiting := tc.first, tc.waiting[0]
				if order == "bank first" {
					answers, waiting = tc.second, tc.waiting[1]
				} else {
					statement()
				}
				// The smallest goes first, so that it is matched before the
				// others show that it can be something else.
				for _, shares := range slices.Backward(tc.bank) {
					reported = append(reported, b.report(fmt.Sprint("t", shares), "2026-03-12", shares))
					if order == "statement, then one by one" {
						sync()
					}
				}
				sync()
				if order == "bank first" {
					statement()
				}
				check("waiting", waiting, 1)
				before := b.state()
				if sync(); b.state() != before {
					t.Errorf("another sync changed\n%s\nto\n%s", before, b.state())
				}
				for _, a := range answers {
					b.answer(a.source, a.day, a.shares, a.match, a.total)
				}
				check("answered", tc.want, 0)
				sync()
				check("after another sync", tc.want, 0)
			})
		}
	}
}

// steady syncs once more, which must change neither shares nor records.
func (b *shareBook) steady(now time.Time) {
	b.t.Helper()
	before := b.state()
	if err := b.f.sync(now); err != nil {
		b.t.Fatal(err)
	}
	if after := b.state(); after != before {
		b.t.Fatalf("another sync changed\n%s\nto\n%s", before, after)
	}
}

// The statement came first. A matched record of the bank still offers what
// else it can be, days apart, so that the owner can take back a wrong choice.
// Whatever it was matched with stays, once and with its source.
func TestActivityEvidence_ShareChoiceCanChange(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name  string
		lines []int64
		days  []int
	}{
		{"a total or a line", []int64{10, 6, 16}, []int{0, 0, 1}},
		{"two totals", []int64{10, 6, 9, 7}, []int{0, 0, 1, 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newShareBook(t, now)
			b.load(tc.lines, false, tc.days...)
			b.f.setTransactions(b.report("t16", "2026-03-12", 16))
			if err := b.f.sync(now); err != nil {
				t.Fatal(err)
			}
			states := map[int]string{}
			for _, day := range []int{10, 11, 10} {
				b.answer(model.SourcePlaid, 12, 16, day, 16)
				var lines, booked int
				if err := b.db.Raw(`SELECT COUNT(DISTINCT t.id), COUNT(r.id) FROM transactions t
					LEFT JOIN source_records r ON r.transaction_id=t.id AND r.source='csv' AND r.current AND r.outcome='booked'
					WHERE t.account_id=? AND t.source='csv' AND t.deleted_at IS NULL`, b.account.ID).Row().Scan(&lines, &booked); err != nil {
					t.Fatal(err)
				}
				if got := b.moved(); !got.Equal(decimal.NewFromInt(32)) || lines != len(tc.lines) || booked != len(tc.lines) {
					t.Fatalf("day %d: %s shares in %d entries with %d sources, want 32 in %d\n%s", day, got, lines, booked, len(tc.lines), b.state())
				}
				b.steady(now)
				if old, ok := states[day]; ok && old != b.state() {
					t.Errorf("chosen again it became\n%s\nnot\n%s", b.state(), old)
				}
				states[day] = b.state()
			}
		})
	}
}

// The bank came first, so the lines of a total are matched together. When the
// owner says that one of them is another entry of the bank, the rest is no
// total any more and waits, so no shares get lost.
func TestActivityEvidence_ChangedLineLeavesItsTotal(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	const line = "csv"
	for _, tc := range []struct {
		name   string
		more   []int // what the bank reports next to 16 and 10
		answer func(b *shareBook)
		want   int64
	}{
		{"the rest is another event", nil, func(b *shareBook) { b.answer(line, 10, 6, 0, 0) }, 32},
		{"the rest is another entry, too", []int{6}, func(b *shareBook) { b.answer(line, 10, 6, 12, 6) }, 32},
		{"the owner takes it back", nil, func(b *shareBook) { b.answer(line, 10, 10, 11, 16) }, 26},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newShareBook(t, now)
			b.repeats = true // each goes where its line goes
			reported := []map[string]any{b.report("earlier", "2026-02-10", 5), b.report("t16", "2026-03-11", 16)}
			bank := int64(16)
			for _, shares := range append([]int{10}, tc.more...) {
				reported = append(reported, b.report(fmt.Sprint("t", shares), "2026-03-12", shares))
				bank += int64(shares)
			}
			b.f.setTransactions(reported...)
			if err := b.f.sync(now); err != nil {
				t.Fatal(err)
			}
			b.load([]int64{10, 6}, false)
			check := func(when string, want, asks int64) {
				t.Helper()
				var open int64
				if err := b.db.Raw(`SELECT COUNT(*) FROM source_records WHERE account_id=? AND current AND outcome='pending_review' AND reason='possible_overlap' AND transaction_id IS NULL`, b.account.ID).Scan(&open).Error; err != nil {
					t.Fatal(err)
				}
				if got := b.moved(); !got.Equal(decimal.NewFromInt(want+5)) || open != asks {
					t.Fatalf("%s: %s shares with %d questions, want %d with %d\n%s", when, got, open, want+5, asks, b.state())
				}
				var along int64
				if err := b.db.Raw(`SELECT COUNT(*) FROM source_records r JOIN source_records s ON s.job_id=r.job_id AND s.line=r.line-100
					WHERE r.account_id=? AND r.current AND r.reason='repeated_line' AND r.transaction_id IS NOT DISTINCT FROM s.transaction_id`, b.account.ID).Scan(&along).Error; err != nil || along != 2 {
					t.Fatalf("%s: %d of 2 repeats have the entry of their line, err %v\n%s", when, along, err, b.state())
				}
			}
			check("imported", bank, 0)
			b.answer(line, 10, 10, 12, 10)
			check("one line changed", bank, 1)
			b.steady(now)
			tc.answer(b)
			check("answered", tc.want, 0)
			b.steady(now)
		})
	}
}
