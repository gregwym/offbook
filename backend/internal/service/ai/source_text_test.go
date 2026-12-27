package ai

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func TestPrintedDays(t *testing.T) {
	for line, want := range map[string]string{
		"15-Jul-2025 Release":                  "2025-07-15",
		"Settled Sept. 5, 2026":                "2026-09-05",
		"5 March 2026 to 01/04/2026":           "2026-01-04 2026-03-05",
		"15/03/2026 Shop":                      "2026-03-15",
		"05 Mar 06 Mar Coffee 12.50":           "0000-03-05 0000-03-06",
		"MAR 5 1,900.00":                       "0000-03-05",
		"2026-03-05 Marble 5, May I pay 12.50": "2026-03-05",
	} {
		var got []string
		for _, d := range printedDays(line) {
			got = append(got, d.Format(time.DateOnly))
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%q has %v, want %s", line, got, want)
		}
	}
}

// Rows are numbered from 1. The notices are those of rows whose date and figures
// are not printed.
func TestRowsAreLookedUpInTheWholeFile(t *testing.T) {
	coffee := extractedRow{Date: "2026-03-05", Amount: "-4.50", Description: "Coffee", Page: 1}
	books := extractedRow{Date: "2026-03-06", Amount: "-12.00", Description: "Books", Page: 1}
	with := func(r extractedRow, change func(*extractedRow)) extractedRow {
		change(&r)
		return r
	}
	buy := extractedRow{Date: "2026-03-05", Activity: "buy", Symbol: "ACME", AssetKind: "equity", Quantity: "10", Amount: "-51.00", Description: "Buy ACME", Page: 1}
	for _, tc := range []struct {
		name  string
		pages []string
		rows  []extractedRow
		want  []string
	}{
		{"named months", []string{"5 Mar Coffee 4.50\n6 Mar Books 12.00"}, []extractedRow{coffee, books}, nil},
		{"the text of another line", []string{"5 Mar Coffee 4.50\n6 Mar Books 12.00"}, []extractedRow{
			with(coffee, func(r *extractedRow) { r.Description = "Books" }), with(books, func(r *extractedRow) { r.Description = "Coffee" })}, []string{"Line 1", "Line 2"}},
		{"the amount of another line", []string{"5 Mar Card payment 4.50\n6 Mar Card payment 12.00"}, []extractedRow{
			with(coffee, func(r *extractedRow) { r.Amount, r.Description = "-12.00", "Card payment" }), with(books, func(r *extractedRow) { r.Amount, r.Description = "-4.50", "Card payment" })}, []string{"Line 1", "Line 2"}},
		{"one line read twice", []string{"5 Mar Coffee 4.50"}, []extractedRow{coffee, coffee}, []string{"Line 2"}},
		{"days above their lines", []string{"03/05/2026\nCoffee 4.50\n03/06/2026\nBooks 12.00"}, []extractedRow{coffee, books}, nil},
		{"two like lines below one day", []string{"03/05/2026\nCoffee 4.50\nCoffee 12.00"}, []extractedRow{
			coffee, with(coffee, func(r *extractedRow) { r.Amount = "-12.00" })}, nil},
		{"a line below another day", []string{"03/05/2026\nCoffee 4.50\n03/06/2026\nBooks 12.00"}, []extractedRow{
			with(coffee, func(r *extractedRow) { r.Date = "2026-03-06" }), with(books, func(r *extractedRow) { r.Date = "2026-03-05" })}, []string{"Line 1", "Line 2"}},
		{"printed on another page", []string{"Summary", "5 Mar 2026 Coffee 4.50"}, []extractedRow{coffee}, nil},
		{"the other direction", []string{"5 Mar Coffee +4.50"}, []extractedRow{coffee}, []string{"Line 1"}},
		{"a trade with its gross amount and fee", []string{"5 Mar Bought ACME 10 at 5.00 50.00 fee 1.00"}, []extractedRow{buy}, nil},
		{"the money of a trade on the day it settled", []string{"5 Mar Bought ACME 10 at 5.00", "Settled 9 Mar ACME 10 net 51.00"}, []extractedRow{buy}, nil},
		{"the money of another trade", []string{"5 Mar Bought ACME 10 at 5.00 50.00\n5 Jun Bought ACME 10 at 5.10 51.00"}, []extractedRow{buy}, []string{"Line 1"}},
		{"units that are not printed", []string{"5 Mar Bought ACME 11 at 5.00 55.00"}, []extractedRow{buy}, []string{"Line 1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := ingestion.Document{MIME: "application/pdf", PDF: &ingestion.PDFAnalysis{}}
			parsed := &documentExtraction{Rows: tc.rows}
			for i, text := range tc.pages {
				doc.PDF.Pages = append(doc.PDF.Pages, ingestion.PDFPage{Number: i + 1, Text: text})
				parsed.Pages = append(parsed.Pages, documentPage{Page: i + 1, Complete: true})
			}
			parsed.Pages[0].Rows = len(tc.rows)
			ext, err := buildExtraction(parsed, "pdf", doc, "native_pdf")
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, i := range ext.Statement.Issues {
				if strings.HasPrefix(i.Code, "source_") {
					got = append(got, i.Message[:len("Line 1")])
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("notices for %v, want %v: %+v", got, tc.want, ext.Statement.Issues)
			}
		})
	}
}
