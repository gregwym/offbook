package service_test

import (
	"errors"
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

func newCardBook(t *testing.T) *statementBook {
	t.Helper()
	b := newStatementBook(t)
	b.ok(b.db.Model(&model.Account{}).Where("id = ?", b.aid).Update("account_type", "credit_card").Error)
	return b
}

// bank delivers what the card reports, like "2026-03-05 -10 Coffee".
func (b *statementBook) bank(lines ...string) {
	b.Helper()
	for _, line := range lines {
		p := strings.SplitN(line, " ", 3)
		deliverPlaid(b.T, b.db, b.uid, b.aid, fmt.Sprintf("%s-%d", line, b.next()), p[2], p[1], p[0])
	}
	var a model.Account
	b.ok(b.db.First(&a, b.aid).Error)
	b.ok(b.db.Where("account_id = ?", b.aid).Delete(&model.Position{}).Error)
	b.ok(b.db.Create(&model.Position{UserID: b.uid, AccountID: b.aid, AssetID: b.asset, Quantity: b.total()}).Error)
}

func (b *statementBook) next() (n int64) {
	b.Helper()
	b.ok(b.db.Model(&model.SourceRecord{}).Where("account_id = ?", b.aid).Count(&n).Error)
	return n
}

// cardFile is a card statement whose figures say that every line was read.
type cardFile struct {
	from, day, closing string
	rows               []string
}

func (f cardFile) extraction() *ingestion.Extraction {
	ext := statementFile{closing: f.closing, day: f.day, rows: f.rows}.extraction()
	net := decimal.Zero
	for _, r := range ext.Rows {
		net = net.Add(r.Amount)
	}
	ext.Statement = &ingestion.StatementMetadata{AccountType: "credit_card", PeriodStart: f.from, ClosingDate: f.day, Summary: ingestion.StatementSummary{Net: net.String()}}
	return ext
}

// shows checks the entries that count, like "03-05 -10 Coffee".
func (b *statementBook) shows(want ...string) {
	b.Helper()
	var rows []model.Transaction
	b.ok(b.db.Where("account_id = ? AND kind = 'flow'", b.aid).Order("transaction_date, id").Find(&rows).Error)
	var got []string
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%s %s %s", r.TransactionDate.Format("01-02"), r.Amount, *r.Description))
	}
	if !slices.Equal(got, want) {
		b.Errorf("entries that count: got %q, want %q", got, want)
	}
}

// unlisted describes what a preview offers, with [x] for what it takes out.
func unlisted(r *service.ImportResult) (out []string) {
	if r.NotListed == nil {
		return nil
	}
	for _, e := range r.NotListed.Entries {
		mark, note := "[ ]", ""
		if e.LeaveOut {
			mark = "[x]"
		}
		if e.Like != nil {
			note = " like " + e.Like.Date.Format("01-02")
		}
		if e.Open {
			note += " open"
		}
		out = append(out, fmt.Sprintf("%s %s %s %s%s", mark, e.Date.Format("01-02"), e.Amount, e.Description, note))
	}
	return out
}

func (b *statementBook) offers(r *service.ImportResult, want ...string) {
	b.Helper()
	if got := unlisted(r); !slices.Equal(got, want) {
		b.Errorf("not on the statement: got %q, want %q", got, want)
	}
}

func (b *statementBook) preview(name string, ext *ingestion.Extraction, review service.ImportReview) *service.ImportResult {
	b.Helper()
	return importAutoLinkFile(b.T, b.svc, b.uid, b.aid, name, name+"-synthetic", ext, false, review)
}

func (b *statementBook) undo(r *service.ImportResult) {
	b.Helper()
	before := b.total()
	p, err := b.svc.Reviewing(service.ImportReview{Preview: true}).UndoImport(b.Context(), b.uid, *r.JobID)
	b.ok(err)
	_, err = b.svc.UndoImport(b.Context(), b.uid, *r.JobID)
	b.ok(err)
	if p.Balance == nil || !p.Balance.Before.Equal(before) || !p.Balance.After.Equal(b.total()) {
		b.Errorf("undo said %+v, the ledger went from %s to %s", p.Balance, before, b.total())
	}
	b.consistent()
}

func (b *statementBook) entry(amount string) (t model.Transaction) {
	b.Helper()
	b.ok(b.db.Unscoped().Where("account_id = ? AND kind = 'flow' AND amount = ?", b.aid, amount).Order("transaction_date DESC, id DESC").First(&t).Error)
	return t
}

var march = cardFile{"2026-03-01", "2026-03-31", "-300", []string{"2026-03-02 -100 Shoe Shop", "2026-03-05 -40 Grocer", "2026-03-09 -40 Grocer", "2026-03-12 -20 Books"}}

// The bank sent the shoes twice, days apart. The two grocery trips of the same
// amount are both on the statement.
func TestCardStatement_LeavesOutTheRepeat(t *testing.T) {
	b := newCardBook(t)
	b.bank("2026-03-02 -100 Shoe Shop", "2026-03-05 -40 Grocer", "2026-03-06 -100 Shoe Shop", "2026-03-09 -40 Grocer")
	repeat := b.entry("-100")
	var records []model.SourceRecord
	b.ok(b.db.Where("account_id = ?", b.aid).Order("id").Find(&records).Error)

	preview := b.preview("march", march.extraction(), service.ImportReview{})
	b.offers(preview, "[x] 03-06 -100 Shoe Shop like 03-02")
	if !preview.NotListed.Verified || preview.NewCount != 1 || preview.DuplicateCount != 3 {
		t.Errorf("preview = %d new, %d in the ledger, %+v", preview.NewCount, preview.DuplicateCount, preview.NotListed)
	}
	done := b.add("march", march.extraction())
	counted := []string{"03-02 -100 Shoe Shop", "03-05 -40 Grocer", "03-09 -40 Grocer", "03-12 -20 Books"}
	b.shows(counted...)
	b.is("opening 03-02 -100, total -300")

	// The entry and every record of the bank stay.
	gone := b.entry("-100")
	if gone.ID != repeat.ID || gone.DeletedBy == nil || *gone.DeletedBy != model.DeletedByStatement || !gone.UpdatedAt.Equal(repeat.UpdatedAt) {
		t.Errorf("the repeat is %+v", gone)
	}
	for _, r := range records {
		var now model.SourceRecord
		b.ok(b.db.First(&now, r.ID).Error)
		if !now.Current || now.SourceKey != r.SourceKey || now.TransactionID == nil || *now.TransactionID != *r.TransactionID {
			t.Errorf("the bank's record changed from %+v to %+v", r, now)
		}
	}
	history, err := b.svc.ListImportHistory(t.Context(), b.uid, b.aid)
	b.ok(err)
	if len(history) != 1 || history[0].LeftOut != 1 {
		t.Errorf("history = %+v", history)
	}
	// The same file again has nothing left to say.
	b.offers(b.add("march", march.extraction()))
	b.shows(counted...)

	b.undo(done)
	b.shows("03-02 -100 Shoe Shop", "03-05 -40 Grocer", "03-06 -100 Shoe Shop", "03-09 -40 Grocer")
	if back := b.entry("-100"); back.ID != repeat.ID || back.DeletedBy != nil || back.DeletedAt.Valid {
		t.Errorf("the repeat came back as %+v", back)
	}
}

// Two purchases of one day and amount stay when the statement has both, and
// one goes when it has one.
func TestCardStatement_SameDaySameAmount(t *testing.T) {
	for _, listed := range []int{2, 1} {
		b := newCardBook(t)
		b.bank("2026-03-05 -40 Grocer", "2026-03-05 -40 Grocer")
		f := cardFile{"2026-03-01", "2026-03-31", "-80", nil}
		for range listed {
			f.rows = append(f.rows, "2026-03-05 -40 Grocer")
		}
		if listed == 2 {
			b.offers(b.add("march", f.extraction()))
			b.shows("03-05 -40 Grocer", "03-05 -40 Grocer")
			continue
		}
		b.offers(b.add("march", f.extraction()), "[x] 03-05 -40 Grocer like 03-05")
		b.shows("03-05 -40 Grocer")
	}
}

// The statement can print another day than the bank. That is one purchase.
func TestCardStatement_AnotherDay(t *testing.T) {
	b := newCardBook(t)
	b.bank("2026-03-04 -100 SHOE SHOP 0042", "2026-03-07 -100 SHOE SHOP 0042", "2026-03-15 -9 Unknown")
	f := cardFile{"2026-03-01", "2026-03-31", "-109", []string{"2026-03-03 -100 Shoe Shop", "2026-03-13 -9 Kiosk"}}
	done := b.add("march", f.extraction())
	if done.InsertedCount != 0 || done.DuplicateCount != 2 {
		t.Errorf("%d new, %d in the ledger", done.InsertedCount, done.DuplicateCount)
	}
	b.offers(done, "[x] 03-07 -100 SHOE SHOP 0042 like 03-03")
	b.shows("03-04 -100 SHOE SHOP 0042", "03-15 -9 Unknown")
}

// The name says which purchase a line is, before the day does. An entry of
// that day with another name is not on the statement, and the one it names is.
func TestCardStatement_NameBeforeDay(t *testing.T) {
	for name, tt := range map[string]struct {
		bank, rows, offers, shows []string
	}{
		"another shop on the day": {
			[]string{"2026-03-05 -40 Coffee", "2026-03-06 -40 Grocer"},
			[]string{"2026-03-05 -40 Grocer"},
			[]string{"[ ] 03-05 -40 Coffee"},
			[]string{"03-05 -40 Coffee", "03-06 -40 Grocer"},
		},
		"another shop with a word in common": {
			[]string{"2026-03-05 -40 Coffee Store", "2026-03-06 -40 Grocer Store"},
			[]string{"2026-03-05 -40 Grocer Store"},
			[]string{"[ ] 03-05 -40 Coffee Store"},
			[]string{"03-05 -40 Coffee Store", "03-06 -40 Grocer Store"},
		},
		"short merchant names": {
			[]string{"2026-03-05 -40 BP Fuel", "2026-03-06 -40 QT Fuel"},
			[]string{"2026-03-05 -40 BP Fuel"},
			[]string{"[ ] 03-06 -40 QT Fuel"},
			[]string{"03-05 -40 BP Fuel", "03-06 -40 QT Fuel"},
		},
		"short merchant with a store number": {
			[]string{"2026-03-05 -40 QT Fuel Station", "2026-03-06 -40 BP Fuel Station 1234", "2026-03-08 -40 BP Fuel Station 1234"},
			[]string{"2026-03-05 -40 BP Fuel Station"},
			[]string{"[ ] 03-05 -40 QT Fuel Station", "[x] 03-08 -40 BP Fuel Station 1234 like 03-05"},
			[]string{"03-05 -40 QT Fuel Station", "03-06 -40 BP Fuel Station 1234"},
		},
		"and the shop sent twice": {
			[]string{"2026-03-05 -40 Coffee", "2026-03-06 -40 Grocer", "2026-03-08 -40 Grocer"},
			[]string{"2026-03-05 -40 Grocer"},
			[]string{"[ ] 03-05 -40 Coffee", "[x] 03-08 -40 Grocer like 03-05"},
			[]string{"03-05 -40 Coffee", "03-06 -40 Grocer"},
		},
		"both on the statement": {
			[]string{"2026-03-05 -40 Coffee", "2026-03-06 -40 Grocer"},
			[]string{"2026-03-05 -40 Grocer", "2026-03-05 -40 Coffee"},
			nil,
			[]string{"03-05 -40 Coffee", "03-06 -40 Grocer"},
		},
		"no name in common": {
			[]string{"2026-03-05 -40 SQ 1234", "2026-03-07 -40 Kiosk"},
			[]string{"2026-03-05 -40 Grocer"},
			[]string{"[ ] 03-07 -40 Kiosk"},
			[]string{"03-05 -40 SQ 1234", "03-07 -40 Kiosk"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newCardBook(t)
			b.bank(tt.bank...)
			f := cardFile{"2026-03-01", "2026-03-31", "-80", tt.rows}
			b.offers(b.add("march", f.extraction()), tt.offers...)
			b.shows(tt.shows...)
		})
	}
}

// A statement with a line missing does not decide about its neighbour's
// entries either. Once it is read in full it does.
func TestCardStatement_IncompleteNeighbour(t *testing.T) {
	b := newCardBook(t)
	b.bank("2026-03-28 -100 Shoe Shop", "2026-03-30 -100 Shoe Shop")
	all := []string{"03-28 -100 Shoe Shop", "03-30 -100 Shoe Shop"}
	april := cardFile{"2026-04-01", "2026-04-30", "-200", []string{"2026-04-20 -5 Tea"}}
	missed := april.extraction()
	missed.Statement.Summary.Net = "-105"
	b.add("april, one line missing", missed)
	b.offers(b.add("march", cardFile{"2026-03-01", "2026-03-31", "-100", []string{"2026-03-28 -100 Shoe Shop"}}.extraction()),
		"[ ] 03-30 -100 Shoe Shop like 03-28 open")
	b.shows(append(all, "04-20 -5 Tea")...)

	april.rows = append(april.rows, "2026-04-02 -100 Shoe Shop")
	b.offers(b.add("april", april.extraction()))
	b.shows(append(all, "04-20 -5 Tea")...)
}

// Near the end of a statement the next one can still list an entry. The two
// statements decide the same in any order.
func TestCardStatement_EdgeOfThePeriod(t *testing.T) {
	files := []cardFile{
		{"2026-03-01", "2026-03-31", "-130", []string{"2026-03-28 -100 Shoe Shop", "2026-03-29 -30 Grocer"}},
		{"2026-04-01", "2026-04-30", "-160", []string{"2026-04-02 -30 Grocer"}},
	}
	for _, order := range permutations(len(files)) {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			b := newCardBook(t)
			b.bank("2026-03-28 -100 Shoe Shop", "2026-03-29 -30 Grocer", "2026-03-30 -100 Shoe Shop", "2026-04-01 -30 Grocer")
			var last *service.ImportResult
			for n, i := range order {
				last = b.add(fmt.Sprint(i), files[i].extraction())
				if n == 0 && i == 0 {
					b.offers(last, "[ ] 03-30 -100 Shoe Shop like 03-28 open")
					b.shows("03-28 -100 Shoe Shop", "03-29 -30 Grocer", "03-30 -100 Shoe Shop", "04-01 -30 Grocer")
				}
			}
			b.offers(last, "[x] 03-30 -100 Shoe Shop like 03-28")
			b.shows("03-28 -100 Shoe Shop", "03-29 -30 Grocer", "04-01 -30 Grocer")
			b.undo(last)
			b.shows("03-28 -100 Shoe Shop", "03-29 -30 Grocer", "03-30 -100 Shoe Shop", "04-01 -30 Grocer")
		})
	}
}

// A later statement that does list the entry brings it back.
func TestCardStatement_LaterStatementRestores(t *testing.T) {
	b := newCardBook(t)
	b.bank("2026-03-02 -100 Shoe Shop", "2026-03-08 -100 Shoe Shop")
	repeat := b.entry("-100").ID
	b.add("march", cardFile{"2026-03-01", "2026-03-31", "-100", []string{"2026-03-02 -100 Shoe Shop"}}.extraction())
	b.shows("03-02 -100 Shoe Shop")
	april := cardFile{"2026-04-01", "2026-04-30", "-200", []string{"2026-03-15 -100 Shoe Shop"}}
	row := b.preview("april", april.extraction(), service.ImportReview{}).Rows[0]
	if !row.Restored || row.Match != repeat || row.Status != service.ImportDuplicate {
		t.Errorf("the line is %+v", row)
	}
	// The owner may say that it is a purchase of its own.
	if row = b.preview("april", april.extraction(), service.ImportReview{Matches: map[int]int64{1: -1}}).Rows[0]; row.Restored || row.Status != service.ImportNew {
		t.Errorf("as a new entry the line is %+v", row)
	}
	done := b.add("april", april.extraction())
	b.shows("03-02 -100 Shoe Shop", "03-08 -100 Shoe Shop")
	b.undo(done)
	b.shows("03-02 -100 Shoe Shop")
}

// The owner can keep an entry, and is not asked again.
func TestCardStatement_OwnerDecides(t *testing.T) {
	b := newCardBook(t)
	b.bank("2026-03-02 -100 Shoe Shop", "2026-03-06 -100 Shoe Shop", "2026-03-10 -7 Mystery")
	repeat, mystery := b.entry("-100").ID, b.entry("-7").ID
	f := cardFile{"2026-03-01", "2026-03-31", "-100", []string{"2026-03-02 -100 Shoe Shop"}}
	commit := func(name string, leave []int64) *service.ImportResult {
		t.Helper()
		review := service.ImportReview{LeaveOut: leave}
		p := b.preview(name, f.extraction(), review)
		before := b.total()
		_, done := previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, name, f.extraction(), review)
		if !p.Balance.Before.Equal(before) || !p.Balance.After.Equal(b.total()) {
			t.Errorf("the preview says %+v, the ledger went from %s to %s", p.Balance, before, b.total())
		}
		b.consistent()
		return done
	}
	b.offers(b.preview("march", f.extraction(), service.ImportReview{}), "[x] 03-06 -100 Shoe Shop like 03-02", "[ ] 03-10 -7 Mystery")
	kept := commit("march", []int64{mystery})
	b.offers(kept, "[ ] 03-06 -100 Shoe Shop like 03-02", "[x] 03-10 -7 Mystery")
	b.shows("03-02 -100 Shoe Shop", "03-06 -100 Shoe Shop")
	b.offers(b.preview("march again", f.extraction(), service.ImportReview{}))
	b.undo(kept)
	b.shows("03-02 -100 Shoe Shop", "03-06 -100 Shoe Shop", "03-10 -7 Mystery")

	none := commit("march", []int64{})
	b.shows("03-02 -100 Shoe Shop", "03-06 -100 Shoe Shop", "03-10 -7 Mystery")
	b.undo(none)

	// Only what the statement leaves out can be left out.
	for _, id := range []int64{b.entry("-100").ID - 1, repeat + 1000} {
		_, err := b.svc.Reviewing(service.ImportReview{LeaveOut: []int64{id}}).ImportStatement(t.Context(), b.uid, b.aid, f.extraction(), false)
		if !errors.Is(err, service.ErrDifferenceChanged) {
			t.Errorf("leaving out %d: %v", id, err)
		}
	}
	// Nobody saw this one.
	ext := f.extraction()
	res, err := b.svc.ImportDocument(t.Context(), b.uid, b.aid, ingestion.Document{Filename: "blind", MIME: "application/pdf", Data: []byte("blind")}, ext, true)
	b.ok(err)
	b.offers(res, "[ ] 03-06 -100 Shoe Shop like 03-02", "[ ] 03-10 -7 Mystery")
	b.shows("03-02 -100 Shoe Shop", "03-06 -100 Shoe Shop", "03-10 -7 Mystery")
}

// The ledger changed after the preview, so the preview does not count.
func TestCardStatement_ChangedSincePreview(t *testing.T) {
	b := newCardBook(t)
	b.bank("2026-03-02 -100 Shoe Shop", "2026-03-06 -100 Shoe Shop")
	f := cardFile{"2026-03-01", "2026-03-31", "-100", []string{"2026-03-02 -100 Shoe Shop"}}
	version := b.preview("march", f.extraction(), service.ImportReview{}).Version
	b.bank("2026-03-08 -100 Shoe Shop")
	_, err := b.svc.Reviewing(service.ImportReview{Version: version}).ImportDocument(t.Context(), b.uid, b.aid, ingestion.Document{Filename: "march", MIME: "application/pdf", Data: []byte("march-synthetic")}, f.extraction(), true)
	if !errors.Is(err, service.ErrDifferenceChanged) {
		t.Errorf("commit after a change: %v", err)
	}
}

// Without proof that every line was read, nothing is selected.
func TestCardStatement_NotVerified(t *testing.T) {
	f := cardFile{"2026-03-01", "2026-03-31", "-100", []string{"2026-03-02 -100 Shoe Shop"}}
	for name, edit := range map[string]func(*ingestion.Extraction){
		"the totals differ":  func(e *ingestion.Extraction) { e.Statement.Summary.Net = "-200" },
		"no totals":          func(e *ingestion.Extraction) { e.Statement.Summary = ingestion.StatementSummary{} },
		"an unreadable line": func(e *ingestion.Extraction) { e.Rows = append(e.Rows, ingestion.NewRow(2, "?", "-5", "Tea", 1)) },
		"of another account": func(e *ingestion.Extraction) {
			e.Statement.Issues = []ingestion.StatementIssue{{Code: "account_mismatch"}}
		},
		"a file of the bank": func(e *ingestion.Extraction) { e.Statement = nil },
	} {
		t.Run(name, func(t *testing.T) {
			b := newCardBook(t)
			b.bank("2026-03-02 -100 Shoe Shop", "2026-03-06 -100 Shoe Shop")
			ext := f.extraction()
			edit(ext)
			done := b.add("march", ext)
			b.offers(done, "[ ] 03-06 -100 Shoe Shop like 03-02")
			if done.NotListed.Verified {
				t.Error("the lines count as proven")
			}
			b.shows("03-02 -100 Shoe Shop", "03-06 -100 Shoe Shop")
		})
	}
}

// Only a card statement says what is not in it.
func TestCardStatement_OnlyCardsAndStatements(t *testing.T) {
	f := cardFile{"2026-03-01", "2026-03-31", "-100", []string{"2026-03-02 -100 Shoe Shop"}}
	both := []string{"2026-03-02 -100 Shoe Shop", "2026-03-06 -100 Shoe Shop"}
	counted := []string{"03-02 -100 Shoe Shop", "03-06 -100 Shoe Shop"}

	b := newStatementBook(t)
	b.bank(both...)
	b.offers(b.add("march", f.extraction()))
	b.shows(counted...)

	b = newCardBook(t)
	b.bank(both...)
	list := f.extraction()
	list.ClosingBalance, list.ClosingBalanceAt = nil, nil
	_, done := previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "list", list, service.ImportReview{})
	b.offers(done)
	b.shows(counted...)
}

// The bank can still drop or change a pending entry.
func TestCardStatement_PendingIsNotCompared(t *testing.T) {
	b := newCardBook(t)
	b.bank("2026-03-02 -100 Shoe Shop", "2026-03-06 -100 Shoe Shop")
	b.ok(b.db.Model(&model.Transaction{}).Where("id = ?", b.entry("-100").ID).Updates(map[string]any{"pending": true, "updated_at": time.Now()}).Error)
	f := cardFile{"2026-03-01", "2026-03-31", "-100", []string{"2026-03-02 -100 Shoe Shop"}}
	b.offers(b.preview("march", f.extraction(), service.ImportReview{}))
}
