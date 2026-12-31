package service_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

const historyCSV = "Date,Amount,Description\n2026-05-15,-4.50,Coffee\n2026-05-16,2000.00,Paycheck\n"

func csvDoc(name, csv string) ingestion.Document {
	return ingestion.Document{Filename: name, MIME: "text/csv", Data: []byte(csv)}
}

func TestImportDocument_PreviewWritesNoHistory(t *testing.T) {
	svc, userID, accountID, _ := newImportSvc(t)
	ctx := context.Background()
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, csvDoc("may.csv", historyCSV), mustExtract(t, historyCSV), false, nil); err != nil {
		t.Fatalf("preview: %v", err)
	}
	h, err := svc.ListImportHistory(ctx, userID, accountID)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(h) != 0 {
		t.Fatalf("preview recorded %d history rows, want 0", len(h))
	}
}

func TestImportDocument_CommitRecordsHistoryAndFlagsReupload(t *testing.T) {
	svc, userID, accountID, _ := newImportSvc(t)
	ctx := context.Background()
	doc := csvDoc("may.csv", historyCSV)

	res, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, doc, mustExtract(t, historyCSV), true, nil)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if res.InsertedCount != 2 {
		t.Errorf("first import = %+v", res)
	}
	h, err := svc.ListImportHistory(ctx, userID, accountID)
	if err != nil || len(h) != 1 {
		t.Fatalf("history len=%d err=%v, want 1", len(h), err)
	}
	e := h[0]
	if e.FileName != "may.csv" || e.RowsImported != 2 || e.RowsDuplicate != 0 || e.RowsTotal != 2 {
		t.Errorf("entry = %+v", e)
	}
	if e.Reconciled != nil {
		t.Errorf("csv has no statement total; reconciled = %v, want nil", *e.Reconciled)
	}
	if e.RowSum != "1995.5" {
		t.Errorf("row_sum = %q, want 1995.5", e.RowSum)
	}

	// Same bytes again: the upload names the prior import; a commit in spite of it
	// adds a second history row showing 2 duplicates, zero new (row dedup backstop).
	_, _, err = svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, nil, "", false)
	var dup *service.DuplicateStatementError
	if !errors.As(err, &dup) || dup.Prior.JobID != e.JobID || dup.Prior.FileName != "may.csv" {
		t.Errorf("second upload = %v, want prior job %d", err, e.JobID)
	}
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, doc, mustExtract(t, historyCSV), true, nil); err != nil {
		t.Fatalf("re-commit: %v", err)
	}
	h, _ = svc.ListImportHistory(ctx, userID, accountID)
	if len(h) != 2 || h[0].RowsImported != 0 || h[0].RowsDuplicate != 2 {
		t.Errorf("history after re-commit = %+v", h)
	}
}

func TestListImportHistory_RejectsForeignAccount(t *testing.T) {
	svc, _, accountID, g := newImportSvc(t)
	other := seedTestUser(t, g)
	if _, err := svc.ListImportHistory(context.Background(), other, accountID); !errors.Is(err, service.ErrAccountNotFound) {
		t.Fatalf("foreign history err = %v, want ErrAccountNotFound", err)
	}
}

func TestStage_DuplicateStopsBeforeEgress(t *testing.T) {
	svc, userID, accountID, _ := newImportSvc(t)
	ctx := context.Background()
	now := time.Now()
	ext := &ingestion.Extraction{
		Source:    "pdf",
		DocTotals: []string{"100.00"},
		Rows:      []ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.96)},
	}
	view := stagedDocument(t, svc, userID, accountID, pdfDoc(), ext, false)
	commitStatement(t, svc, userID, view)

	// The same file is recognized before anything is sent.
	_, _, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, pdfDoc(), &now, "cfg-v1", false)
	var dup *service.DuplicateStatementError
	if !errors.As(err, &dup) || dup.Prior.JobID != view.ID {
		t.Fatalf("err = %v, want DuplicateStatementError for job %d", err, view.ID)
	}
	if again := stagedDocument(t, svc, userID, accountID, pdfDoc(), ext, true); again.Preview.DuplicateCount != 1 {
		t.Errorf("explicit second reading = %+v, want its row marked duplicate", again.Preview)
	}

	// Committed history records the doc-total mismatch (|-4.50| != 100.00).
	h, _ := svc.ListImportHistory(ctx, userID, accountID)
	if len(h) != 1 || h[0].Reconciled == nil || *h[0].Reconciled || h[0].Difference != "95.5" {
		t.Errorf("history = %+v, want 1 entry mismatch diff 95.5", h)
	}
}

// Overlay 3: a PDF with bytes before its header is imported from its own bytes
// and the same file chosen again is still recognized as a duplicate.
func TestStage_DuplicateRecognizesPDFWithLeadingBytes(t *testing.T) {
	svc, userID, accountID, _ := newImportSvc(t)
	ctx := context.Background()
	now := time.Now()
	data := []byte("\r\n%PDF-1.4 synthetic prefixed duplicate")
	doc := ingestion.Document{Filename: "prefixed.pdf", MIME: "application/pdf", Data: data}
	ext := &ingestion.Extraction{
		Source:    "pdf",
		DocTotals: []string{"-4.50"},
		Rows:      []ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.96)},
	}
	view := stagedDocument(t, svc, userID, accountID, doc, ext, false)
	wantHash := sha256.Sum256(data)
	if view.ContentHash != fmt.Sprintf("%x", wantHash) {
		t.Fatalf("content hash = %q, want hash of the original bytes %x", view.ContentHash, wantHash)
	}
	commitStatement(t, svc, userID, view)

	_, _, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, &now, "cfg-v1", false)
	var dup *service.DuplicateStatementError
	if !errors.As(err, &dup) || dup.Prior.JobID != view.ID {
		t.Fatalf("second upload err = %v, want DuplicateStatementError for job %d", err, view.ID)
	}
}

func TestUndoImport_RemovesOnlyThatImportsRowsAndAllowsReimport(t *testing.T) {
	svc, userID, accountID, g := newImportSvc(t)
	ctx := context.Background()
	const csvA = "Date,Amount,Description\n2026-05-15,-4.50,Coffee\n2026-05-16,2000.00,Paycheck\n"
	const csvB = "Date,Amount,Description\n2026-06-01,-10.00,Lunch\n"

	if _, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, csvDoc("a.csv", csvA), mustExtract(t, csvA), true, nil); err != nil {
		t.Fatalf("import A: %v", err)
	}
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, csvDoc("b.csv", csvB), mustExtract(t, csvB), true, nil); err != nil {
		t.Fatalf("import B: %v", err)
	}
	h, err := svc.ListImportHistory(ctx, userID, accountID)
	if err != nil || len(h) != 2 || !h[0].CanUndo || !h[1].CanUndo {
		t.Fatalf("history = %+v err=%v, want 2 undoable entries", h, err)
	}
	jobA := h[1].JobID

	entry, err := svc.UndoImport(ctx, userID, jobA)
	if err != nil {
		t.Fatalf("undo A: %v", err)
	}
	if entry.UndoneAt == nil || entry.RowsUndone != 2 || entry.CanUndo {
		t.Errorf("undo entry = %+v, want undone with 2 rows removed", entry)
	}
	var live int64
	g.Model(&model.Transaction{}).Where("account_id = ?", accountID).Count(&live)
	if live != 1 {
		t.Errorf("live rows after undo = %d, want 1 (import B untouched)", live)
	}

	// Second undo is refused; the duplicate-statement guard no longer sees A.
	if _, err := svc.UndoImport(ctx, userID, jobA); !errors.Is(err, service.ErrImportNotUndoable) {
		t.Errorf("repeat undo err = %v, want ErrImportNotUndoable", err)
	}
	job, _, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, csvDoc("a.csv", csvA), nil, "", false)
	if err != nil {
		t.Fatalf("upload after undo: %v, want no duplicate", err)
	}
	if err := svc.FailImportJob(ctx, userID, job.ID, "failed", "", ""); err != nil {
		t.Fatal(err)
	}
	re, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, csvDoc("a.csv", csvA), mustExtract(t, csvA), true, nil)
	if err != nil || re.InsertedCount != 2 {
		t.Fatalf("re-import inserted=%v err=%v, want 2", re, err)
	}
}

func TestUndoImport_RejectsForeignUser(t *testing.T) {
	svc, userID, accountID, g := newImportSvc(t)
	ctx := context.Background()
	if _, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, csvDoc("a.csv", historyCSV), mustExtract(t, historyCSV), true, nil); err != nil {
		t.Fatalf("import: %v", err)
	}
	h, _ := svc.ListImportHistory(ctx, userID, accountID)
	other := seedTestUser(t, g)
	if _, err := svc.UndoImport(ctx, other, h[0].JobID); !errors.Is(err, service.ErrImportJobNotFound) {
		t.Errorf("foreign user err = %v, want ErrImportJobNotFound", err)
	}
	var live int64
	g.Model(&model.Transaction{}).Where("account_id = ?", accountID).Count(&live)
	if live != 2 {
		t.Errorf("rows after rejected undo = %d, want 2", live)
	}
}
