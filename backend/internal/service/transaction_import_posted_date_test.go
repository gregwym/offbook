package service_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// previewRowsWire decodes just enough of a preview JSON payload to inspect the
// optional posted_date key as the browser receives it.
func previewRowsWire(t *testing.T, label string, payload any) []map[string]json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("%s: marshal: %v", label, err)
	}
	var envelope struct {
		Rows    []map[string]json.RawMessage `json:"rows"`
		Preview *struct {
			Rows []map[string]json.RawMessage `json:"rows"`
		} `json:"preview"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatalf("%s: unmarshal: %v", label, err)
	}
	if envelope.Preview != nil {
		return envelope.Preview.Rows
	}
	return envelope.Rows
}

// assertPostedDateWire checks the serialized preview contract: absent optional
// posting dates are omitted (never a year-one timestamp), while a real date is
// kept and transaction dates are untouched.
func assertPostedDateWire(t *testing.T, label string, payload any) {
	t.Helper()
	rows := previewRowsWire(t, label, payload)
	if len(rows) != 2 {
		t.Fatalf("%s: rows = %d, want 2", label, len(rows))
	}

	raw, ok := rows[0]["posted_date"]
	if !ok {
		t.Errorf("%s: real posting date omitted, want 2026-05-18", label)
	} else {
		var posted string
		if err := json.Unmarshal(raw, &posted); err != nil {
			t.Fatalf("%s: posted_date %s: %v", label, raw, err)
		}
		if !strings.HasPrefix(posted, "2026-05-18") {
			t.Errorf("%s: posted_date = %q, want 2026-05-18", label, posted)
		}
	}
	if got := rowDateWire(t, label, rows[0], "date"); got != "2026-05-15" {
		t.Errorf("%s: posted-date row transaction date = %q, want 2026-05-15", label, got)
	}

	if raw, ok := rows[1]["posted_date"]; ok {
		t.Errorf("%s: missing posting date emitted as posted_date=%s, want key omitted", label, raw)
	}
	if got := rowDateWire(t, label, rows[1], "date"); got != "2026-05-16" {
		t.Errorf("%s: missing-date row transaction date = %q, want 2026-05-16", label, got)
	}
}

func rowDateWire(t *testing.T, label string, row map[string]json.RawMessage, key string) string {
	t.Helper()
	raw, ok := row[key]
	if !ok {
		t.Fatalf("%s: row missing %s: %v", label, key, row)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatalf("%s: %s %s: %v", label, key, raw, err)
	}
	return strings.Split(value, "T")[0]
}

func TestImportPreviewPostedDate(t *testing.T) {
	t.Run("document preview, resume and ledger write", func(t *testing.T) {
		svc, userID, accountID, g := newImportSvc(t)
		ctx := context.Background()
		now := time.Now().UTC()

		posted, err := time.Parse(time.DateOnly, "2026-05-18")
		if err != nil {
			t.Fatalf("parse posted date: %v", err)
		}
		withPosted := ingestion.NewRow(1, "2026-05-15", "-4.50", "Coffee", 0.99)
		withPosted.PostedDate = posted
		fx := &fakeExtractor{ext: &ingestion.Extraction{
			Source: "pdf",
			Rows: []ingestion.ParsedRow{
				withPosted,
				ingestion.NewRow(2, "2026-05-16", "2000.00", "Paycheck", 0.99),
			},
		}}

		preview, err := svc.ExtractAndStage(ctx, userID, accountID, pdfDoc(), fx, &now)
		if err != nil {
			t.Fatalf("ExtractAndStage: %v", err)
		}
		if fx.calls != 1 {
			t.Fatalf("extractor calls = %d, want 1", fx.calls)
		}
		if preview.JobID == nil {
			t.Fatal("preview has no JobID")
		}
		jobID := *preview.JobID
		t.Cleanup(func() {
			g.Unscoped().Where("import_job_id = ?", jobID).Delete(&model.Transaction{})
			g.Unscoped().Delete(&model.IngestionJob{}, jobID)
		})
		if preview.NewCount != 2 || preview.InsertedCount != 0 {
			t.Fatalf("preview new=%d inserted=%d, want 2/0", preview.NewCount, preview.InsertedCount)
		}
		assertPostedDateWire(t, "initial preview", preview)
		if n := liveTxnCount(t, g, accountID); n != 0 {
			t.Fatalf("preview persisted %d rows, want 0", n)
		}

		resumed, err := svc.GetImportJob(ctx, userID, *preview.JobID)
		if err != nil {
			t.Fatalf("GetImportJob: %v", err)
		}
		if resumed.Preview == nil {
			t.Fatal("resumed job has no preview")
		}
		assertPostedDateWire(t, "resumed preview", resumed)
		if fx.calls != 1 {
			t.Fatalf("extractor calls after resume = %d, want 1", fx.calls)
		}

		committed, err := svc.Reviewing(service.ImportReview{Version: preview.Version, Reviewed: true}).
			CommitJob(ctx, userID, *preview.JobID)
		if err != nil {
			t.Fatalf("CommitJob: %v", err)
		}
		if committed.InsertedCount != 2 {
			t.Fatalf("commit inserted=%d, want 2", committed.InsertedCount)
		}
		if fx.calls != 1 {
			t.Fatalf("extractor calls after commit = %d, want 1", fx.calls)
		}

		var txns []model.Transaction
		if err := g.Where("account_id = ?", accountID).Find(&txns).Error; err != nil {
			t.Fatalf("load committed transactions: %v", err)
		}
		byDescription := map[string]model.Transaction{}
		for _, txn := range txns {
			if txn.Description != nil {
				byDescription[*txn.Description] = txn
			}
		}
		missing, ok := byDescription["Paycheck"]
		if !ok {
			t.Fatalf("committed rows %v lack Paycheck", byDescription)
		}
		if missing.PostedDate != nil {
			t.Errorf("missing-date row ledger posted_date = %v, want NULL", missing.PostedDate)
		}
		if got := missing.TransactionDate.Format(time.DateOnly); got != "2026-05-16" {
			t.Errorf("missing-date row ledger transaction_date = %q, want 2026-05-16", got)
		}
		real, ok := byDescription["Coffee"]
		if !ok {
			t.Fatalf("committed rows %v lack Coffee", byDescription)
		}
		if real.PostedDate != nil {
			t.Errorf("ledger write behavior changed: posted_date = %v, want NULL (no new posting-date persistence)", real.PostedDate)
		}
		if got := real.TransactionDate.Format(time.DateOnly); got != "2026-05-15" {
			t.Errorf("posted-date row ledger transaction_date = %q, want 2026-05-15", got)
		}
	})

	t.Run("csv preview omits absent posting date", func(t *testing.T) {
		svc, userID, accountID, _ := newImportSvc(t)
		csv := "Date,Description,Amount\n2026-05-15,Coffee,-4.50\n"
		preview, err := svc.ImportStatement(context.Background(), userID, accountID, mustExtract(t, csv), false)
		if err != nil {
			t.Fatalf("ImportStatement preview: %v", err)
		}
		rows := previewRowsWire(t, "csv preview", preview)
		if len(rows) != 1 {
			t.Fatalf("csv preview rows = %d, want 1", len(rows))
		}
		if raw, ok := rows[0]["posted_date"]; ok {
			t.Errorf("csv missing posting date emitted as posted_date=%s, want key omitted", raw)
		}
		if got := rowDateWire(t, "csv preview", rows[0], "date"); got != "2026-05-15" {
			t.Errorf("csv transaction date = %q, want 2026-05-15", got)
		}
	})
}
