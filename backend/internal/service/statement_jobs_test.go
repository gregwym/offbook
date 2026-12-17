package service_test

import (
	"errors"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// TestStatementConsentAndRouting exercises the resumable statement job state
// without any provider egress: consent is required, duplicate active requests
// resume, dispatch uncertainty stays visible, discard clears only staging, and
// another user cannot read or commit the job.
func TestStatementConsentAndRouting(t *testing.T) {
	svc, userID, accountID, g := newImportSvc(t)
	other := seedTestUser(t, g)
	ctx := t.Context()
	now := time.Now().UTC()
	doc := ingestion.Document{Filename: "synthetic.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic")}

	if _, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, nil, "cfg-v1", false); !errors.Is(err, service.ErrImportConsentMissing) {
		t.Fatalf("consent error = %v", err)
	}
	job, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, &now, "cfg-v1", false)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if job.Status != "processing" || job.DispatchState != "not_sent" || job.Phase != "extracting" {
		t.Fatalf("new job = %+v", job)
	}
	resumed, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, &now, "cfg-v2", false)
	if err != nil || resumed.ID != job.ID {
		t.Fatalf("duplicate active request did not resume job %d: %+v, %v", job.ID, resumed, err)
	}
	var count int64
	if err := g.Model(&model.IngestionJob{}).Where("user_id = ? AND account_id = ? AND status = 'processing'", userID, accountID).Count(&count).Error; err != nil || count != 1 {
		t.Fatalf("active row count = %d, %v", count, err)
	}
	if _, err := svc.GetImportJob(ctx, other, job.ID); !errors.Is(err, service.ErrImportJobNotFound) {
		t.Fatalf("foreign job read error = %v", err)
	}
	if _, err := svc.BeginExtractionDispatch(ctx, userID, job.ID, "openai"); err != nil {
		t.Fatal(err)
	}
	if err := svc.FailImportJob(ctx, userID, job.ID, "timeout", "No entries saved. The provider may have charged for this request.", "may_have_sent"); err != nil {
		t.Fatal(err)
	}
	failed, err := svc.GetImportJob(ctx, userID, job.ID)
	if err != nil || failed.Status != "failed" || failed.ErrorCode != "timeout" || failed.DispatchState != "may_have_sent" {
		t.Fatalf("failed job = %+v, %v", failed, err)
	}

	// A completed extraction stages its preview, can be resumed, and discard
	// clears only that waiting content; commit refuses the discarded job.
	doc2 := ingestion.Document{Filename: "synthetic-2.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic two")}
	job2, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc2, &now, "cfg-v2", false)
	if err != nil {
		t.Fatal(err)
	}
	ext := &ingestion.Extraction{
		Source: "pdf",
		Rows:   []ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.95)},
		Statement: &ingestion.StatementMetadata{
			Institution: "Example Bank", AccountLastFour: "0000", Currency: "USD", PageCount: 1, ProcessedPages: 1,
			Pages: []ingestion.StatementPage{{Page: 1, Complete: true}},
		},
	}
	_, err = svc.CompleteExtraction(ctx, userID, job2.ID, doc2, &fakeExtractor{ext: ext})
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	staged, err := svc.GetImportJob(ctx, userID, job2.ID)
	if err != nil || staged.Status != "extracted" || staged.Preview == nil || staged.Statement == nil {
		t.Fatalf("staged preview = %+v, %v", staged, err)
	}
	if staged.DispatchState != "received" {
		t.Fatalf("dispatch = %s", staged.DispatchState)
	}
	discarded, err := svc.DiscardImportJob(ctx, userID, job2.ID)
	if err != nil || discarded.Status != "failed" || discarded.ErrorCode != "discarded" || discarded.Preview != nil || discarded.DiscardedAt == nil {
		t.Fatalf("discarded = %+v, %v", discarded, err)
	}
	stored, err := repository.NewIngestionJobRepository(g).GetForUser(ctx, userID, job2.ID)
	if err != nil || len(stored.Extraction) != 0 || stored.Status != "failed" {
		t.Fatalf("stored discarded job = %+v, %v", stored, err)
	}
	if _, err := svc.CommitJob(ctx, userID, job2.ID); !errors.Is(err, service.ErrImportJobNotPending) && !errors.Is(err, service.ErrImportJobDiscarded) {
		t.Fatalf("commit discarded error = %v", err)
	}

	// A blocking statement check cannot be committed as a partial preview.
	doc3 := ingestion.Document{Filename: "synthetic-3.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic three")}
	job3, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc3, &now, "cfg-v2", false)
	if err != nil {
		t.Fatal(err)
	}
	blocked := &ingestion.Extraction{
		Source: "pdf",
		Rows:   []ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.95)},
		Statement: &ingestion.StatementMetadata{
			PageCount: 2, ProcessedPages: 1,
			Issues: []ingestion.StatementIssue{{Code: "page_missing", Severity: "blocking", Message: "Page 2 is missing."}},
		},
	}
	if _, err := svc.CompleteExtraction(ctx, userID, job3.ID, doc3, &fakeExtractor{ext: blocked}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CommitJob(ctx, userID, job3.ID); !errors.Is(err, service.ErrImportBlocked) {
		t.Fatalf("blocked commit error = %v", err)
	}

	// Startup recovery marks leftovers interrupted instead of resending them.
	doc4 := ingestion.Document{Filename: "synthetic-4.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic four")}
	job4, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc4, &now, "cfg-v2", false)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := service.RecoverInterruptedImports(ctx, repository.NewIngestionJobRepository(g), time.Now().UTC()); err != nil || n < 1 {
		t.Fatalf("recover = %d, %v", n, err)
	}
	recovered, err := svc.GetImportJob(ctx, userID, job4.ID)
	if err != nil || recovered.Status != "failed" || recovered.ErrorCode != "interrupted" {
		t.Fatalf("recovered job = %+v, %v", recovered, err)
	}
}
