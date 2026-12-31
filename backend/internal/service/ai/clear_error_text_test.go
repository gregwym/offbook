package ai

import (
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// A row whose printed amount has no sign only barely matches the statement
// line. Its notice names the row's date, amount and page, and tells the owner
// what to compare.
func TestReadStatement_WeakSourceCheckNamesTheRowAndWhatToCompare(t *testing.T) {
	doc := ingestion.Document{MIME: "application/pdf", PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{
		{Number: 1, Text: "Opening 100.00\n03/05/2026 Coffee 4.50\nClosing 95.50"}}}}
	parsed := &documentExtraction{
		Pages: []documentPage{{Page: 1, Rows: 1, Complete: true}},
		Rows:  []extractedRow{{Date: "2026-03-05", Amount: "-4.50", Description: "Coffee", Page: 1}},
	}
	parsed.Statement.AccountType, parsed.Statement.PageCount = "checking", 1
	parsed.Summary.Opening, parsed.Summary.Net, parsed.Summary.Closing = "100.00", "-4.50", "95.50"
	ext, err := buildExtraction(parsed, "pdf", doc, "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	var issue *ingestion.StatementIssue
	for i := range ext.Statement.Issues {
		if ext.Statement.Issues[i].Code == "source_unverified" {
			issue = &ext.Statement.Issues[i]
		}
	}
	if issue == nil {
		t.Fatalf("issues = %+v, want source_unverified", ext.Statement.Issues)
	}
	for _, want := range []string{"2026-03-05", "-4.50", "page 1", "Compare the date and amount", "statement"} {
		if !strings.Contains(issue.Message, want) {
			t.Errorf("message = %q, want it to contain %q", issue.Message, want)
		}
	}
}

// A page without readable dates can only compare the amount and description.
// That notice also names the row and what to compare.
func TestReadStatement_UndatedSourceCheckNamesTheRowAndWhatToCompare(t *testing.T) {
	doc := ingestion.Document{MIME: "application/pdf", PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{
		{Number: 1, Text: "Coffee 4.50"}}}}
	parsed := &documentExtraction{
		Pages: []documentPage{{Page: 1, Rows: 1, Complete: true}},
		Rows:  []extractedRow{{Date: "2026-03-07", Amount: "-4.50", Description: "Coffee", Page: 1}},
	}
	parsed.Statement.AccountType, parsed.Statement.PageCount = "checking", 1
	ext, err := buildExtraction(parsed, "pdf", doc, "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	var issue *ingestion.StatementIssue
	for i := range ext.Statement.Issues {
		if ext.Statement.Issues[i].Code == "source_unverified" {
			issue = &ext.Statement.Issues[i]
		}
	}
	if issue == nil {
		t.Fatalf("issues = %+v, want source_unverified", ext.Statement.Issues)
	}
	for _, want := range []string{"2026-03-07", "-4.50", "page 1", "Compare the date and amount", "statement"} {
		if !strings.Contains(issue.Message, want) {
			t.Errorf("message = %q, want it to contain %q", issue.Message, want)
		}
	}
}
