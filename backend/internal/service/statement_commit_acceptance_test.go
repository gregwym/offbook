package service_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

var stagedStatementSeq atomic.Int32

// stagedStatement takes one read document through the same steps as the web
// upload and returns the job waiting for the owner, with its preview.
func stagedStatement(t *testing.T, svc *service.TransactionService, userID, accountID int64, ext *ingestion.Extraction) *service.ImportJobView {
	t.Helper()
	doc := ingestion.Document{Filename: "statement.pdf", MIME: "application/pdf", Data: fmt.Appendf(nil, "%%PDF-1.4 synthetic commit %d", stagedStatementSeq.Add(1))}
	return stagedDocument(t, svc, userID, accountID, doc, ext, false)
}

func stagedDocument(t *testing.T, svc *service.TransactionService, userID, accountID int64, doc ingestion.Document, ext *ingestion.Extraction, allowDuplicate bool) *service.ImportJobView {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()
	job, created, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, &now, "cfg-v1", allowDuplicate)
	if err != nil || !created {
		t.Fatalf("start: created=%v err=%v", created, err)
	}
	if _, err := svc.CompleteExtraction(ctx, userID, job.ID, doc, &fakeExtractor{ext: ext}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	view, err := svc.GetImportJob(ctx, userID, job.ID)
	if err != nil || view.Preview == nil || view.Preview.JobID == nil {
		t.Fatalf("get job: %+v, %v", view, err)
	}
	return view
}

func commitStatement(t *testing.T, svc *service.TransactionService, userID int64, view *service.ImportJobView) *service.ImportResult {
	t.Helper()
	res, err := svc.Reviewing(service.ImportReview{Version: view.Preview.Version}).CommitJob(context.Background(), userID, view.ID, nil)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	return res
}

func checkingPage(summary ingestion.StatementSummary, issues ...ingestion.StatementIssue) *ingestion.StatementMetadata {
	return &ingestion.StatementMetadata{
		AccountType: "checking", PageCount: 1, ProcessedPages: 1,
		Pages: []ingestion.StatementPage{{Page: 1, Complete: true}}, Summary: summary, Issues: issues,
	}
}

func TestCommitJobAppliesOnlyTheReviewedPreview(t *testing.T) {
	svc, userID, accountID, g := newAtomicImportSvc(t)
	ctx := context.Background()
	view := stagedStatement(t, svc, userID, accountID, &ingestion.Extraction{
		Source:    "pdf",
		Rows:      []ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.5)},
		Statement: checkingPage(ingestion.StatementSummary{Opening: "100.00", Net: "-4.50", Closing: "95.50"}),
	})
	for _, version := range []string{"", "stale"} {
		if _, err := svc.Reviewing(service.ImportReview{Version: version}).CommitJob(ctx, userID, view.ID, nil); !errors.Is(err, service.ErrDifferenceChanged) {
			t.Fatalf("version %q err = %v, want ErrDifferenceChanged", version, err)
		}
	}
	if got := liveTxnCount(t, g, accountID); got != 0 {
		t.Fatalf("refused commits wrote %d rows", got)
	}
	if res := commitStatement(t, svc, userID, view); res.InsertedCount != 1 {
		t.Fatalf("commit inserted=%d", res.InsertedCount)
	}
}

// Whatever the statement checks found, the owner saw it and chose to import.
func TestImportCommitsWithNotices(t *testing.T) {
	row := func() []ingestion.ParsedRow {
		return []ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.5)}
	}
	for _, tc := range []struct {
		name, want string
		edit       func(*ingestion.Extraction)
	}{
		{"another account number", "account_mismatch", func(e *ingestion.Extraction) { e.Statement.AccountLastFour = "9999" }},
		{"another currency", "currency_mismatch", func(e *ingestion.Extraction) { e.Statement.Currency = "CNY" }},
		{"net change differs", "unbalanced", func(e *ingestion.Extraction) { e.Statement.Summary.Net = "-16.50" }},
		{"closing balance differs", "unbalanced", func(e *ingestion.Extraction) {
			e.Statement.Summary = ingestion.StatementSummary{Opening: "100", Closing: "50"}
		}},
		{"missing page", "page_missing", func(e *ingestion.Extraction) {
			e.Statement.PageCount = 2
			e.Statement.Issues = []ingestion.StatementIssue{{Code: "page_missing", Message: "Page 2 is missing."}}
		}},
		{"unchecked source line", "source_unverified", func(e *ingestion.Extraction) {
			e.Statement.Issues = []ingestion.StatementIssue{{Code: "source_unverified", Page: 1, Message: "Line 1 needs a source check."}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, userID, accountID, g := newAtomicImportSvc(t)
			if err := g.Model(&model.Account{}).Where("id = ?", accountID).Update("last_four", "1234").Error; err != nil {
				t.Fatal(err)
			}
			ext := &ingestion.Extraction{Source: "pdf", Rows: row(), Statement: checkingPage(ingestion.StatementSummary{})}
			tc.edit(ext)
			_, notices := ingestion.CheckTotals(ext)
			ext.Statement.Issues = append(ext.Statement.Issues, notices...)
			view := stagedStatement(t, svc, userID, accountID, ext)
			if !slices.ContainsFunc(view.Statement.Issues, func(i ingestion.StatementIssue) bool { return i.Code == tc.want && i.Message != "" }) {
				t.Fatalf("notices = %+v, want %s", view.Statement.Issues, tc.want)
			}
			if res := commitStatement(t, svc, userID, view); res.InsertedCount != 1 || liveTxnCount(t, g, accountID) != 1 {
				t.Fatalf("result = %+v", res)
			}
		})
	}
}

// One unreadable line keeps its reason and never holds back the others.
func TestImportCommitsReadableRows(t *testing.T) {
	svc, userID, accountID, g := newAtomicImportSvc(t)
	ctx := context.Background()
	rows := func(day string) *ingestion.Extraction {
		out := &ingestion.Extraction{Source: "pdf", Statement: checkingPage(ingestion.StatementSummary{}), Rows: []ingestion.ParsedRow{
			ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.95),
			ingestion.NewRow(2, day, "-9.00", "Lunch", 0.95),
			ingestion.NewRow(3, "2026-05-17", "20.00", "Refund", 0.95),
		}}
		for i := range out.Rows {
			out.Rows[i].Page = 1
		}
		return out
	}
	unread := func(where string, res *service.ImportResult) {
		t.Helper()
		if res.ErrorCount != 1 || res.Rows[1].Status != service.ImportError || res.Rows[1].Error == "" || res.Rows[1].Line != 2 || res.Rows[1].Page != 1 {
			t.Fatalf("%s = %+v", where, res.Rows)
		}
	}
	view := stagedStatement(t, svc, userID, accountID, rows("not-a-date"))
	unread("preview", view.Preview)
	res := commitStatement(t, svc, userID, view)
	unread("result", res)
	if res.InsertedCount != 2 {
		t.Fatalf("inserted = %d, want 2", res.InsertedCount)
	}

	// A corrected copy adds only the missing line.
	fixed := commitStatement(t, svc, userID, stagedStatement(t, svc, userID, accountID, rows("2026-05-16")))
	if fixed.InsertedCount != 1 || fixed.DuplicateCount != 2 || liveTxnCount(t, g, accountID) != 3 {
		t.Fatalf("corrected copy inserted=%d duplicates=%d", fixed.InsertedCount, fixed.DuplicateCount)
	}
	if _, err := svc.UndoImport(ctx, userID, accountID, view.ID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	// The corrected copy also reports the first import's rows, so they stay.
	if got := liveTxnCount(t, g, accountID); got != 3 {
		t.Fatalf("rows after undo = %d, want 3", got)
	}
}

// A preview saved before notices stopped blocking still imports.
func TestImportOlderBlockedPreview(t *testing.T) {
	svc, userID, accountID, g := newAtomicImportSvc(t)
	view := stagedStatement(t, svc, userID, accountID, &ingestion.Extraction{Source: "pdf", Rows: importRows(), Statement: checkingPage(ingestion.StatementSummary{})})
	const issue = `{"code":"unbalanced","severity":"blocking","message":"Totals differ."}`
	if err := g.Exec(`UPDATE ingestion_jobs SET extraction = jsonb_set(extraction::jsonb, '{statement,issues}', ?::jsonb) WHERE id = ?`, "["+issue+"]", view.ID).Error; err != nil {
		t.Fatal(err)
	}
	again, err := svc.GetImportJob(context.Background(), userID, view.ID)
	if err != nil || len(again.Statement.Issues) != 1 || again.Statement.Issues[0].Message != "Totals differ." {
		t.Fatalf("older preview = %+v, %v", again, err)
	}
	if res := commitStatement(t, svc, userID, again); res.InsertedCount != 3 {
		t.Fatalf("inserted = %d, want 3", res.InsertedCount)
	}
}
