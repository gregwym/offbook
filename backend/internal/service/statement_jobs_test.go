package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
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

	if _, _, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, nil, "cfg-v1", false); !errors.Is(err, service.ErrImportConsentMissing) {
		t.Fatalf("consent error = %v", err)
	}
	job, created, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, &now, "cfg-v1", false)
	if err != nil || !created {
		t.Fatalf("start: created=%v err=%v", created, err)
	}
	if job.Status != "processing" || job.DispatchState != "not_sent" || job.Phase != "extracting" {
		t.Fatalf("new job = %+v", job)
	}
	resumed, createdAgain, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, &now, "cfg-v2", false)
	if err != nil || createdAgain || resumed.ID != job.ID {
		t.Fatalf("duplicate active request did not resume job %d (created=%v): %+v, %v", job.ID, createdAgain, resumed, err)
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
	job2, created, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc2, &now, "cfg-v2", false)
	if err != nil || !created {
		t.Fatalf("start job2: created=%v err=%v", created, err)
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
	if _, err := svc.CommitJob(ctx, userID, job2.ID, nil); !errors.Is(err, service.ErrImportJobNotPending) && !errors.Is(err, service.ErrImportJobDiscarded) {
		t.Fatalf("commit discarded error = %v", err)
	}

	// Startup recovery marks leftovers interrupted instead of resending them.
	doc4 := ingestion.Document{Filename: "synthetic-4.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic four")}
	job4, created, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc4, &now, "cfg-v2", false)
	if err != nil || !created {
		t.Fatalf("start job4: created=%v err=%v", created, err)
	}
	if n, err := service.RecoverInterruptedImports(ctx, repository.NewIngestionJobRepository(g), time.Now().UTC()); err != nil || n < 1 {
		t.Fatalf("recover = %d, %v", n, err)
	}
	recovered, err := svc.GetImportJob(ctx, userID, job4.ID)
	if err != nil || recovered.Status != "failed" || recovered.ErrorCode != "interrupted" {
		t.Fatalf("recovered job = %+v, %v", recovered, err)
	}
}

// TestBeginExtractionDispatch_OnlyOneWinner races dispatch claims for one job:
// the row update is the single authority, so only one caller can send.
func TestBeginExtractionDispatch_OnlyOneWinner(t *testing.T) {
	svc, userID, accountID, g := newImportSvc(t)
	other := seedTestUser(t, g)
	ctx := t.Context()
	now := time.Now().UTC()
	doc := ingestion.Document{Filename: "race.png", MIME: "image/png", Data: []byte("\x89PNG\r\n\x1a\nrace-dispatch")}

	job, created, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, &now, "cfg-race", false)
	if err != nil || !created {
		t.Fatalf("start: created=%v err=%v", created, err)
	}
	// A foreign user cannot claim or learn the job.
	if _, err := svc.BeginExtractionDispatch(ctx, other, job.ID, "openai"); !errors.Is(err, service.ErrImportJobNotFound) {
		t.Fatalf("foreign dispatch error = %v, want ErrImportJobNotFound", err)
	}
	const racers = 12
	start := make(chan struct{})
	var wg sync.WaitGroup
	var mu sync.Mutex
	winners, refused := 0, 0
	for range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, derr := svc.BeginExtractionDispatch(ctx, userID, job.ID, "openai")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case derr == nil:
				winners++
			case errors.Is(derr, service.ErrImportJobNotPending):
				refused++
			default:
				t.Errorf("unexpected dispatch error: %v", derr)
			}
		}()
	}
	close(start)
	wg.Wait()
	if winners != 1 || refused != racers-1 {
		t.Fatalf("dispatch winners=%d refused=%d, want 1/%d", winners, refused, racers-1)
	}
	stored, err := repository.NewIngestionJobRepository(g).GetForUser(ctx, userID, job.ID)
	if err != nil || stored.DispatchState != "may_have_sent" {
		t.Fatalf("stored dispatch = %+v, %v", stored, err)
	}
	// The same job can never be claimed a second time, even after a caller
	// resumes or closes and reopens the modal.
	if _, err := svc.BeginExtractionDispatch(ctx, userID, job.ID, "openai"); !errors.Is(err, service.ErrImportJobNotPending) {
		t.Fatalf("second dispatch error = %v, want ErrImportJobNotPending", err)
	}
	// A discarded or non-processing job is not dispatchable either.
	doc2 := ingestion.Document{Filename: "race2.png", MIME: "image/png", Data: []byte("\x89PNG\r\n\x1a\nrace-discard")}
	job2, created, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc2, &now, "cfg-race", false)
	if err != nil || !created {
		t.Fatalf("start job2: created=%v err=%v", created, err)
	}
	discardedAt := now
	if err := g.Model(&model.IngestionJob{}).Where("id = ?", job2.ID).Update("discarded_at", discardedAt).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BeginExtractionDispatch(ctx, userID, job2.ID, "openai"); !errors.Is(err, service.ErrImportJobNotPending) {
		t.Fatalf("discarded dispatch error = %v, want ErrImportJobNotPending", err)
	}
}

// watchedReader reads with a real extractor and looks at the job at the moment
// between the last answer and the check of its lines and totals.
type watchedReader struct {
	ingestion.Extractor
	see    func(moment string)
	checks *ingestion.PDFAnalysis
}

func (r watchedReader) Extract(ctx context.Context, doc ingestion.Document) (*ingestion.Extraction, error) {
	answered := doc.Answered
	doc.Answered = func() {
		r.see("last answer")
		answered()
		r.see("before the check")
		// Only a check that comes after this finds the line.
		r.checks.Pages[0].Lines = []ingestion.PDFLine{{Text: "05/15 Coffee -4.50"}}
	}
	return r.Extractor.Extract(ctx, doc)
}

// The check of an answer is a step the owner can see from its start.
func TestStatementCheckIsVisibleWhileItRuns(t *testing.T) {
	svc, userID, accountID, _ := newImportSvc(t)
	ctx := t.Context()
	answer, err := json.Marshal(`{"statement":{"currency":"USD","page_count":1},"pages":[{"page":1,"kind":"transactions","rows_count":1,"complete":true}],"rows":[{"date":"2026-05-15","amount":"-4.50","description":"Coffee","confidence":0.95,"page":1,"source_text":"05/15 Coffee -4.50"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%s}}]}`, answer)
	}))
	defer srv.Close()

	now := time.Now().UTC()
	pdf := &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{{Number: 1, Text: "statement"}}}
	doc := ingestion.Document{Filename: "check.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic check"), PDF: pdf}
	job, _, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, &now, "cfg-v1", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BeginExtractionDispatch(ctx, userID, job.ID, "openai"); err != nil {
		t.Fatal(err)
	}
	var phases []string
	extractor, err := ai.NewDocumentExtractor(&service.ResolvedProvider{Provider: "openai", Endpoint: srv.URL, Model: "synthetic"})
	if err != nil {
		t.Fatal(err)
	}
	reader := watchedReader{extractor, func(moment string) {
		view, err := svc.GetImportJob(ctx, userID, job.ID)
		if err != nil {
			t.Fatal(err)
		}
		phases = append(phases, moment+": "+view.Phase)
	}, pdf}
	if _, err := svc.CompleteExtraction(ctx, userID, job.ID, doc, reader); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(phases, ", "); got != "last answer: extracting, before the check: checking" {
		t.Errorf("phases = %s", got)
	}
	staged, err := svc.GetImportJob(ctx, userID, job.ID)
	if err != nil || staged.Phase != "preview" || len(staged.Statement.Issues) != 0 {
		t.Errorf("the lines were checked before the step was shown: %+v, err = %v", staged.Statement, err)
	}
}
