package service_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func lineDay(t *testing.T, day string) time.Time {
	t.Helper()
	d, err := time.Parse(time.DateOnly, day)
	if err != nil {
		t.Fatalf("parse day %q: %v", day, err)
	}
	return d
}

func postedRow(t *testing.T, line int, day, posted, amount, description string) ingestion.ParsedRow {
	t.Helper()
	row := ingestion.NewRow(line, day, amount, description, 1)
	if posted != "" {
		row.PostedDate = lineDay(t, posted)
	}
	return row
}

func pdfRows(rows ...ingestion.ParsedRow) *ingestion.Extraction {
	return &ingestion.Extraction{Source: "pdf", Rows: rows}
}

func bookOpening(t *testing.T, b *statementBook, day, amount string) *model.Transaction {
	t.Helper()
	return mkTxn(t, b.db, b.uid, b.aid, withDescription("Opening balance"), func(tx *model.Transaction) {
		tx.AssetID = b.asset
		tx.Kind = model.KindOpeningBalance
		tx.Source = "system"
		tx.Amount = decimal.RequireFromString(amount)
		tx.TransactionDate = lineDay(t, day)
	})
}

func bookFlow(t *testing.T, b *statementBook, day, amount, description, posted string) *model.Transaction {
	t.Helper()
	var pd *time.Time
	if posted != "" {
		d := lineDay(t, posted)
		pd = &d
	}
	return mkTxn(t, b.db, b.uid, b.aid, withDescription(description), func(tx *model.Transaction) {
		tx.AssetID = b.asset
		tx.Kind = model.KindFlow
		tx.Source = "csv"
		tx.Amount = decimal.RequireFromString(amount)
		tx.TransactionDate = lineDay(t, day)
		tx.PostedDate = pd
	})
}

func commitImportedFile(t *testing.T, b *statementBook, name string, ext *ingestion.Extraction, preview *service.ImportResult) *service.ImportResult {
	t.Helper()
	return importAutoLinkFile(t, b.svc, b.uid, b.aid, name, name+"-synthetic", ext, true, service.ImportReview{Version: preview.Version})
}

func liveFlows(t *testing.T, b *statementBook) int64 {
	t.Helper()
	var n int64
	if err := b.db.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND deleted_at IS NULL", b.aid, model.KindFlow).Count(&n).Error; err != nil {
		t.Fatalf("count flows: %v", err)
	}
	return n
}

func openingSum(t *testing.T, b *statementBook) decimal.Decimal {
	t.Helper()
	var sum decimal.Decimal
	if err := b.db.Raw("SELECT COALESCE(SUM(amount), 0) FROM transactions WHERE account_id = ? AND kind = ? AND deleted_at IS NULL", b.aid, model.KindOpeningBalance).Scan(&sum).Error; err != nil {
		t.Fatalf("sum openings: %v", err)
	}
	return sum
}

func positionQuantity(t *testing.T, b *statementBook) decimal.Decimal {
	t.Helper()
	var pos model.Position
	if err := b.db.Where("account_id = ? AND asset_id = ?", b.aid, b.asset).Limit(1).Find(&pos).Error; err != nil {
		t.Fatalf("load position: %v", err)
	}
	return pos.Quantity
}

func rowAtLine(t *testing.T, res *service.ImportResult, line int) service.ImportRowResult {
	t.Helper()
	for _, r := range res.Rows {
		if r.Line == line {
			return r
		}
	}
	t.Fatalf("row line %d not in %+v", line, res.Rows)
	return service.ImportRowResult{}
}

func transferBook(t *testing.T) (*statementBook, *model.Transaction) {
	t.Helper()
	b := newStatementBook(t)
	return b, bookOpening(t, b, "2026-06-01", "1000.00")
}

func TestStatementImport_LinePostedDayMatchesExistingEntry(t *testing.T) {
	const (
		saturday = "2026-06-06"
		monday   = "2026-06-08"
		amount   = "-250.00"
		desc     = "Transfer to savings"
		csv      = "Date,Description,Amount\n" + monday + "," + desc + "," + amount + "\n"
	)
	assertBalances := func(t *testing.T, b *statementBook, opening, total, position decimal.Decimal) {
		t.Helper()
		if got := openingSum(t, b); !got.Equal(opening) {
			t.Errorf("opening balance = %s, want %s", got, opening)
		}
		if got := b.total(); !got.Equal(total) {
			t.Errorf("current balance = %s, want %s", got, total)
		}
		if got := positionQuantity(t, b); !got.Equal(position) {
			t.Errorf("position = %s, want %s", got, position)
		}
	}

	t.Run("csv then pdf", func(t *testing.T) {
		b, _ := transferBook(t)
		first := b.add("statement.csv", mustExtract(t, csv))
		if first.InsertedCount != 1 || first.DuplicateCount != 0 {
			t.Fatalf("csv import inserted=%d duplicate=%d, want 1/0", first.InsertedCount, first.DuplicateCount)
		}
		var existingID int64
		if err := b.db.Model(&model.Transaction{}).Where("account_id = ? AND kind = ?", b.aid, model.KindFlow).Select("id").Scan(&existingID).Error; err != nil {
			t.Fatal(err)
		}
		opening, total, position := openingSum(t, b), b.total(), positionQuantity(t, b)
		if !total.Equal(decimal.RequireFromString("750")) || !position.Equal(total) {
			t.Fatalf("after csv balance=%s position=%s, want 750/750", total, position)
		}

		ext := pdfRows(postedRow(t, 1, saturday, monday, amount, desc))
		preview := b.preview("statement.pdf", ext, service.ImportReview{})
		if preview.NewCount != 0 || preview.DuplicateCount != 1 || preview.InsertedCount != 0 {
			t.Fatalf("pdf preview new=%d duplicate=%d inserted=%d, want 0/1/0", preview.NewCount, preview.DuplicateCount, preview.InsertedCount)
		}
		row := rowAtLine(t, preview, 1)
		if row.Status != service.ImportDuplicate || row.Match != existingID {
			t.Fatalf("pdf preview row = %+v, want duplicate of %d", row, existingID)
		}

		saved := commitImportedFile(t, b, "statement.pdf", ext, preview)
		if saved.InsertedCount != 0 || saved.NewCount != 0 || saved.DuplicateCount != 1 {
			t.Fatalf("pdf save inserted=%d new=%d duplicate=%d, want 0/0/1", saved.InsertedCount, saved.NewCount, saved.DuplicateCount)
		}
		if got := liveFlows(t, b); got != 1 {
			t.Fatalf("flows after pdf save = %d, want 1", got)
		}
		assertBalances(t, b, opening, total, position)
		b.consistent()
	})

	t.Run("pdf then csv", func(t *testing.T) {
		b, _ := transferBook(t)
		ext := pdfRows(postedRow(t, 1, saturday, monday, amount, desc))
		preview := b.preview("statement.pdf", ext, service.ImportReview{})
		if preview.NewCount != 1 || preview.DuplicateCount != 0 {
			t.Fatalf("pdf preview new=%d duplicate=%d, want 1/0", preview.NewCount, preview.DuplicateCount)
		}
		saved := commitImportedFile(t, b, "statement.pdf", ext, preview)
		if saved.InsertedCount != 1 {
			t.Fatalf("pdf save inserted=%d, want 1", saved.InsertedCount)
		}
		var existingID int64
		if err := b.db.Model(&model.Transaction{}).Where("account_id = ? AND kind = ?", b.aid, model.KindFlow).Select("id").Scan(&existingID).Error; err != nil {
			t.Fatal(err)
		}
		if got := liveFlows(t, b); got != 1 {
			t.Fatalf("flows after pdf = %d, want 1", got)
		}
		opening, total, position := openingSum(t, b), b.total(), positionQuantity(t, b)
		if !total.Equal(decimal.RequireFromString("750")) || !position.Equal(total) {
			t.Fatalf("after pdf balance=%s position=%s, want 750/750", total, position)
		}

		csvExt := mustExtract(t, csv)
		csvPreview := b.preview("statement.csv", csvExt, service.ImportReview{})
		if csvPreview.NewCount != 0 || csvPreview.DuplicateCount != 1 || csvPreview.InsertedCount != 0 {
			t.Fatalf("csv preview new=%d duplicate=%d inserted=%d, want 0/1/0", csvPreview.NewCount, csvPreview.DuplicateCount, csvPreview.InsertedCount)
		}
		if row := rowAtLine(t, csvPreview, 2); row.Status != service.ImportDuplicate || row.Match != existingID {
			t.Fatalf("csv preview row = %+v, want duplicate of %d", row, existingID)
		}
		csvSaved := commitImportedFile(t, b, "statement.csv", csvExt, csvPreview)
		if csvSaved.InsertedCount != 0 || csvSaved.DuplicateCount != 1 {
			t.Fatalf("csv save inserted=%d duplicate=%d, want 0/1", csvSaved.InsertedCount, csvSaved.DuplicateCount)
		}
		if got := liveFlows(t, b); got != 1 {
			t.Fatalf("flows after csv save = %d, want 1", got)
		}
		assertBalances(t, b, opening, total, position)
		b.consistent()
	})
}

func TestStatementImport_TwoSameAmountFlowsPairEachDay(t *testing.T) {
	for _, tc := range []struct {
		name  string
		order []string
	}{
		{"saturday entered first", []string{"2026-06-06", "2026-06-08"}},
		{"monday entered first", []string{"2026-06-08", "2026-06-06"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := newStatementBook(t)
			entries := map[string]*model.Transaction{}
			for _, day := range tc.order {
				entries[day] = bookFlow(t, b, day, "-75.00", "Transfer to savings", "")
			}
			ext := pdfRows(
				postedRow(t, 1, "2026-06-06", "2026-06-08", "-75.00", "Transfer to savings"),
				postedRow(t, 2, "2026-06-08", "2026-06-08", "-75.00", "Transfer to savings"),
			)
			preview := b.preview("statement.pdf", ext, service.ImportReview{})
			if preview.NewCount != 0 || preview.DuplicateCount != 2 || preview.InsertedCount != 0 {
				t.Fatalf("preview new=%d duplicate=%d inserted=%d, want 0/2/0", preview.NewCount, preview.DuplicateCount, preview.InsertedCount)
			}
			if got := rowAtLine(t, preview, 1).Match; got != entries["2026-06-06"].ID {
				t.Errorf("saturday line matched %d, want %d", got, entries["2026-06-06"].ID)
			}
			if got := rowAtLine(t, preview, 2).Match; got != entries["2026-06-08"].ID {
				t.Errorf("monday line matched %d, want %d", got, entries["2026-06-08"].ID)
			}
			saved := commitImportedFile(t, b, "statement.pdf", ext, preview)
			if saved.InsertedCount != 0 {
				t.Fatalf("save inserted=%d, want 0", saved.InsertedCount)
			}
			if got := liveFlows(t, b); got != 2 {
				t.Fatalf("flows after save = %d, want 2", got)
			}
		})
	}
}

func TestStatementImport_PostedDayMatchesOnlyItsOwnDay(t *testing.T) {
	b := newStatementBook(t)
	monday := bookFlow(t, b, "2026-06-08", "-75.00", "Transfer to savings", "")
	ext := pdfRows(
		postedRow(t, 1, "2026-06-06", "2026-06-06", "-75.00", "Transfer to savings"),
		postedRow(t, 2, "2026-06-08", "2026-06-08", "-75.00", "Transfer to savings"),
	)
	preview := b.preview("statement.pdf", ext, service.ImportReview{})
	if preview.NewCount != 1 || preview.DuplicateCount != 1 {
		t.Fatalf("preview new=%d duplicate=%d, want 1/1", preview.NewCount, preview.DuplicateCount)
	}
	if row := rowAtLine(t, preview, 1); row.Status != service.ImportNew {
		t.Errorf("saturday row = %+v, want new", row)
	}
	if row := rowAtLine(t, preview, 2); row.Status != service.ImportDuplicate || row.Match != monday.ID {
		t.Errorf("monday row = %+v, want duplicate of %d", row, monday.ID)
	}
	saved := commitImportedFile(t, b, "statement.pdf", ext, preview)
	if saved.InsertedCount != 1 {
		t.Fatalf("save inserted=%d, want 1", saved.InsertedCount)
	}
	if got := liveFlows(t, b); got != 2 {
		t.Fatalf("flows after save = %d, want 2", got)
	}
}

func TestStatementImport_DaysDifferingOnBothSidesStayNew(t *testing.T) {
	b := newStatementBook(t)
	bookFlow(t, b, "2026-06-08", "-75.00", "Transfer to savings", "2026-06-09")
	ext := pdfRows(postedRow(t, 1, "2026-06-10", "2026-06-11", "-75.00", "Transfer to savings"))
	preview := b.preview("statement.pdf", ext, service.ImportReview{})
	if preview.NewCount != 1 || preview.DuplicateCount != 0 {
		t.Fatalf("preview new=%d duplicate=%d, want 1/0", preview.NewCount, preview.DuplicateCount)
	}
	saved := commitImportedFile(t, b, "statement.pdf", ext, preview)
	if saved.InsertedCount != 1 {
		t.Fatalf("save inserted=%d, want 1", saved.InsertedCount)
	}
	if got := liveFlows(t, b); got != 2 {
		t.Fatalf("flows after save = %d, want 2", got)
	}
}

func TestStatementImport_PairingPrefersNameThenExactDays(t *testing.T) {
	t.Run("same name prefers exact days", func(t *testing.T) {
		b := newStatementBook(t)
		oneDay := bookFlow(t, b, "2026-06-08", "-75.00", "Transfer", "")
		exact := bookFlow(t, b, "2026-06-06", "-75.00", "Transfer", "2026-06-08")
		ext := pdfRows(postedRow(t, 1, "2026-06-06", "2026-06-08", "-75.00", "Transfer"))
		preview := b.preview("statement.pdf", ext, service.ImportReview{})
		if preview.NewCount != 0 || preview.DuplicateCount != 1 {
			t.Fatalf("preview new=%d duplicate=%d, want 0/1", preview.NewCount, preview.DuplicateCount)
		}
		if got := rowAtLine(t, preview, 1).Match; got != exact.ID {
			t.Fatalf("line matched %d (one-day entry %d), want exact-day entry %d", got, oneDay.ID, exact.ID)
		}
	})

	t.Run("closer name wins over exact days", func(t *testing.T) {
		b := newStatementBook(t)
		exactOther := bookFlow(t, b, "2026-06-06", "-75.00", "Savings transfer", "2026-06-08")
		closer := bookFlow(t, b, "2026-06-08", "-75.00", "Transfer to savings", "")
		ext := pdfRows(postedRow(t, 1, "2026-06-06", "2026-06-08", "-75.00", "Transfer to savings"))
		preview := b.preview("statement.pdf", ext, service.ImportReview{})
		if preview.NewCount != 0 || preview.DuplicateCount != 1 {
			t.Fatalf("preview new=%d duplicate=%d, want 0/1", preview.NewCount, preview.DuplicateCount)
		}
		if got := rowAtLine(t, preview, 1).Match; got != closer.ID {
			t.Fatalf("line matched %d (exact-day entry %d), want closer-name entry %d", got, exactOther.ID, closer.ID)
		}
	})

	t.Run("one entry pairs one line", func(t *testing.T) {
		b := newStatementBook(t)
		entry := bookFlow(t, b, "2026-06-08", "-75.00", "Transfer to savings", "")
		ext := pdfRows(
			postedRow(t, 1, "2026-06-08", "2026-06-08", "-75.00", "Transfer to savings"),
			postedRow(t, 2, "2026-06-08", "2026-06-08", "-75.00", "Transfer to savings"),
		)
		preview := b.preview("statement.pdf", ext, service.ImportReview{})
		if preview.NewCount != 1 || preview.DuplicateCount != 1 {
			t.Fatalf("preview new=%d duplicate=%d, want 1/1", preview.NewCount, preview.DuplicateCount)
		}
		if row := rowAtLine(t, preview, 1); row.Status != service.ImportDuplicate || row.Match != entry.ID {
			t.Errorf("first row = %+v, want duplicate of %d", row, entry.ID)
		}
		if row := rowAtLine(t, preview, 2); row.Status != service.ImportNew {
			t.Errorf("second row = %+v, want new", row)
		}
		saved := commitImportedFile(t, b, "statement.pdf", ext, preview)
		if saved.InsertedCount != 1 || liveFlows(t, b) != 2 {
			t.Fatalf("save inserted=%d flows=%d, want 1/2", saved.InsertedCount, liveFlows(t, b))
		}
	})
}

func TestStatementImport_OldDuplicateStaysAndStalePreviewRefreshes(t *testing.T) {
	t.Run("existing duplicates are not deleted", func(t *testing.T) {
		b := newStatementBook(t)
		first := bookFlow(t, b, "2026-06-08", "-75.00", "Transfer to savings", "")
		second := bookFlow(t, b, "2026-06-08", "-75.00", "Transfer to savings", "")
		ext := pdfRows(postedRow(t, 1, "2026-06-08", "2026-06-08", "-75.00", "Transfer to savings"))
		preview := b.preview("statement.pdf", ext, service.ImportReview{})
		if preview.NewCount != 0 || preview.DuplicateCount != 1 {
			t.Fatalf("preview new=%d duplicate=%d, want 0/1", preview.NewCount, preview.DuplicateCount)
		}
		saved := commitImportedFile(t, b, "statement.pdf", ext, preview)
		if saved.InsertedCount != 0 || liveFlows(t, b) != 2 {
			t.Fatalf("save inserted=%d flows=%d, want 0/2", saved.InsertedCount, liveFlows(t, b))
		}
		for _, id := range []int64{first.ID, second.ID} {
			var n int64
			if err := b.db.Model(&model.Transaction{}).Where("id = ? AND deleted_at IS NULL", id).Count(&n).Error; err != nil || n != 1 {
				t.Errorf("existing entry %d count=%d err=%v, want kept", id, n, err)
			}
		}
	})

	t.Run("stale preview asks to refresh and does not add a row", func(t *testing.T) {
		b := newStatementBook(t)
		ext := pdfRows(postedRow(t, 1, "2026-06-06", "2026-06-08", "-250.00", "Transfer to savings"))
		view := stagedStatement(t, b.svc, b.uid, b.aid, ext)
		if view.Preview.NewCount != 1 || view.Preview.DuplicateCount != 0 {
			t.Fatalf("initial preview new=%d duplicate=%d, want 1/0", view.Preview.NewCount, view.Preview.DuplicateCount)
		}
		csv := "Date,Description,Amount\n2026-06-08,Transfer to savings,-250.00\n"
		if res := b.add("statement.csv", mustExtract(t, csv)); res.InsertedCount != 1 {
			t.Fatalf("csv insert=%d, want 1", res.InsertedCount)
		}
		_, err := b.svc.Reviewing(service.ImportReview{Version: view.Preview.Version}).CommitJob(t.Context(), b.uid, view.ID, nil)
		if !errors.Is(err, service.ErrDifferenceChanged) {
			t.Fatalf("stale commit err = %v, want ErrDifferenceChanged", err)
		}
		if got := liveFlows(t, b); got != 1 {
			t.Fatalf("flows after stale commit = %d, want 1", got)
		}
		refreshed, err := b.svc.Reviewing(service.ImportReview{Preview: true}).CommitJob(t.Context(), b.uid, view.ID, nil)
		if err != nil {
			t.Fatalf("refresh preview: %v", err)
		}
		if refreshed.NewCount != 0 || refreshed.DuplicateCount != 1 {
			t.Fatalf("refreshed preview new=%d duplicate=%d, want 0/1", refreshed.NewCount, refreshed.DuplicateCount)
		}
		saved, err := b.svc.Reviewing(service.ImportReview{Version: refreshed.Version}).CommitJob(t.Context(), b.uid, view.ID, nil)
		if err != nil {
			t.Fatalf("commit refreshed: %v", err)
		}
		if saved.InsertedCount != 0 || liveFlows(t, b) != 1 {
			t.Fatalf("refreshed save inserted=%d flows=%d, want 0/1", saved.InsertedCount, liveFlows(t, b))
		}
	})
}

func deliverPlaidPosted(t *testing.T, g *gorm.DB, uid, aid int64, id, description, amount, txDay, postedDay string) bool {
	t.Helper()
	var account model.Account
	if err := g.First(&account, aid).Error; err != nil {
		t.Fatal(err)
	}
	posted := lineDay(t, postedDay)
	item := model.PlaidItem{UserID: uid, PlaidItemID: fmt.Sprintf("posted-link-%d", aid), AccessTokenEnc: []byte("x"), Status: "active", LastSyncStatus: "ok"}
	if err := g.Where("plaid_item_id = ?", item.PlaidItemID).FirstOrCreate(&item).Error; err != nil {
		t.Fatal(err)
	}
	desc := description
	row := model.Transaction{
		UserID: uid, AccountID: aid, AssetID: account.PrimaryQuoteAssetID, Kind: model.KindFlow,
		Amount: decimal.RequireFromString(amount), Description: &desc, TransactionDate: lineDay(t, txDay), PostedDate: &posted,
		Source: "plaid",
	}
	now := time.Now().UTC()
	rec := model.SourceRecord{
		UserID: uid, AccountID: &aid, PlaidItemID: &item.ID, Source: model.SourcePlaid, SourceKey: id, Digest: description,
		Product: "bank", Event: "added", BookedDate: txDay, FirstSeenAt: now, LastSeenAt: now,
	}
	held, err := service.ReviewProviderActivity(t.Context(), g, &rec, &row, nil, nil, false)
	if err != nil {
		t.Fatalf("review provider activity: %v", err)
	}
	if held == nil {
		if err := g.Create(&row).Error; err != nil {
			t.Fatalf("insert provider row: %v", err)
		}
		rec.Current, rec.Outcome, rec.TransactionID = true, model.SourceBooked, &row.ID
	}
	original, err := json.Marshal(held)
	if err != nil {
		t.Fatal(err)
	}
	if err := sources.New(g).Save(t.Context(), &rec, sources.Saved{Original: string(original)}); err != nil {
		t.Fatal(err)
	}
	return held != nil
}

func TestStatementImport_BankSyncMatchesByPostedDay(t *testing.T) {
	b := newStatementBook(t)
	csv := "Date,Description,Amount\n2026-06-08,Transfer to savings,-250.00\n"
	if res := b.add("statement.csv", mustExtract(t, csv)); res.InsertedCount != 1 {
		t.Fatalf("csv insert=%d, want 1", res.InsertedCount)
	}
	if !deliverPlaidPosted(t, b.db, b.uid, b.aid, "posted-1", "Transfer to savings", "-250.00", "2026-06-06", "2026-06-08") {
		t.Fatal("provider row dated Saturday with posted day Monday did not link to the Monday entry")
	}
	if got := liveFlows(t, b); got != 1 {
		t.Fatalf("flows after bank sync = %d, want 1", got)
	}
}

func TestStatementImport_UndoKeepsCsvAndReimportMatches(t *testing.T) {
	b := newStatementBook(t)
	csv := "Date,Description,Amount\n2026-06-08,Transfer to savings,-250.00\n"
	if res := b.add("statement.csv", mustExtract(t, csv)); res.InsertedCount != 1 {
		t.Fatalf("csv insert=%d, want 1", res.InsertedCount)
	}
	ext := pdfRows(
		postedRow(t, 1, "2026-06-06", "2026-06-08", "-250.00", "Transfer to savings"),
		postedRow(t, 2, "2026-06-10", "", "-40.00", "Corner Cafe"),
	)
	preview := b.preview("statement.pdf", ext, service.ImportReview{})
	if preview.NewCount != 1 || preview.DuplicateCount != 1 {
		t.Fatalf("pdf preview new=%d duplicate=%d, want 1/1", preview.NewCount, preview.DuplicateCount)
	}
	saved := commitImportedFile(t, b, "statement.pdf", ext, preview)
	if saved.InsertedCount != 1 || liveFlows(t, b) != 2 {
		t.Fatalf("pdf save inserted=%d flows=%d, want 1/2", saved.InsertedCount, liveFlows(t, b))
	}
	b.undo(saved)
	if got := liveFlows(t, b); got != 1 {
		t.Fatalf("flows after undo = %d, want 1", got)
	}
	again := b.preview("statement.pdf", ext, service.ImportReview{})
	if again.NewCount != 1 || again.DuplicateCount != 1 || again.InsertedCount != 0 {
		t.Fatalf("reimport preview new=%d duplicate=%d inserted=%d, want 1/1/0", again.NewCount, again.DuplicateCount, again.InsertedCount)
	}
	if row := rowAtLine(t, again, 1); row.Status != service.ImportDuplicate {
		t.Errorf("reimport transfer row = %+v, want duplicate", row)
	}
	reimported := commitImportedFile(t, b, "statement.pdf", ext, again)
	if reimported.InsertedCount != 1 || liveFlows(t, b) != 2 {
		t.Fatalf("reimport save inserted=%d flows=%d, want 1/2", reimported.InsertedCount, liveFlows(t, b))
	}
}
