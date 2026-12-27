package ai

import (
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

// Rows are numbered from 1. The notices name those whose parts are not printed
// together.
func TestRowsAreLookedUpInTheWholeFile(t *testing.T) {
	coffee := extractedRow{Date: "2026-03-05", Amount: "-4.50", Description: "Coffee", Page: 1}
	books := extractedRow{Date: "2026-03-06", Amount: "-12.00", Description: "Books", Page: 1}
	with := func(r extractedRow, change func(*extractedRow)) extractedRow {
		change(&r)
		return r
	}
	deposit := extractedRow{Date: "2026-03-05", Amount: "50.00", Description: "Deposit", Page: 1}
	refund := extractedRow{Date: "2026-03-05", Amount: "20.00", Description: "Refund", Page: 1}
	buy := extractedRow{Date: "2026-03-05", Activity: "buy", Symbol: "ACME", AssetKind: "equity", Quantity: "10", Amount: "-51.00", Description: "Buy ACME", Page: 1}
	for _, tc := range []struct {
		name  string
		pages []string
		rows  []extractedRow
		want  string // the lines of the notices
	}{
		{"named months", []string{"5 Mar Coffee 4.50\n6 Mar Books 12.00"}, []extractedRow{coffee, books}, ""},
		{"the text of another line", []string{"5 Mar Coffee 4.50\n6 Mar Books 12.00"}, []extractedRow{
			with(coffee, func(r *extractedRow) { r.Description = "Books" }), with(books, func(r *extractedRow) { r.Description = "Coffee" })}, "Lines 1, 2"},
		{"the amount of another line", []string{"5 Mar Card payment 4.50\n6 Mar Card payment 12.00"}, []extractedRow{
			with(coffee, func(r *extractedRow) { r.Amount, r.Description = "-12.00", "Card payment" }), with(books, func(r *extractedRow) { r.Amount, r.Description = "-4.50", "Card payment" })}, "Lines 1, 2"},
		{"one line read twice", []string{"5 Mar Coffee 4.50"}, []extractedRow{coffee, coffee}, "Line 2"},
		{"days above their lines", []string{"03/05/2026\nCoffee 4.50\n03/06/2026\nBooks 12.00"}, []extractedRow{coffee, books}, ""},
		{"two like lines below one day", []string{"03/05/2026\nCoffee 4.50\nCoffee 12.00"}, []extractedRow{
			coffee, with(coffee, func(r *extractedRow) { r.Amount = "-12.00" })}, ""},
		{"a line below another day", []string{"03/05/2026\nCoffee 4.50\n03/06/2026\nBooks 12.00"}, []extractedRow{
			with(coffee, func(r *extractedRow) { r.Date = "2026-03-06" }), with(books, func(r *extractedRow) { r.Date = "2026-03-05" })}, "Lines 1, 2"},
		{"printed on another page", []string{"Summary", "5 Mar 2026 Coffee 4.50"}, []extractedRow{coffee}, ""},
		{"two entries of one day on another page", []string{"Summary", "5 Mar 2026 Deposit 50.00\n5 Mar 2026 Refund 20.00"}, []extractedRow{deposit, refund}, ""},
		{"two entries of one day on another page with each other's amount", []string{"Summary", "5 Mar 2026 Deposit 50.00\n5 Mar 2026 Refund 20.00"}, []extractedRow{
			with(deposit, func(r *extractedRow) { r.Amount = "20.00" }), with(refund, func(r *extractedRow) { r.Amount = "50.00" })}, "Lines 1, 2"},
		{"the other direction", []string{"5 Mar Coffee +4.50"}, []extractedRow{coffee}, "Line 1"},
		{"a trade with its gross amount and fee", []string{"5 Mar Bought ACME 10 at 5.00 50.00 fee 1.00"}, []extractedRow{buy}, "Line 1"},
		{"two trades printed with their gross amounts only, with each other's net", []string{"5 Mar Bought ACME 10 at 5.00 50.00 fee 1.00\n5 Mar Bought ACME 8 at 5.00 40.00 fee 1.00"}, []extractedRow{
			with(buy, func(r *extractedRow) { r.Amount = "-41.00" }), with(buy, func(r *extractedRow) { r.Quantity = "8" })}, "Lines 1, 2"},
		{"trades below their days", []string{"Order\n5 Mar\nACME 10\nNet 51.00\nOrder\n5 Mar\nACME 8\nNet 41.00"}, []extractedRow{
			buy, with(buy, func(r *extractedRow) { r.Quantity, r.Amount = "8", "-41.00" })}, ""},
		{"trades below their days with each other's net", []string{"Order\n5 Mar\nACME 10\nNet 51.00\nOrder\n5 Mar\nACME 8\nNet 41.00"}, []extractedRow{
			with(buy, func(r *extractedRow) { r.Amount = "-41.00" }), with(buy, func(r *extractedRow) { r.Quantity = "8" })}, "Lines 1, 2"},
		{"trades below their numbers", []string{"Order T5511\n5 Mar\nACME 10\nNet 51.00\nOrder T5512\n5 Mar\nACME 10\nNet 41.00"}, []extractedRow{
			with(buy, func(r *extractedRow) { r.Reference = "T5511" }), with(buy, func(r *extractedRow) { r.Reference, r.Amount = "T5512", "-41.00" })}, ""},
		{"trades below their numbers with each other's net", []string{"Order T5511\n5 Mar\nACME 10\nNet 51.00\nOrder T5512\n5 Mar\nACME 10\nNet 41.00"}, []extractedRow{
			with(buy, func(r *extractedRow) { r.Reference, r.Amount = "T5511", "-41.00" }), with(buy, func(r *extractedRow) { r.Reference = "T5512" })}, "Lines 1, 2"},
		{"the money of a trade on the day it settled", []string{"5 Mar Bought ACME 10 at 5.00", "Settled 9 Mar ACME 10 net 51.00"}, []extractedRow{
			with(buy, func(r *extractedRow) { r.PostedDate = "2026-03-09" })}, ""},
		{"trades of like units some days apart with each other's net", []string{"5 Mar Bought ACME 10 net 51.00\n9 Mar Bought ACME 10 net 41.00"}, []extractedRow{
			with(buy, func(r *extractedRow) { r.Amount = "-41.00" }), with(buy, func(r *extractedRow) { r.Date = "2026-03-09" })}, "Lines 1, 2"},
		{"the money of another trade", []string{"5 Mar Bought ACME 10 at 5.00 50.00\n5 Jun Bought ACME 10 at 5.10 51.00"}, []extractedRow{buy}, "Line 1"},
		{"units that are not printed", []string{"5 Mar Bought ACME 11 at 5.00 55.00"}, []extractedRow{buy}, "Line 1"},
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
					got = append(got, strings.Split(i.Message, ":")[0])
				}
			}
			if strings.Join(got, "; ") != tc.want {
				t.Errorf("notices for %q, want %q: %+v", got, tc.want, ext.Statement.Issues)
			}
		})
	}
}
