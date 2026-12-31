package service_test

import (
	"bytes"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// A background job that cannot work out its preview stores a fixed sentence for
// the owner instead of the internal error text, and logs the cause.
func TestImportJobSummary_HidesInternalErrorText(t *testing.T) {
	svc, userID, accountID, g := newImportSvc(t)
	ctx := t.Context()
	now := time.Now().UTC()
	doc := ingestion.Document{Filename: "broken.csv", MIME: "text/csv", Data: []byte("Date,Amount\n2026-01-02,-5.00\n")}
	job, _, err := svc.StartStatementExtraction(ctx, userID, accountID, 0, doc, &now, "cfg-v1", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Model(&model.IngestionJob{}).Where("id = ?", job.ID).Updates(map[string]any{
		"status": "extracted", "extraction": []byte(`{"csv":"not-an-object"}`), "source": "csv",
	}).Error; err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })

	jobs, err := svc.ListActiveImportJobs(ctx, userID, accountID)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobs) != 1 || jobs[0].Summary == nil {
		t.Fatalf("jobs = %+v, want one summary", jobs)
	}
	reason := jobs[0].Summary.Reason
	if !strings.Contains(reason, "did not finish") || !strings.Contains(reason, "try again") {
		t.Errorf("reason = %q, want the fixed internal message", reason)
	}
	if strings.Contains(reason, "unexpected end of JSON input") || strings.Contains(reason, "invalid") {
		t.Errorf("reason = %q, leaked internal error text", reason)
	}
	if !strings.Contains(logs.String(), "json.UnmarshalTypeError") {
		t.Errorf("log = %q, want the cause's type", logs.String())
	}
}
