package ai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// datedOnceDocument is a checking statement for March 2026 whose three days
// print the date only on their first line. Descriptions wrap onto a second
// line with a reference number, and the statement prints its opening and
// closing balances.
func datedOnceDocument() ingestion.Document {
	text := strings.Join([]string{
		"Opening balance                     1,000.00",
		"03/01/2026  ATM Withdrawal            -40.00    960.00",
		"            Ref 100100",
		"            Northside Market          -25.50    934.50",
		"            REF: 552210",
		"03/02/2026  Payroll Deposit          +500.00  1,434.50",
		"            Ref 200200",
		"            Electric Company         -120.00  1,314.50",
		"            Ref 300300",
		"            Coffee Shop                -4.50  1,310.00",
		"03/03/2026  Rent Payment             -700.00    610.00",
		"            REF 400400",
		"            Refund Store              +12.00    622.00",
		"            Ref 500500",
		"            Phone Bill                -60.00    562.00",
		"Closing balance                       562.00",
	}, "\n")
	lines := strings.Split(text, "\n")
	page := ingestion.PDFPage{Number: 1, Text: text}
	for _, l := range lines {
		page.Lines = append(page.Lines, ingestion.PDFLine{Text: l})
	}
	return ingestion.Document{MIME: "application/pdf", PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{page}}}
}

func datedOnceParsed() *documentExtraction {
	return &documentExtraction{
		Statement: documentStatement{
			Institution: "Example Bank", AccountType: "checking", AccountLastFour: "****6789",
			Currency: "USD", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31",
			ClosingDate: "2026-03-31", PageCount: 1,
		},
		Pages: []documentPage{{Page: 1, Kind: "transactions", Rows: 8, Complete: true}},
		Rows: []extractedRow{
			{Date: "2026-03-01", Amount: "-40.00", Description: "ATM Withdrawal", Confidence: 1, Page: 1},
			{Date: "2026-03-01", Amount: "-25.50", Description: "Northside Market", Confidence: 1, Page: 1},
			{Date: "2026-03-02", Amount: "500.00", Description: "Payroll Deposit", Confidence: 1, Page: 1},
			{Date: "2026-03-02", Amount: "-120.00", Description: "Electric Company", Confidence: 1, Page: 1},
			{Date: "2026-03-02", Amount: "-4.50", Description: "Coffee Shop", Confidence: 1, Page: 1},
			{Date: "2026-03-03", Amount: "-700.00", Description: "Rent Payment", Confidence: 1, Page: 1},
			{Date: "2026-03-03", Amount: "12.00", Description: "Refund Store", Confidence: 1, Page: 1},
			{Date: "2026-03-03", Amount: "-60.00", Description: "Phone Bill", Confidence: 1, Page: 1},
		},
		Summary:        documentSummary{Opening: "1000.00", Net: "-438.00", Closing: "562.00"},
		ClosingBalance: "562.00", StatementDate: "2026-03-31",
	}
}

func sourceIssues(ext *ingestion.Extraction) []ingestion.StatementIssue {
	if ext.Statement == nil {
		return nil
	}
	return ext.Statement.Issues
}

// Acceptance 1: dates printed once per day, wrapped descriptions, reference
// numbers and printed opening/closing totals give no "not found" notice and
// prove every row.
func TestReadStatement_DatePrintedOncePerDayIsReady(t *testing.T) {
	parsed := datedOnceParsed()
	ext, err := buildExtraction(parsed, "pdf", datedOnceDocument(), "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range sourceIssues(ext) {
		if issue.Code == "source_mismatch" || issue.Code == "source_unverified" || issue.Code == "source_date_mismatch" {
			t.Errorf("row notice = %+v, want none", issue)
		}
	}
	if !ingestion.RowsAddUp(ext) {
		t.Errorf("rows do not prove the statement: issues=%+v", sourceIssues(ext))
	}
}

// Acceptance 2: one row amount read wrongly breaks the totals and still points
// at that row.
func TestReadStatement_WrongAmountNamesRow(t *testing.T) {
	parsed := datedOnceParsed()
	parsed.Rows[4].Amount = "-45.00"
	ext, err := buildExtraction(parsed, "pdf", datedOnceDocument(), "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	if ingestion.RowsAddUp(ext) {
		t.Fatal("wrong amount marked as proven")
	}
	want := false
	for _, issue := range sourceIssues(ext) {
		if issue.Code == "source_mismatch" && strings.Contains(issue.Message, "Line 5") {
			want = true
		}
	}
	if !want {
		t.Errorf("issues = %+v, want a source_mismatch naming line 5", sourceIssues(ext))
	}
}

// Acceptance 3: changing one row's date keeps the totals but the source line
// it is printed on has another date, so its date needs a look.
func TestReadStatement_WrongDateNamesRowDate(t *testing.T) {
	parsed := datedOnceParsed()
	parsed.Rows[4].Date = "2026-03-03"
	ext, err := buildExtraction(parsed, "pdf", datedOnceDocument(), "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	if !ingestion.RowsAddUp(ext) {
		t.Errorf("a wrong date left the rows unproven: issues=%+v", sourceIssues(ext))
	}
	found := false
	for _, issue := range sourceIssues(ext) {
		if issue.Code == "source_date_mismatch" && strings.Contains(issue.Message, "Line 5") {
			found = true
		}
	}
	if !found {
		t.Errorf("issues = %+v, want a source_date_mismatch naming line 5", sourceIssues(ext))
	}
}

// A posting date printed on the line is also that row's date.
func TestReadStatement_PostedDayMatchesLine(t *testing.T) {
	parsed := datedOnceParsed()
	parsed.Rows[4].Date = "2026-03-01"
	parsed.Rows[4].PostedDate = "2026-03-02"
	ext, err := buildExtraction(parsed, "pdf", datedOnceDocument(), "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range sourceIssues(ext) {
		if issue.Code == "source_date_mismatch" || issue.Code == "source_mismatch" {
			t.Errorf("row notice = %+v, want none for a posting date matching the line", issue)
		}
	}
}

// When the line cannot be identified the date is not guessed.
func TestReadStatement_UnknownDateLineIsNotGuessed(t *testing.T) {
	parsed := datedOnceParsed()
	parsed.Rows[4].Date = "2026-03-03"
	parsed.Rows[4].Description = "Unrelated Merchant"
	ext, err := buildExtraction(parsed, "pdf", datedOnceDocument(), "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range sourceIssues(ext) {
		if issue.Code == "source_date_mismatch" {
			t.Errorf("date notice without an identified line: %+v", issue)
		}
	}
}

// Acceptance 5: the model copies the printed account string; the code keeps
// only the last four digits and stores nothing else.
func TestReadStatement_AccountNumberKeepsLastFourOnly(t *testing.T) {
	for _, tc := range []struct{ printed, want string }{
		{"123-456789", "6789"},
		{"****6789", "6789"},
		{"xxxx-6789", "6789"},
		{"6789", "6789"},
		{"****9999", "9999"},
		{"123", ""},
		{"**12", ""},
		{"", ""},
	} {
		t.Run(tc.printed, func(t *testing.T) {
			parsed := datedOnceParsed()
			parsed.Statement.AccountLastFour = tc.printed
			ext, err := buildExtraction(parsed, "pdf", datedOnceDocument(), "native_pdf")
			if err != nil {
				t.Fatal(err)
			}
			if got := ext.Statement.AccountLastFour; got != tc.want {
				t.Fatalf("AccountLastFour = %q, want %q", got, tc.want)
			}
			if tc.printed != "" && tc.printed != tc.want {
				raw, err := json.Marshal(ext.Statement)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(raw), tc.printed) {
					t.Errorf("stored metadata still holds the printed account %q: %s", tc.printed, raw)
				}
			}
		})
	}
}

func TestStatementPromptCopiesPrintedAccount(t *testing.T) {
	p := strings.ToLower(statementSystemPrompt)
	if !strings.Contains(p, "account_last4") || !strings.Contains(p, "last four") || !strings.Contains(p, "as printed") && !strings.Contains(p, "exactly as printed") {
		t.Fatalf("statement prompt does not ask for the printed account string:\n%s", statementSystemPrompt)
	}
}

// Combination: two transactions on one day with the same amount and similar
// descriptions share a printed date; each still finds its own line.
func TestReadStatement_SameDaySameAmountDatePrintedOnce(t *testing.T) {
	doc := ingestion.Document{MIME: "application/pdf", PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{{
		Number: 1,
		Text:   "Opening balance 100.00\n03/01/2026  Coffee Shop  -4.50  95.50\n            Coffee Corner  -4.50  91.00\nClosing balance 91.00",
	}}}}
	parsed := &documentExtraction{
		Statement: documentStatement{AccountType: "checking", Currency: "USD", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31", ClosingDate: "2026-03-31", PageCount: 1},
		Pages:     []documentPage{{Page: 1, Kind: "transactions", Rows: 2, Complete: true}},
		Rows: []extractedRow{
			{Date: "2026-03-01", Amount: "-4.50", Description: "Coffee Shop", Confidence: 1, Page: 1},
			{Date: "2026-03-01", Amount: "-4.50", Description: "Coffee Corner", Confidence: 1, Page: 1},
		},
		Summary: documentSummary{Opening: "100.00", Net: "-9.00", Closing: "91.00"},
	}
	ext, err := buildExtraction(parsed, "pdf", doc, "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range sourceIssues(ext) {
		if issue.Code == "source_mismatch" || issue.Code == "source_date_mismatch" || issue.Code == "source_unverified" {
			t.Errorf("notice = %+v, want none for two like lines on one printed date", issue)
		}
	}
	if !ingestion.RowsAddUp(ext) || len(ext.Rows) != 2 {
		t.Errorf("rows = %d proven=%v, want 2 proven rows; issues=%+v", len(ext.Rows), ingestion.RowsAddUp(ext), sourceIssues(ext))
	}
}

// Combination: one amount read wrongly and another row left out leave the
// totals unbalanced and still name the wrong row.
func TestReadStatement_WrongAmountAndMissingRowNeedsLook(t *testing.T) {
	parsed := datedOnceParsed()
	parsed.Rows[4].Amount = "-45.00"
	parsed.Rows = append(parsed.Rows[:6], parsed.Rows[7:]...)
	ext, err := buildExtraction(parsed, "pdf", datedOnceDocument(), "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	if ingestion.RowsAddUp(ext) {
		t.Fatal("wrong amount with a missing row marked as proven")
	}
	named, unbalanced := false, false
	for _, issue := range sourceIssues(ext) {
		if issue.Code == "source_mismatch" && strings.Contains(issue.Message, "Line 5") {
			named = true
		}
		if issue.Code == "unbalanced" || issue.Code == "row_count_mismatch" {
			unbalanced = true
		}
	}
	if !named || !unbalanced {
		t.Errorf("issues = %+v, want a mismatch naming line 5 and an unbalanced or row-count notice", sourceIssues(ext))
	}
}

// A date inside a continuation line or inside an undated row's description is
// not the date that following rows inherit, and must not make a date notice.
func TestReadStatement_DatesInContinuationAndDescriptionDoNotOverride(t *testing.T) {
	doc := ingestion.Document{MIME: "application/pdf", PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{{
		Number: 1,
		Text: strings.Join([]string{
			"Opening balance                                  100.00",
			"03/01/2026  Card purchase STORE A               -12.00   88.00",
			"            authorized on 02/27 ref 123",
			"            02/27",
			"            02/27 promotion note",
			"            PURCHASE 02/27 STORE B                -8.00   80.00",
			"            Card purchase STORE C                 -5.00   75.00",
			"Closing balance                                   75.00",
		}, "\n"),
	}}}}
	parsed := &documentExtraction{
		Statement: documentStatement{AccountType: "checking", Currency: "USD", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31", ClosingDate: "2026-03-31", PageCount: 1},
		Pages:     []documentPage{{Page: 1, Kind: "transactions", Rows: 3, Complete: true}},
		Rows: []extractedRow{
			{Date: "2026-03-01", Amount: "-12.00", Description: "Card purchase STORE A", Confidence: 1, Page: 1},
			{Date: "2026-03-01", Amount: "-8.00", Description: "PURCHASE 02/27 STORE B", Confidence: 1, Page: 1},
			{Date: "2026-03-01", Amount: "-5.00", Description: "Card purchase STORE C", Confidence: 1, Page: 1},
		},
		Summary: documentSummary{Opening: "100.00", Net: "-25.00", Closing: "75.00"},
	}
	ext, err := buildExtraction(parsed, "pdf", doc, "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	for _, issue := range sourceIssues(ext) {
		if issue.Code == "source_mismatch" || issue.Code == "source_date_mismatch" || issue.Code == "source_unverified" {
			t.Errorf("notice = %+v, want none: continuation and description dates must not override the printed date", issue)
		}
	}
	if !ingestion.RowsAddUp(ext) || len(ext.Rows) != 3 {
		t.Errorf("rows = %d proven=%v, want 3 proven rows; issues=%+v", len(ext.Rows), ingestion.RowsAddUp(ext), sourceIssues(ext))
	}
}

// A row whose amount is printed in the opposite direction is still a source
// mismatch, but a different notice that keeps needing a look even when the
// totals fit (credit card and loan totals accept the opposite overall sign).
func TestReadStatement_OppositeAmountDirectionKeepsItsOwnNotice(t *testing.T) {
	doc := ingestion.Document{MIME: "application/pdf", PDF: &ingestion.PDFAnalysis{Pages: []ingestion.PDFPage{{
		Number: 1, Text: "Opening balance 100.00\n03/01/2026 Coffee -4.50 95.50\nClosing balance 95.50",
	}}}}
	parsed := &documentExtraction{
		Statement: documentStatement{AccountType: "credit_card", Currency: "USD", PeriodStart: "2026-03-01", PeriodEnd: "2026-03-31", ClosingDate: "2026-03-31", PageCount: 1},
		Pages:     []documentPage{{Page: 1, Kind: "transactions", Rows: 1, Complete: true}},
		Rows:      []extractedRow{{Date: "2026-03-01", Amount: "4.50", Description: "Coffee", Confidence: 1, Page: 1}},
		Summary:   documentSummary{Opening: "100.00", Net: "-4.50", Closing: "95.50"},
	}
	ext, err := buildExtraction(parsed, "pdf", doc, "native_pdf")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, issue := range sourceIssues(ext) {
		if issue.Code == "source_direction_mismatch" {
			found = true
		}
		if issue.Code == "source_mismatch" {
			t.Errorf("direction mismatch was folded into the hidden source_mismatch: %+v", issue)
		}
	}
	if !found {
		t.Errorf("issues = %+v, want a source_direction_mismatch", sourceIssues(ext))
	}
}
