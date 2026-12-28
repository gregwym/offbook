package service_test

import (
	"fmt"
	"testing"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// PDF and photo extraction can reuse the shared activity validator, but its
// rows have no original CSV bytes to recompute, so their failed rows must stay
// ordinary unreadable rows without the CSV activity selector.
func TestStagedAIDocumentDoesNotOfferCSVActivityChoice(t *testing.T) {
	for _, tc := range []struct {
		name, source, mime, filename string
	}{
		{"pdf", "pdf", "application/pdf", "statement.pdf"},
		{"photo", "photo", "image/png", "statement.png"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, userID, accountID, _ := newImportSvc(t)
			row := ingestion.NewRow(1, "2026-05-15", "-4.50", "Unreadable activity", 0.9)
			row.Err = "Specify buy, sell, transfer, reward or position for asset units"
			row.ActivityUnresolved = true
			data := fmt.Appendf(nil, "synthetic %s %d", tc.source, stagedStatementSeq.Add(1))
			if tc.source == "pdf" {
				data = fmt.Appendf(nil, "%%PDF-1.4 synthetic activity %d", stagedStatementSeq.Add(1))
			}
			doc := ingestion.Document{Filename: tc.filename, MIME: tc.mime, Data: data}
			view := stagedDocument(t, svc, userID, accountID, doc, &ingestion.Extraction{
				Source: tc.source, Rows: []ingestion.ParsedRow{row},
			}, false)
			if len(view.Preview.Rows) != 1 {
				t.Fatalf("preview rows = %+v, want one", view.Preview.Rows)
			}
			got := view.Preview.Rows[0]
			if got.NeedsActivity {
				t.Errorf("%s failed row = %+v, must not offer the CSV-only activity selector", tc.name, got)
			}
			if got.Status != "error" || got.Error == "" {
				t.Errorf("%s failed row = %+v, want the ordinary unreadable row error", tc.name, got)
			}
		})
	}
}
