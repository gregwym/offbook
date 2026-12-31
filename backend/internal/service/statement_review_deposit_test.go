package service_test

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

// ledgerFlows writes ledger rows into the book as a CSV without balances, like
// the bank feed before the statement is imported.
func (b *statementBook) ledgerFlows(name string, rows ...string) {
	b.Helper()
	var out []string
	for _, line := range rows {
		part := strings.SplitN(line, " ", 3)
		out = append(out, fmt.Sprintf("%s,%s,%s", part[0], part[2], part[1]))
	}
	b.add(name, mustExtract(b.T, "Date,Description,Amount\n"+strings.Join(out, "\n")+"\n"))
}

func (b *statementBook) adjustmentCount() (n int64) {
	b.Helper()
	b.ok(b.db.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND deleted_at IS NULL", b.aid, model.KindAdjustment).Count(&n).Error)
	return n
}

// 1. A ledger entry mid-period that the printed statement omits is listed,
// selected by default, and removed on save without an adjustment; undo brings
// it back.
func TestDepositStatement_ListsAndLeavesOutUnlisted(t *testing.T) {
	b := newStatementBook(t)
	b.ledgerFlows("ledger.csv",
		"2026-02-05 -100 Grocer", "2026-02-15 -50 Coffee", "2026-02-20 200 Pay")
	extra := b.entry("-50")
	if extra.ID == 0 {
		t.Fatal("no extra entry")
	}
	ext := printedBank("2026-02-01", "2026-02-28", "1000.00", "1100.00", "2026-02-05 -100.00 Grocer", "2026-02-20 200.00 Pay")
	preview := b.preview("feb", ext, service.ImportReview{})
	if preview.NotListed == nil || !preview.NotListed.Verified {
		t.Fatalf("not listed = %+v, want verified", preview.NotListed)
	}
	b.offers(preview, "[x] 02-15 -50 Coffee")
	// Preview balance already leaves it out: opening 1000 + rows 100 = 1100.
	if got := preview.Balance.After; !got.Equal(decimal.RequireFromString("1100")) {
		t.Errorf("preview after = %s, want 1100", got)
	}
	if len(preview.Balance.Differences) != 0 {
		t.Errorf("preview differences = %+v, want none", preview.Balance.Differences)
	}
	done := b.add("feb", ext)
	b.offers(done, "[x] 02-15 -50 Coffee")
	if n := b.adjustmentCount(); n != 0 {
		t.Errorf("%d adjustments, want none", n)
	}
	if got := b.total(); !got.Equal(decimal.RequireFromString("1100")) {
		t.Errorf("total = %s, want 1100", got)
	}
	if got := b.openingRow().Amount; !got.Equal(decimal.RequireFromString("1000")) {
		t.Errorf("opening = %s, want 1000", got)
	}
	if d := b.report().StatementDifferences; len(d) != 0 {
		t.Errorf("statement differences = %+v, want none", d)
	}
	b.undo(done)
	if back := b.entry("-50"); back.ID != extra.ID || back.DeletedBy != nil || back.DeletedAt.Valid {
		t.Errorf("unlisted entry after undo = %+v", back)
	}
	if got := b.total(); !got.Equal(decimal.RequireFromString("50")) {
		t.Errorf("total after undo = %s, want 50", got)
	}
}

// 2. When the owner keeps the entry, it stays and the difference is recorded
// as an adjustment and shown.
func TestDepositStatement_KeptUnlistedShowsDifference(t *testing.T) {
	b := newStatementBook(t)
	b.ledgerFlows("ledger.csv",
		"2026-02-05 -100 Grocer", "2026-02-15 -50 Coffee", "2026-02-20 200 Pay")
	ext := printedBank("2026-02-01", "2026-02-28", "1000.00", "1100.00", "2026-02-05 -100.00 Grocer", "2026-02-20 200.00 Pay")
	preview := b.preview("feb", ext, service.ImportReview{LeaveOut: []int64{}})
	b.offers(preview, "[ ] 02-15 -50 Coffee")
	if len(preview.Balance.Differences) != 1 || !preview.Balance.Differences[0].Difference.Equal(decimal.RequireFromString("50")) ||
		preview.Balance.Differences[0].Day.Format(time.DateOnly) != "2026-02-28" {
		t.Errorf("preview differences = %+v, want 50 on 2026-02-28", preview.Balance.Differences)
	}
	previewAndCommitAutoLink(t, b.svc, b.uid, b.aid, "feb", ext, service.ImportReview{LeaveOut: []int64{}})
	b.consistent()
	var counted []string
	var rows []model.Transaction
	b.ok(b.db.Where("account_id = ? AND kind = ? AND deleted_at IS NULL", b.aid, model.KindFlow).Order("transaction_date, id").Find(&rows).Error)
	for _, r := range rows {
		counted = append(counted, fmt.Sprintf("%s %s %s", r.TransactionDate.Format("01-02"), r.Amount, *r.Description))
	}
	if !slices.Contains(counted, "02-15 -50 Coffee") {
		t.Errorf("kept entry is missing: %q", counted)
	}
	if n := b.adjustmentCount(); n != 1 {
		t.Errorf("%d adjustments, want one", n)
	}
	if got := b.total(); !got.Equal(decimal.RequireFromString("1100")) {
		t.Errorf("total = %s, want 1100", got)
	}
	d := b.report().StatementDifferences
	if len(d) != 1 || !d[0].Difference.Equal(decimal.RequireFromString("50")) || d[0].Day.Format(time.DateOnly) != "2026-02-28" {
		t.Errorf("statement differences = %+v, want 50 on 2026-02-28", d)
	}
}

// 3. Two real entries of the same amount, both on the statement, stay.
func TestDepositStatement_SameAmountBothListed(t *testing.T) {
	b := newStatementBook(t)
	b.ledgerFlows("ledger.csv", "2026-03-05 -40 Coffee", "2026-03-06 -40 Coffee")
	ext := printedBank("2026-03-01", "2026-03-31", "100.00", "20.00", "2026-03-05 -40.00 Coffee", "2026-03-06 -40.00 Coffee")
	done := b.add("mar", ext)
	b.offers(done)
	b.shows("03-05 -40 Coffee", "03-06 -40 Coffee")
	if done.InsertedCount != 0 || done.DuplicateCount != 2 {
		t.Errorf("new=%d duplicate=%d, want 0 and 2", done.InsertedCount, done.DuplicateCount)
	}
}

// 4. An entry in the last five days is listed and not selected; the next
// statement that lists it matches the same entry and adds nothing.
func TestDepositStatement_LastDaysWaitsForNextStatement(t *testing.T) {
	b := newStatementBook(t)
	b.ledgerFlows("ledger.csv",
		"2026-02-05 -100 Grocer", "2026-02-20 150 Pay", "2026-02-24 -30 Mystery")
	feb := b.preview("feb", printedBank("2026-02-01", "2026-02-28", "1000.00", "1050.00", "2026-02-05 -100.00 Grocer", "2026-02-20 150.00 Pay"), service.ImportReview{})
	b.offers(feb, "[ ] 02-24 -30 Mystery open")
	b.add("feb", printedBank("2026-02-01", "2026-02-28", "1000.00", "1050.00", "2026-02-05 -100.00 Grocer", "2026-02-20 150.00 Pay"))
	if got := b.entry("-30").ID; got == 0 {
		t.Fatal("entry vanished")
	}
	marExt := printedBank("2026-03-01", "2026-03-31", "1050.00", "1020.00", "2026-03-02 -30.00 Mystery")
	preview := b.preview("mar", marExt, service.ImportReview{})
	if len(preview.Rows) != 1 || preview.Rows[0].Status != service.ImportDuplicate || preview.Rows[0].Match == 0 || preview.Rows[0].Restored {
		t.Errorf("march row = %+v, want duplicate of the existing entry", preview.Rows)
	}
	b.offers(preview)
	done := b.add("mar", marExt)
	if done.InsertedCount != 0 {
		t.Errorf("inserted %d, want no new entry", done.InsertedCount)
	}
	var count int64
	b.ok(b.db.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND deleted_at IS NULL", b.aid, model.KindFlow).Count(&count).Error)
	if count != 3 {
		t.Errorf("flows = %d, want 3 (entry counted once)", count)
	}
}

// 5. A statement that does not add up, or prints no opening and closing, only
// lists its unlisted entries and selects nothing.
func TestDepositStatement_UnprovenListsWithoutSelecting(t *testing.T) {
	for name, edit := range map[string]func(*ingestion.Extraction){
		"does not add up": func(e *ingestion.Extraction) {
			e.Statement.Summary.Closing = "1200.00"
			close := decimal.RequireFromString("1200")
			e.ClosingBalance = &close
		},
		"no opening or closing": func(e *ingestion.Extraction) {
			e.Statement.Summary.Opening, e.Statement.Summary.Closing = "", ""
			e.ClosingBalance = nil
		},
		"no closing balance": func(e *ingestion.Extraction) {
			e.Statement.Summary.Closing = ""
			e.ClosingBalance = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newStatementBook(t)
			b.ledgerFlows("ledger.csv",
				"2026-02-05 -100 Grocer", "2026-02-15 -50 Coffee", "2026-02-20 200 Pay")
			ext := printedBank("2026-02-01", "2026-02-28", "1000.00", "1100.00", "2026-02-05 -100.00 Grocer", "2026-02-20 200.00 Pay")
			edit(ext)
			done := b.add("feb", ext)
			if done.NotListed == nil || done.NotListed.Verified {
				t.Fatalf("not listed = %+v, want unverified list", done.NotListed)
			}
			b.offers(done, "[ ] 02-15 -50 Coffee")
			b.shows("02-05 -100 Grocer", "02-15 -50 Coffee", "02-20 200 Pay")
		})
	}
}

// Undoing the CSV import first and the statement second does not bring back
// the entry the statement had left out. The CSV import's undo owns its removal.
func TestDepositStatement_UndoCSVThenStatementDoesNotReviveUnlisted(t *testing.T) {
	b := newStatementBook(t)
	csv := b.add("ledger.csv", mustExtract(t,
		"Date,Description,Amount\n2026-02-05,Grocer,-100.00\n2026-02-15,Coffee,-50.00\n2026-02-20,Pay,200.00\n"))
	extra := b.entry("-50")
	stmt := b.add("feb", printedBank("2026-02-01", "2026-02-28", "1000.00", "1100.00",
		"2026-02-05 -100.00 Grocer", "2026-02-20 200.00 Pay"))
	if gone := b.entry("-50"); !gone.DeletedAt.Valid || gone.DeletedBy == nil || *gone.DeletedBy != model.DeletedByStatement {
		t.Fatalf("unlisted entry before undo = %+v, want set aside by statement", gone)
	}
	b.undo(csv)
	b.undo(stmt)
	got := b.entry("-50")
	if got.ID != extra.ID || !got.DeletedAt.Valid || got.DeletedBy == nil || *got.DeletedBy != model.DeletedByImportUndo {
		t.Errorf("unlisted entry after undoing CSV then statement = %+v, want still gone by import undo", got)
	}
	var live int64
	b.ok(b.db.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND deleted_at IS NULL", b.aid, model.KindFlow).Count(&live).Error)
	if live != 0 {
		t.Errorf("live flows after undoing both imports = %d, want 0", live)
	}
}

// Undoing the CSV import does not take ownership of an entry the owner
// changed or another current source still supports.
func TestDepositStatement_UndoCSVPreservesEditedAndOtherSources(t *testing.T) {
	t.Run("owner edited", func(t *testing.T) {
		b := newStatementBook(t)
		csv := b.add("ledger.csv", mustExtract(t,
			"Date,Description,Amount\n2026-02-05,Grocer,-100.00\n2026-02-15,Coffee,-50.00\n2026-02-20,Pay,200.00\n"))
		extra := b.entry("-50")
		merchant := "Corner Market"
		tags := []string{"weekly"}
		if _, err := b.svc.Update(t.Context(), b.uid, extra.ID, service.UpdateTransactionInput{
			MerchantName: &merchant, Tags: &tags,
		}); err != nil {
			t.Fatal(err)
		}
		stmt := b.add("feb", printedBank("2026-02-01", "2026-02-28", "1000.00", "1100.00",
			"2026-02-05 -100.00 Grocer", "2026-02-20 200.00 Pay"))
		b.undo(csv)
		if got := b.entry("-50"); got.DeletedBy == nil || *got.DeletedBy != model.DeletedByStatement {
			t.Errorf("edited entry after undo CSV = %+v, want still left out by statement", got)
		}
		b.undo(stmt)
		got := b.entry("-50")
		if got.ID != extra.ID || got.DeletedAt.Valid || got.MerchantName == nil || *got.MerchantName != merchant || !slices.Equal([]string(got.Tags), tags) {
			t.Errorf("edited entry after undo statement = %+v, want live with its merchant and tags", got)
		}
	})

	t.Run("other source", func(t *testing.T) {
		b := newStatementBook(t)
		first := b.add("ledger.csv", mustExtract(t,
			"Date,Description,Amount\n2026-02-05,Grocer,-100.00\n2026-02-15,Coffee,-50.00\n2026-02-20,Pay,200.00\n"))
		extra := b.entry("-50")
		second := b.add("other.csv", mustExtract(t, "Date,Description,Amount\n2026-02-15,Coffee,-50.00\n"))
		if second.InsertedCount != 0 || second.DuplicateCount != 1 {
			t.Fatalf("second CSV inserted=%d duplicate=%d, want linked to the existing entry", second.InsertedCount, second.DuplicateCount)
		}
		stmt := b.add("feb", printedBank("2026-02-01", "2026-02-28", "1000.00", "1100.00",
			"2026-02-05 -100.00 Grocer", "2026-02-20 200.00 Pay"))
		b.undo(first)
		if got := b.entry("-50"); got.DeletedBy == nil || *got.DeletedBy != model.DeletedByStatement {
			t.Errorf("supported entry after undo first CSV = %+v, want still left out by statement", got)
		}
		b.undo(stmt)
		if got := b.entry("-50"); got.ID != extra.ID || got.DeletedAt.Valid {
			t.Errorf("supported entry after undo statement = %+v, want live", got)
		}
		b.undo(second)
		if got := b.entry("-50"); !got.DeletedAt.Valid || got.DeletedBy == nil || *got.DeletedBy != model.DeletedByImportUndo {
			t.Errorf("entry after its last source is undone = %+v, want gone by import undo", got)
		}
	})
}

// A matched entry keeps the category, merchant and tags the owner gave it,
// on both checking and savings accounts.
func TestDepositStatement_MatchedEntryKeepsFields(t *testing.T) {
	for _, kind := range []string{"checking", "savings"} {
		t.Run(kind, func(t *testing.T) {
			b := newStatementBook(t)
			b.ok(b.db.Model(&model.Account{}).Where("id = ?", b.aid).Update("account_type", kind).Error)
			b.ledgerFlows("ledger.csv", "2026-02-05 -100 Grocer", "2026-02-20 200 Pay")
			matched := b.entry("-100")
			stamp := time.Now().UnixNano()
			cat := &model.Category{Name: "Deposit Groceries", Slug: fmt.Sprintf("deposit-groceries-%s-%d", kind, stamp)}
			b.ok(b.db.Create(cat).Error)
			t.Cleanup(func() { b.db.Unscoped().Delete(&model.Category{}, cat.ID) })
			merchant := "Corner Market"
			tags := []string{"weekly", "food"}
			if _, err := b.svc.Update(t.Context(), b.uid, matched.ID, service.UpdateTransactionInput{
				CategoryID: &cat.ID, MerchantName: &merchant, Tags: &tags,
			}); err != nil {
				t.Fatal(err)
			}
			b.add("feb", printedBank("2026-02-01", "2026-02-28", "1000.00", "1100.00",
				"2026-02-05 -100.00 Grocer", "2026-02-20 200.00 Pay"))
			var got model.Transaction
			b.ok(b.db.First(&got, matched.ID).Error)
			if got.DeletedAt.Valid {
				t.Errorf("matched entry is deleted: %+v", got)
			}
			if got.CategoryID == nil || *got.CategoryID != cat.ID {
				t.Errorf("category = %v, want %d", got.CategoryID, cat.ID)
			}
			if got.MerchantName == nil || *got.MerchantName != merchant {
				t.Errorf("merchant = %v, want %q", got.MerchantName, merchant)
			}
			if !slices.Equal([]string(got.Tags), tags) {
				t.Errorf("tags = %v, want %v", got.Tags, tags)
			}
		})
	}
}
