package service_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

var stagedStatementSeq atomic.Int32

func stagedStatement(t *testing.T, svc *service.TransactionService, userID, accountID int64, ext *ingestion.Extraction) (*service.ImportJobView, int) {
	t.Helper()
	ctx := context.Background()
	doc := ingestion.Document{Filename: "statement.pdf", MIME: "application/pdf", Data: []byte(fmt.Sprintf("%%PDF-1.4 synthetic commit %d", stagedStatementSeq.Add(1)))}
	now := time.Now().UTC()
	job, created, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, &now, "cfg-v1", false)
	if err != nil || !created {
		t.Fatalf("start: created=%v err=%v", created, err)
	}
	fx := &fakeExtractor{ext: ext}
	if _, err := svc.CompleteExtraction(ctx, userID, job.ID, doc, fx); err != nil {
		t.Fatalf("complete: %v", err)
	}
	view, err := svc.GetImportJob(ctx, userID, job.ID)
	if err != nil || view.Preview == nil {
		t.Fatalf("get job: %+v, %v", view, err)
	}
	return view, fx.calls
}

func TestCommitJobServerRequiresVersionAndAck(t *testing.T) {
	svc, userID, accountID, g := newAtomicImportSvc(t)
	ctx := context.Background()
	rows := []ingestion.ParsedRow{
		ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.5),
	}
	ext := &ingestion.Extraction{
		Source: "pdf",
		Rows:   rows,
		Statement: &ingestion.StatementMetadata{
			AccountType: "checking", PageCount: 1, ProcessedPages: 1,
			Summary: ingestion.StatementSummary{Opening: "100.00", Net: "-4.50", Closing: "95.50"},
			Pages:   []ingestion.StatementPage{{Page: 1, Complete: true}},
			Issues: []ingestion.StatementIssue{{
				Code: "source_unverified", Severity: "warning", Page: 1, Message: "Line 1 needs a source check.",
			}},
		},
	}
	// The same staged job is exercised with separate statements so each
	// refusal leaves the job extractable and no rows written.
	view, calls := stagedStatement(t, svc, userID, accountID, ext)
	if view.Preview.Version == "" || view.Preview.ReviewCount != 1 {
		t.Fatalf("preview version/count = %q / %d", view.Preview.Version, view.Preview.ReviewCount)
	}
	if calls != 1 {
		t.Fatalf("extract calls = %d, want 1", calls)
	}
	jobID := view.ID

	// No preview version: refused, no write.
	if _, err := svc.CommitJob(ctx, userID, jobID); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("missing version err = %v, want ErrDifferenceChanged", err)
	}
	// Valid version but missing acknowledgement for low-confidence/warning.
	if _, err := svc.Reviewing(service.ImportReview{Version: view.Preview.Version}).CommitJob(ctx, userID, jobID); !errors.Is(err, service.ErrImportAckRequired) {
		t.Fatalf("missing ack err = %v, want ErrImportAckRequired", err)
	}
	// Old/stale version: refused even with acknowledgement.
	if _, err := svc.Reviewing(service.ImportReview{Version: "stale", Reviewed: true}).CommitJob(ctx, userID, jobID); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("stale version err = %v, want ErrDifferenceChanged", err)
	}
	if got := liveTxnCount(t, g, accountID); got != 0 {
		t.Fatalf("refused commits wrote %d rows", got)
	}
	still, err := svc.GetImportJob(ctx, userID, jobID)
	if err != nil || still.Status != "extracted" {
		t.Fatalf("job after refusals = %+v, %v", still, err)
	}
	// Valid version and one acknowledgement commits normally with no extra model call.
	res, err := svc.Reviewing(service.ImportReview{Version: view.Preview.Version, Reviewed: true}).CommitJob(ctx, userID, jobID)
	if err != nil {
		t.Fatalf("valid commit: %v", err)
	}
	if res.InsertedCount != 1 || liveTxnCount(t, g, accountID) != 1 {
		t.Fatalf("commit inserted=%d live=%d", res.InsertedCount, liveTxnCount(t, g, accountID))
	}
	if _, err := svc.CommitJob(ctx, userID, jobID); err == nil {
		t.Fatal("second commit succeeded")
	}
}

func TestCommitJobBlocksKnownProblemsWithoutPartialWrite(t *testing.T) {
	svc, userID, accountID, g := newAtomicImportSvc(t)
	ctx := context.Background()

	// One valid row plus one unreadable row: invalid rows must block all writes.
	invalidExt := &ingestion.Extraction{
		Source: "pdf",
		Rows: []ingestion.ParsedRow{
			ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.95),
			ingestion.NewRow(2, "not-a-date", "-9.00", "Bad row", 0.95),
		},
		Statement: &ingestion.StatementMetadata{
			AccountType: "checking", PageCount: 1, ProcessedPages: 1,
			Pages: []ingestion.StatementPage{{Page: 1, Complete: true}},
		},
	}
	iv, _ := stagedStatement(t, svc, userID, accountID, invalidExt)
	if !iv.Statement.HasBlockingIssue() {
		t.Fatalf("invalid rows did not persist blocking issue: %+v", iv.Statement.Issues)
	}
	if _, err := svc.Reviewing(service.ImportReview{Version: iv.Preview.Version, Reviewed: true}).CommitJob(ctx, userID, iv.ID); !errors.Is(err, service.ErrImportBlocked) {
		t.Fatalf("invalid-row commit err = %v, want ErrImportBlocked", err)
	}
	if got := liveTxnCount(t, g, accountID); got != 0 {
		t.Fatalf("invalid-row commit wrote %d rows", got)
	}

	// A total mismatch without a printed closing balance is still a known
	// difference and blocks the commit.
	mismatchExt := &ingestion.Extraction{
		Source: "pdf",
		Rows: []ingestion.ParsedRow{
			ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.95),
		},
		Statement: &ingestion.StatementMetadata{
			AccountType: "checking", PageCount: 1, ProcessedPages: 1,
			Pages:   []ingestion.StatementPage{{Page: 1, Complete: true}},
			Summary: ingestion.StatementSummary{Opening: "100.00", Net: "-16.50"},
		},
	}
	mv, _ := stagedStatement(t, svc, userID, accountID, mismatchExt)
	if mv.Preview.Reconciled == nil || *mv.Preview.Reconciled || !mv.Statement.HasBlockingIssue() {
		t.Fatalf("mismatch preview = %+v statement=%+v", mv.Preview, mv.Statement)
	}
	if _, err := svc.Reviewing(service.ImportReview{Version: mv.Preview.Version, Reviewed: true}).CommitJob(ctx, userID, mv.ID); !errors.Is(err, service.ErrImportBlocked) {
		t.Fatalf("mismatched commit err = %v, want ErrImportBlocked", err)
	}
	if got := liveTxnCount(t, g, accountID); got != 0 {
		t.Fatalf("mismatch commit wrote %d rows", got)
	}
}
