package ingestion

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

var eqTestCols = [8]float64{30, 100, 250, 330, 410, 480, 550, 630}

const eqTestCharWidth = 4.5

type eqTestLine struct {
	cells map[int]string
	x     float64
	text  string
}

func eqTestHeader() []eqTestLine {
	return []eqTestLine{
		{cells: map[int]string{0: "Entry Date", 1: "Activity", 2: "Source", 3: "Cash", 4: "Number of", 5: "Share Price", 6: "Book Value", 7: "Market"}},
		{cells: map[int]string{4: "Shares", 7: "Value"}},
	}
}

func eqTestRow(cols map[int]string) eqTestLine { return eqTestLine{cells: cols} }

func eqTestPages(groups ...[]eqTestLine) []PDFPage {
	pages := make([]PDFPage, 0, len(groups))
	for pi, lines := range groups {
		page := PDFPage{Number: pi + 1, Width: 720, Height: 792}
		var texts []string
		y := 40.0
		for _, l := range lines {
			var words []PDFWord
			var parts []string
			if l.cells != nil {
				for col := 0; col < 8; col++ {
					cell := l.cells[col]
					if cell == "" {
						continue
					}
					x := eqTestCols[col]
					for _, w := range strings.Fields(cell) {
						words = append(words, PDFWord{XMin: x, XMax: x + float64(len(w))*eqTestCharWidth, YMin: y, YMax: y + 10, Text: w})
						x += float64(len(w))*eqTestCharWidth + 2
					}
					parts = append(parts, cell)
				}
			} else {
				x := l.x
				if x == 0 {
					x = 36
				}
				for _, w := range strings.Fields(l.text) {
					words = append(words, PDFWord{XMin: x, XMax: x + float64(len(w))*eqTestCharWidth, YMin: y, YMax: y + 10, Text: w})
					x += float64(len(w))*eqTestCharWidth + 2
				}
				parts = append(parts, l.text)
			}
			page.Lines = append(page.Lines, PDFLine{Y: y, X: eqTestCols[0], Text: strings.Join(parts, " "), Words: words})
			texts = append(texts, strings.Join(parts, " "))
			y += 14
		}
		page.Text = strings.Join(texts, "\n")
		pages = append(pages, page)
	}
	return pages
}

func eqTestStatementPages() []PDFPage {
	page1 := []eqTestLine{
		{text: "Example Holder\u200b Account Summary\u200b"},
		{text: "Summary Period: 01-Jan-2025 to 31-Dec-2025\u200b"},
		{text: "Account Number: XX-123456-78\u200b"},
		{text: "Company: ACME\u200b"},
		{text: "All currencies are in US Dollars unless specified."},
		{text: "Summary of Long Share Holding Account"},
		{text: "Share Units - Release (RB12345678)"},
		{text: "Release Price: $60.00 USD"},
		{text: "Number of Restricted Awards Released: 45"},
		{text: "Number of Restricted Awards Withheld: 15"},
		{text: "Number of Restricted Awards Issued: 30"},
	}
	page2 := append(append([]eqTestLine{{text: "Activity"}}, eqTestHeader()...),
		eqTestRow(map[int]string{0: "Stock: Cash - USD"}),
		eqTestRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 3: "$10.00", 7: "$10.00"}),
		eqTestRow(map[int]string{0: "10-Mar-2025", 1: "Cash Transfer In", 2: "Participant", 3: "$90.00"}),
		eqTestRow(map[int]string{0: "11-Mar-2025", 1: "Transfer out", 2: "Participant", 3: "$-90.00\u200b"}),
		eqTestRow(map[int]string{0: "10-Sep-2025", 1: "Cash Transfer In", 2: "Participant", 3: "$40.50"}),
		eqTestRow(map[int]string{0: "11-Sep-2025", 1: "Transfer out", 2: "Participant", 3: "$-40.50"}),
		eqTestRow(map[int]string{0: "20-Oct-2025", 1: "Cash Transfer In", 2: "Participant", 3: "$700.00"}),
		eqTestRow(map[int]string{0: "21-Oct-2025", 1: "Transfer out", 2: "Participant", 3: "$-700.00"}),
		eqTestRow(map[int]string{0: "31-Dec-2025", 1: "Closing Value", 3: "$10.00", 7: "$10.00"}),
		eqTestRow(map[int]string{0: "Stock: ACME - NYSE"}),
		eqTestRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 3: "$0.00", 4: "100.000000", 5: "$50.00", 6: "$5,000.00", 7: "$5,000.00"}),
		eqTestRow(map[int]string{0: "10-Mar-2025", 1: "Dividend (Cash)", 2: "Participant", 3: "$100.00"}),
		eqTestRow(map[int]string{0: "10-Mar-2025", 1: "IRS Nonresident Alien", 2: "Participant", 3: "$-10.00"}),
		eqTestLine{x: 110, text: "Withholding"},
		eqTestRow(map[int]string{0: "10-Mar-2025", 1: "Cash Transfer Out", 2: "Participant", 3: "$-90.00"}),
	)
	// This page repeats the column header and the Stock line of the same plan.
	page3 := append(append([]eqTestLine{{text: "Activity"}}, eqTestHeader()...),
		eqTestRow(map[int]string{0: "Stock: ACME - NYSE"}),
		eqTestRow(map[int]string{0: "15-Jul-2025", 1: "Release (RB12345678)", 2: "Participant", 4: "30.000000", 7: "$1,800.00"}),
		eqTestRow(map[int]string{0: "10-Sep-2025", 1: "Dividend (Cash)", 2: "Participant", 3: "$45.00"}),
		eqTestRow(map[int]string{0: "10-Sep-2025", 1: "IRS Nonresident Alien", 2: "Participant", 3: "$-4.50"}),
		eqTestLine{x: 110, text: "Withholding"},
		eqTestRow(map[int]string{0: "10-Sep-2025", 1: "Cash Transfer Out", 2: "Participant", 3: "$-40.50"}),
		eqTestRow(map[int]string{0: "20-Oct-2025", 1: "Sale", 2: "Participant", 3: "$700.00", 4: "-10.000000", 7: "$7,000.00"}),
		eqTestRow(map[int]string{0: "20-Oct-2025", 1: "Cash Transfer Out", 2: "Participant", 3: "$-700.00"}),
		eqTestRow(map[int]string{0: "31-Dec-2025", 1: "Closing Value", 3: "$0.00", 4: "120.000000", 5: "$70.00", 6: "$8,400.00", 7: "$8,400.00"}),
	)
	page4 := append(append([]eqTestLine{{text: "Activity"}}, eqTestHeader()...),
		eqTestRow(map[int]string{0: "Stock: Cash - USD"}),
		eqTestRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 3: "$5.00", 7: "$5.00"}),
		eqTestRow(map[int]string{0: "31-Dec-2025", 1: "Closing Value", 3: "$5.00", 7: "$5.00"}),
		eqTestRow(map[int]string{0: "Stock: ACME - NYSE"}),
		eqTestRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 3: "$0.00", 4: "10.000000", 5: "$50.00", 6: "$500.00", 7: "$500.00"}),
		eqTestRow(map[int]string{0: "30-Jun-2025", 1: "ESPP Purchase", 2: "Participant", 4: "5.000000", 7: "$350.00"}),
		eqTestRow(map[int]string{0: "31-Dec-2025", 1: "Closing Value", 3: "$0.00", 4: "15.000000", 5: "$70.00", 6: "$1,050.00", 7: "$1,050.00"}),
	)
	page5 := []eqTestLine{
		{text: "Withdrawal on March 10, 2025"},
		{text: "Settlement Date: 11-Mar-2025"},
		{text: "Gross Proceeds $90.00 USD"},
		{text: "Net Proceeds: $90.00 USD"},
	}
	return eqTestPages(page1, page2, page3, page4, page5)
}

func eqRowBy(t *testing.T, ext *Extraction, match func(ParsedRow) bool) ParsedRow {
	t.Helper()
	for _, r := range ext.Rows {
		if match(r) {
			return r
		}
	}
	t.Fatalf("no matching row in %d rows", len(ext.Rows))
	return ParsedRow{}
}

func TestEquityStatementReadsActivity(t *testing.T) {
	ext, problem := ReadEquityStatement(&PDFAnalysis{Pages: eqTestStatementPages()})
	if problem != nil {
		t.Fatal("valid Account Summary was not recognized")
	}
	if ext.Source != "pdf" || ext.Statement == nil || ext.Statement.AccountLastFour != "5678" || ext.Statement.Currency != "USD" {
		t.Fatalf("extraction metadata = %+v source=%q", ext.Statement, ext.Source)
	}
	if ext.Statement.Institution != "ACME" || ext.Statement.PeriodStart != "2025-01-01" || ext.Statement.PeriodEnd != "2025-12-31" {
		t.Errorf("statement header = %+v", ext.Statement)
	}
	// No AI call in local reading; one equity position with shares summed across plans.
	if len(ext.Positions) != 1 {
		t.Fatalf("positions = %+v, want one", ext.Positions)
	}
	p := ext.Positions[0]
	if p.Symbol != "ACME" || !p.Valid() || !p.Quantity.Equal(decimal.RequireFromString("135")) {
		t.Errorf("position = %+v", p)
	}
	if p.Value == nil || !p.Value.Equal(decimal.RequireFromString("9450")) {
		t.Errorf("position value = %v, want 9450", p.Value)
	}
	if !p.AsOf.Equal(time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("position as of = %s", p.AsOf)
	}

	// Internal stock/cash transfers cancel; real withdrawals and dividends stay.
	if rows := ext.Rows; len(rows) == 0 {
		t.Fatal("no rows")
	}
	dividends := 0
	for _, r := range ext.Rows {
		if r.Report() {
			continue
		}
		if !r.Valid() {
			t.Fatalf("invalid extracted row: %+v", r)
		}
		if r.Activity == "dividend" {
			dividends++
		}
	}
	if dividends != 2 {
		t.Errorf("dividend rows = %d, want 2", dividends)
	}
	div := eqRowBy(t, ext, func(r ParsedRow) bool {
		return r.Activity == "dividend" && r.Amount.Equal(decimal.RequireFromString("100"))
	})
	if div.Symbol != "" || !strings.Contains(div.Description, "ACME") {
		t.Errorf("dividend row = %+v", div)
	}
	withheld := eqRowBy(t, ext, func(r ParsedRow) bool {
		return r.Activity == "withholding" && r.Amount.Equal(decimal.RequireFromString("-10"))
	})
	if withheld.Symbol != "" || !strings.Contains(withheld.Description, "Withholding") {
		t.Errorf("withholding row = %+v", withheld)
	}
	release := eqRowBy(t, ext, func(r ParsedRow) bool { return strings.HasPrefix(r.Description, "Release (RB12345678)") })
	if release.Activity != "transfer" || release.Symbol != "ACME" || !release.Amount.Equal(decimal.RequireFromString("30")) ||
		release.Cash != nil || !strings.Contains(release.Description, "price 60.00") || !strings.Contains(release.Description, "withheld 15") {
		t.Errorf("release row = %+v", release)
	}
	espp := eqRowBy(t, ext, func(r ParsedRow) bool { return strings.Contains(r.Description, "ESPP Purchase") })
	if espp.Activity != "transfer" || espp.Symbol != "ACME" || !espp.Amount.Equal(decimal.RequireFromString("5")) || espp.Cash != nil {
		t.Errorf("ESPP row = %+v", espp)
	}
	sale := eqRowBy(t, ext, func(r ParsedRow) bool { return r.Activity == "sell" })
	if sale.Symbol != "ACME" || !sale.Amount.Equal(decimal.RequireFromString("-10")) || sale.Cash == nil || !sale.Cash.Equal(decimal.RequireFromString("700")) {
		t.Errorf("sale row = %+v", sale)
	}
	// Withdrawals: three real Cash-section transfer-out rows, pair transfers removed.
	var withdrawals []ParsedRow
	for _, r := range ext.Rows {
		if r.Activity == "withdrawal" {
			withdrawals = append(withdrawals, r)
		}
	}
	if len(withdrawals) != 3 || !withdrawals[0].Amount.Equal(decimal.RequireFromString("-90")) ||
		!withdrawals[1].Amount.Equal(decimal.RequireFromString("-40.5")) || !withdrawals[2].Amount.Equal(decimal.RequireFromString("-700")) {
		t.Errorf("withdrawals = %+v", withdrawals)
	}
	if !strings.Contains(withdrawals[0].Description, "gross $90.00") {
		t.Errorf("withdrawal description = %q", withdrawals[0].Description)
	}
	totalCash := decimal.Zero
	for _, r := range ext.Rows {
		switch r.Activity {
		case "withdrawal":
			totalCash = totalCash.Add(r.Amount)
		case "dividend", "withholding":
			totalCash = totalCash.Add(r.Amount)
		case "sell":
			totalCash = totalCash.Add(*r.Cash)
		}
	}
	if !totalCash.IsZero() {
		t.Errorf("recorded cash flows net %s, want 0 (opening 15 = closing 15)", totalCash)
	}
	for _, r := range ext.Rows {
		if r.Activity == "opening" && r.Symbol == "" && !r.Amount.Equal(decimal.RequireFromString("15")) {
			t.Errorf("cash opening = %s, want 15", r.Amount)
		}
		if r.Activity == "closing" && r.Symbol == "" && !r.Amount.Equal(decimal.RequireFromString("15")) {
			t.Errorf("cash closing = %s, want 15", r.Amount)
		}
		if r.Activity == "opening" && r.Symbol == "ACME" && !r.Amount.Equal(decimal.RequireFromString("110")) {
			t.Errorf("ACME opening = %s, want 110", r.Amount)
		}
		if r.Activity == "closing" && r.Symbol == "ACME" && !r.Amount.Equal(decimal.RequireFromString("135")) {
			t.Errorf("ACME closing = %s, want 135", r.Amount)
		}
	}
}

func TestEquityStatementCashInStockSection(t *testing.T) {
	// A dividend and tax left in the stock section's own cash column are
	// still account cash: both sections' opening/closing cash must appear in
	// the single opening/closing evidence pair, not only the Cash section's.
	pages := eqTestPages(
		[]eqTestLine{
			{text: "Example Holder Account Summary"},
			{text: "Summary Period: 01-Jan-2025 to 31-Dec-2025"},
			{text: "Account Number: XX-123456-78"},
			{text: "Company: ACME"},
			{text: "Activity"},
			eqTestHeader()[0],
			eqTestHeader()[1],
			eqTestRow(map[int]string{0: "Stock: Cash - USD"}),
			eqTestRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 3: "$5.00", 7: "$5.00"}),
			eqTestRow(map[int]string{0: "31-Dec-2025", 1: "Closing Value", 3: "$5.00", 7: "$5.00"}),
			eqTestRow(map[int]string{0: "Stock: ACME - NYSE"}),
			eqTestRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 3: "$0.00", 4: "10.000000", 5: "$50.00", 6: "$500.00", 7: "$500.00"}),
			eqTestRow(map[int]string{0: "10-Mar-2025", 1: "Dividend (Cash)", 2: "Participant", 3: "$100.00"}),
			eqTestRow(map[int]string{0: "10-Mar-2025", 1: "IRS Nonresident Alien Withholding", 2: "Participant", 3: "$-10.00"}),
			eqTestRow(map[int]string{0: "31-Dec-2025", 1: "Closing Value", 3: "$90.00", 4: "10.000000", 5: "$60.00", 6: "$600.00", 7: "$600.00"}),
		},
	)
	ext, problem := ReadEquityStatement(&PDFAnalysis{Pages: pages})
	if problem != nil {
		t.Fatal("statement with cash left in a stock section was not recognized")
	}
	open, close := decimal.Zero, decimal.Zero
	for _, r := range ext.Rows {
		if r.Activity == "opening" && r.Symbol == "" {
			open = open.Add(r.Amount)
		}
		if r.Activity == "closing" && r.Symbol == "" {
			close = close.Add(r.Amount)
		}
	}
	if !open.Equal(decimal.RequireFromString("5")) || !close.Equal(decimal.RequireFromString("95")) {
		t.Errorf("cash opening/closing = %s/%s, want 5/95", open, close)
	}
	var dividend, tax bool
	for _, r := range ext.Rows {
		if r.Activity == "dividend" && r.Symbol == "" && r.Amount.Equal(decimal.RequireFromString("100")) {
			dividend = true
		}
		if r.Activity == "withholding" && r.Symbol == "" && r.Amount.Equal(decimal.RequireFromString("-10")) {
			tax = true
		}
	}
	if !dividend || !tax {
		t.Errorf("cash flows from stock section missing: dividend=%v tax=%v rows=%+v", dividend, tax, ext.Rows)
	}
}

func eqAddTextLines(page *PDFPage, texts ...string) {
	y := 40.0
	if len(page.Lines) > 0 {
		y = page.Lines[len(page.Lines)-1].Y + 14
	}
	for _, text := range texts {
		var words []PDFWord
		x := 36.0
		for _, w := range strings.Fields(text) {
			words = append(words, PDFWord{XMin: x, XMax: x + float64(len(w))*eqTestCharWidth, YMin: y, YMax: y + 10, Text: w})
			x += float64(len(w))*eqTestCharWidth + 2
		}
		page.Lines = append(page.Lines, PDFLine{Y: y, X: 36, Text: text, Words: words})
		page.Text += "\n" + text
		y += 14
	}
}

func TestEquityStatementReadsUnvestedShareUnits(t *testing.T) {
	withTable := func(extra ...string) *Extraction {
		pages := eqTestStatementPages()
		eqAddTextLines(&pages[0],
			"Summary of Share Units (RSU)",
			"Grant Name Market Price At Time Of Total Share Units Share Units Distributed Share Units Forfeited Share Units Outstanding",
			"Grant Accumulated",
			"2031-1-RSU-1 $10.00 200 50 0 150",
			"2031-1-RSU-P $12.00 100 100 0 25",
			"200 50 0 175",
		)
		if len(extra) > 0 {
			eqAddTextLines(&pages[0], extra...)
		}
		ext, problem := ReadEquityStatement(&PDFAnalysis{Pages: pages})
		if problem != nil {
			t.Fatal("statement with Share Units table was not recognized")
		}
		return ext
	}
	ext := withTable()
	if len(ext.Vesting) != 1 {
		t.Fatalf("vesting = %+v, want one split", ext.Vesting)
	}
	v := ext.Vesting[0]
	if v.Symbol != "ACME" || !v.VestedQuantity.Equal(decimal.RequireFromString("135")) ||
		!v.UnvestedQuantity.Equal(decimal.RequireFromString("175")) ||
		!v.AsOf.Equal(time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("vesting split = %+v", v)
	}
	for _, issue := range ext.Statement.Issues {
		if issue.Code == "options_excluded" {
			t.Fatalf("unexpected options notice without an options table: %+v", issue)
		}
	}

	// An options table is mentioned in the preview and never counted.
	opts := withTable(
		"Summary of Non-Qualified Options",
		"Grant Name Grant Price Options Granted Options Exercised Options Outstanding",
		"2031-1 $40.00 1,000 900 100",
	)
	if len(opts.Vesting) != 1 || !opts.Vesting[0].UnvestedQuantity.Equal(decimal.RequireFromString("175")) {
		t.Errorf("options changed unvested units: %+v", opts.Vesting)
	}
	foundNotice := false
	for _, issue := range opts.Statement.Issues {
		if issue.Code == "options_excluded" && strings.Contains(strings.ToLower(issue.Message), "option") {
			foundNotice = true
		}
	}
	if !foundNotice {
		t.Errorf("options table produced no preview notice: %+v", opts.Statement.Issues)
	}

	// A printed zero is a known split.
	zeroPages := eqTestStatementPages()
	eqAddTextLines(&zeroPages[0],
		"Summary of Share Units (RSU)",
		"Grant Name Market Price At Time Of Total Share Units Share Units Distributed Share Units Forfeited Share Units Outstanding",
		"2031-1-RSU-1 $10.00 200 200 0 0",
	)
	zero, problem := ReadEquityStatement(&PDFAnalysis{Pages: zeroPages})
	if problem != nil || len(zero.Vesting) != 1 || !zero.Vesting[0].UnvestedQuantity.IsZero() {
		t.Fatalf("printed zero outstanding = %+v problem=%v", zero, problem)
	}

	// Without the table no vesting split is invented.
	plainPages := eqTestStatementPages()
	plain, problem := ReadEquityStatement(&PDFAnalysis{Pages: plainPages})
	if problem != nil || len(plain.Vesting) != 0 {
		t.Fatalf("statement without Share Units table has vesting %+v", plain.Vesting)
	}
}

func eqTestRealPDF(t *testing.T, pages []PDFPage) []byte {
	t.Helper()
	objects := map[int][]byte{}
	objects[1] = []byte("<< /Type /Catalog /Pages 2 0 R >>")
	var kids []string
	nextID := 3
	for _, page := range pages {
		pageID := nextID
		contentID := nextID + 1
		nextID += 2
		kids = append(kids, fmt.Sprintf("%d 0 R", pageID))
		var content strings.Builder
		for _, l := range page.Lines {
			// Join words of one cell back into one text run so the generated
			// PDF has real spaces between cells, like a statement prints.
			type cellRun struct {
				x     float64
				words []string
			}
			var runs []*cellRun
			colOf := func(x float64) int {
				col := 0
				for k, a := range eqTestCols {
					if x+2 >= a {
						col = k
					} else {
						break
					}
				}
				return col
			}
			for _, w := range l.Words {
				c := colOf(w.XMin)
				if len(runs) > 0 && colOf(runs[len(runs)-1].x) == c {
					// same column; if there is another column's run after, start new cell
					if len(runs) == 1 || colOf(runs[len(runs)-1].x) == c {
						last := runs[len(runs)-1]
						if last.x <= w.XMin && (len(runs) == 1 || colOf(runs[len(runs)-2].x) <= c) {
							last.words = append(last.words, w.Text)
							continue
						}
					}
				}
				runs = append(runs, &cellRun{x: w.XMin, words: []string{w.Text}})
			}
			for _, r := range runs {
				word := strings.NewReplacer("\u200b", "", "\ufeff", "", "\\", "\\\\", "(", "\\(", ")", "\\)").Replace(strings.Join(r.words, " "))
				py := 792.0 - l.Y - 8
				fmt.Fprintf(&content, "BT /F1 9 Tf 1 0 0 1 %.2f %.2f Tm (%s) Tj ET\n", r.x, py, word)
			}
		}
		objects[pageID] = []byte(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 720 792] /Resources << /Font << /F1 %d 0 R >> >> /Contents %d 0 R >>", 3+2*len(pages), contentID))
		objects[contentID] = []byte(fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", content.Len(), content.String()))
	}
	objects[2] = []byte(fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(pages)))
	fontID := 3 + 2*len(pages)
	objects[fontID] = []byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>")
	var buf bytes.Buffer
	buf.WriteString("%PDF-1.4\n")
	offsets := map[int]int{}
	for id := 1; id <= fontID; id++ {
		if _, ok := objects[id]; !ok {
			continue
		}
		offsets[id] = buf.Len()
		fmt.Fprintf(&buf, "%d 0 obj\n", id)
		buf.Write(objects[id])
		buf.WriteString("\nendobj\n")
	}
	xref := buf.Len()
	fmt.Fprintf(&buf, "xref\n0 %d\n0000000000 65535 f \n", fontID+1)
	for id := 1; id <= fontID; id++ {
		if off, ok := offsets[id]; ok {
			fmt.Fprintf(&buf, "%010d 00000 n \n", off)
		} else {
			buf.WriteString("0000000000 65535 f \n")
		}
	}
	fmt.Fprintf(&buf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", fontID+1, xref)
	return buf.Bytes()
}

func TestEquityStatementReadsRealPDF(t *testing.T) {
	pdfBytes := eqTestRealPDF(t, eqTestStatementPages())
	path := filepath.Join(t.TempDir(), "synthetic-equity.pdf")
	if err := os.WriteFile(path, pdfBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	pdf, err := AnalyzePDF(path)
	if errors.Is(err, ErrPDFToolsUnavailable) {
		t.Skip("poppler tools are not installed on this host")
	}
	if err != nil {
		t.Fatalf("AnalyzePDF: %v", err)
	}
	ext, problem := ReadEquityStatement(pdf)
	if problem != nil {
		t.Fatalf("real generated Account Summary PDF was not recognized (%d pages)", len(pdf.Pages))
	}
	if len(ext.Positions) != 1 || !ext.Positions[0].Quantity.Equal(decimal.RequireFromString("135")) {
		t.Errorf("positions = %+v", ext.Positions)
	}
	var dividends, withdrawals int
	for _, r := range ext.Rows {
		if r.Activity == "dividend" {
			dividends++
		}
		if r.Activity == "withdrawal" {
			withdrawals++
		}
	}
	if dividends != 2 || withdrawals != 3 {
		t.Errorf("dividends=%d withdrawals=%d, want 2/3; rows=%+v", dividends, withdrawals, ext.Rows)
	}
}

func TestEquityStatementLongHistory(t *testing.T) {
	// 40 pages of the same layout: every plan transfers one ACME share in,
	// with the same date and amount. All pages are read; none merge the
	// separate same-day rows and no model is involved.
	const pages = 40
	var groups [][]eqTestLine
	for i := 0; i < pages; i++ {
		var page []eqTestLine
		if i == 0 {
			page = append(page,
				eqTestLine{text: "Example Holder Account Summary"},
				eqTestLine{text: "Summary Period: 01-Jan-2025 to 31-Dec-2025"},
				eqTestLine{text: "Account Number: XX-123456-78"},
				eqTestLine{text: "Company: ACME"},
			)
		}
		page = append(page, eqTestLine{text: "Activity"})
		page = append(page, eqTestHeader()...)
		page = append(page,
			eqTestRow(map[int]string{0: "Stock: ACME - NYSE"}),
			eqTestRow(map[int]string{0: "01-Jan-2025", 1: "Opening Value", 4: "1.000000", 5: "$10.00", 7: "$10.00"}),
			eqTestRow(map[int]string{0: "15-Jul-2025", 1: "Release (R" + fmt.Sprint(i+1) + ")", 2: "Participant", 4: "1.000000", 7: "$10.00"}),
			eqTestRow(map[int]string{0: "31-Dec-2025", 1: "Closing Value", 4: "2.000000", 5: "$10.00", 7: "$20.00"}),
		)
		groups = append(groups, page)
	}
	ext, problem := ReadEquityStatement(&PDFAnalysis{Pages: eqTestPages(groups...)})
	if problem != nil {
		t.Fatalf("%d-page Account Summary was not recognized", pages)
	}
	if len(ext.Positions) != 1 || !ext.Positions[0].Quantity.Equal(decimal.RequireFromString("80")) {
		t.Errorf("positions = %+v, want one ACME holding of 80", ext.Positions)
	}
	var releases int
	for _, r := range ext.Rows {
		if r.Activity == "transfer" && r.Symbol == "ACME" && r.Amount.Equal(decimal.RequireFromString("1")) {
			releases++
		}
	}
	if releases != pages {
		t.Errorf("release rows = %d, want %d separate rows", releases, pages)
	}
}

func TestEquityStatementFallsBack(t *testing.T) {
	// Changing one activity quantity so a section no longer adds up makes the
	// local reader decline the file instead of returning partial rows.
	broken := eqTestStatementPages()
	for pi := range broken {
		for li := range broken[pi].Lines {
			line := &broken[pi].Lines[li]
			if strings.Contains(line.Text, "Release (RB12345678)") {
				for wi := range line.Words {
					if line.Words[wi].Text == "30.000000" {
						line.Words[wi].Text = "31.000000"
					}
				}
			}
		}
	}
	if ext, problem := ReadEquityStatement(&PDFAnalysis{Pages: broken}); problem == nil || ext != nil {
		t.Fatalf("mismatched section returned problem=%v ext=%+v, want a problem", problem, ext)
	}

	// A Statement of Account layout without Activity tables is another format
	// and names what is missing.
	other := eqTestPages([]eqTestLine{
		{text: "Example Holder Statement of Account"},
		{text: "Statement Period: 01-Mar-2031 to 31-Aug-2031"},
		{text: "Account Number: CS-123456-01"},
		{text: "Company: Example Corp."},
		{text: "Summary of Share Units (RSU)"},
		{text: "Grant Name Market Price At Time Of Grant Total Share Units Share Units Distributed Share Units Forfeited Share Units Outstanding"},
		{text: "2031-1-RSU-1 $10.00 200 50 0 150"},
	})
	if ext, problem := ReadEquityStatement(&PDFAnalysis{Pages: other}); problem == nil || ext != nil {
		t.Fatalf("Statement of Account layout returned problem=%v ext=%+v, want a problem", problem, ext)
	}
}
