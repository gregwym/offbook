package ingestion

import (
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

// eqLayout draws synthetic statements in layouts other than the common one.
// Cells are separated by "|"; a line without one is plain text.
type eqLayout struct {
	x     []float64
	right bool // cells after the third end at the next column instead
}

var eqWide = eqLayout{x: []float64{30, 100, 250, 330, 410, 480, 550, 630}}

func (l eqLayout) pages(texts ...string) []PDFPage {
	pages := make([]PDFPage, 0, len(texts))
	for i, text := range texts {
		page := PDFPage{Number: i + 1, Width: 720, Height: 792, Text: text}
		y := 40.0
		for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
			var words []PDFWord
			add := func(cell string, x float64) {
				for _, w := range strings.Fields(cell) {
					words = append(words, PDFWord{XMin: x, XMax: x + float64(len(w))*eqTestCharWidth, YMin: y, YMax: y + 10, Text: w})
					x += float64(len(w))*eqTestCharWidth + 2
				}
			}
			cells := strings.Split(strings.TrimSpace(line), "|")
			for k, cell := range cells {
				cell = strings.TrimSpace(cell)
				x := l.x[k]
				if l.right && k > 2 && len(cells) > 1 {
					x = l.x[k] + 45 - float64(len(cell))*eqTestCharWidth
				}
				add(cell, x)
			}
			page.Lines = append(page.Lines, PDFLine{Y: y, X: 30, Text: strings.ReplaceAll(line, "|", " "), Words: words})
			y += 14
		}
		pages = append(pages, page)
	}
	return pages
}

const (
	eqTop = `Example Holder Account Summary
		Summary Period: 01-Jan-2025 to 31-Dec-2025
		Account Number: XX-123456-78
		`
	eqHead = `Entry Date|Activity|Source|Cash|Number of|Share Price|Book Value|Market
		||||Shares|||Value
		`
	eqHeld = `Stock: ACME - NYSE
		01-Jan-2025|Opening Value||$0.00|100.000|$50.00|$5,000.00|$5,000.00
		15-Jul-2025|Release (RB1)|Participant||30.000|||$1,800.00
		31-Dec-2025|Closing Value||$0.00|130.000|$70.00|$9,100.00|$9,100.00
		`
)

func TestEquityStatementLayouts(t *testing.T) {
	noSource := eqLayout{x: []float64{30, 110, 270, 370, 470, 570}}
	tests := []struct {
		name   string
		layout eqLayout
		pages  []string
		shares string // ACME at closing
		cash   string // closing cash, when any is printed
		rows   []string
		start  string
	}{
		{
			name: "period missing", layout: eqWide,
			pages:  []string{"Example Holder Account Summary\n" + eqHead + eqHeld},
			shares: "130", cash: "0", rows: []string{"transfer 30"}, start: "2025-01-01",
		},
		{
			name: "period on two lines", layout: eqWide,
			pages:  []string{"Statement of Account\nStatement Period: Jan 1, 2025\n- December 31, 2025\n" + eqHead + eqHeld},
			shares: "130", cash: "0", rows: []string{"transfer 30"}, start: "2025-01-01",
		},
		{
			name: "heading starts above its main line", layout: eqWide,
			pages: []string{eqTop + `Entry||||Number of|Share|Book|Market
				Date|Activity|Source|Cash|Shares|Price|Value|Value
				` + eqHeld},
			shares: "130", cash: "0", rows: []string{"transfer 30"},
		},
		{
			name: "no source, price or book value column", layout: noSource,
			pages: []string{eqTop + `Date|Activity|Cash|Shares|Market Value
				Stock : Example Corp. (ACME)
				1-Jan-2025|Opening Value|$0.00|100|$5,000.00
				15-Jul-2025|Release (RB1)||30|$1,800.00
				31-Dec-2025|Closing Value|$0.00|130|$9,100.00`},
			shares: "130", cash: "0", rows: []string{"transfer 30"},
		},
		{
			name: "numbers aligned right", layout: eqLayout{x: eqWide.x, right: true},
			pages: []string{eqTop + eqHead + `Stock: ACME - NYSE
				01-Jan-2025|Opening Value||$0.00|100.000000|$50.00|$5,000.00|$5,000.00
				20-Oct-2025|Sale|Participant|$14,000.00|-20.000000|||$14,000.00
				31-Dec-2025|Closing Value||$14,000.00|80.000000|$70.00|$5,600.00|$5,600.00`},
			shares: "80", cash: "14000", rows: []string{"sell -20 / 14000"},
		},
		{
			name: "numeric dates", layout: eqWide,
			pages: []string{"Account Summary\n" + eqHead + `Stock: ACME - NYSE
				01/01/2025|Opening Value|||100.000
				03/04/2025|Release (RB1)|||30.000
				12/31/2025|Closing Value|||130.000`},
			shares: "130", rows: []string{"transfer 30"}, start: "2025-01-01",
		},
		{
			name: "date broken after its hyphen", layout: eqWide,
			pages: []string{eqTop + eqHead + `Stock: ACME - NYSE
				01-Jan-|Opening Value|||100.000
				2025
				15-Jul-|Share Deposit From|||30.000
				2025|Prior Plan
				31-Dec-|Closing Value|||130.000
				2025`},
			shares: "130", rows: []string{"transfer 30"},
		},
		{
			name: "label repeated after a page break", layout: eqWide,
			pages: []string{eqTop + eqHead + `Stock: ACME - NYSE
				01-Jan-2025|Opening Value||$0.00|100.000
				15-Jul-2025|Release (RB1)|||30.000`,
				"Example Holder Account Summary\nPage 2 of 2\n" + eqHead + `Stock: ACME - NYSE (continued)
				15-Aug-2025|Release (RB2)|||20.000
				31-Dec-2025|Closing Value||$0.00|150.000`},
			shares: "150", cash: "0", rows: []string{"transfer 30", "transfer 20"},
		},
		{
			name: "newest change first", layout: eqWide,
			pages: []string{eqTop + eqHead + `Stock: ACME - NYSE
				31-Dec-2025|Closing Value||$0.00|150.000
				15-Aug-2025|Release (RB2)|||20.000
				15-Jul-2025|Release (RB1)|||30.000
				01-Jan-2025|Opening Value||$0.00|100.000`},
			shares: "150", cash: "0", rows: []string{"transfer 20", "transfer 30"},
		},
		{
			name: "only opening and closing", layout: eqWide,
			pages: []string{eqTop + eqHead + `Stock: ACME - NYSE
				01-Jan-2025|Opening Value||$0.00|100.000|$50.00|$5,000.00|$5,000.00
				31-Dec-2025|Closing Value||$0.00|100.000|$70.00|$5,000.00|$7,000.00`},
			shares: "100", cash: "0",
		},
		{
			name: "nothing held before", layout: eqWide,
			pages: []string{eqTop + eqHead + `Stock: ACME - NYSE
				15-Jul-2025|Release (RB1)|||30.000
				31-Dec-2025|Closing Value||$0.00|30.000
				Withdrawal on March 10, 2025
				|||$90.00`},
			shares: "30", cash: "0", rows: []string{"transfer 30"}, start: "2025-01-01",
		},
		{
			name: "employer's own activity names", layout: eqWide,
			pages: []string{eqTop + eqHead + `Stock: ACME - NYSE
				01-Jan-2025|Opening Value||$500.00|100.000
				10-Mar-2025|Reinvested Dividend||$-100.00|2.000
				11-Mar-2025|Matching Contribution|||8.000
				12-Mar-2025|Liquidation||$700.00|-10.000
				13-Mar-2025|Plan Merger||$50.00|1.000
				31-Dec-2025|Closing Value||$1,150.00|101.000`},
			shares: "101", cash: "1150",
			rows: []string{"buy 2 / -100", "transfer 8", "sell -10 / 700", "transfer 1", "deposit 50"},
		},
		{
			name: "empty cash section in another currency", layout: eqWide,
			pages: []string{eqTop + eqHead + `Stock: Cash - CAD
				01-Jan-2025|Opening Value||$0.00
				31-Dec-2025|Closing Value||$0.00
				Stock: Cash - USD
				01-Jan-2025|Opening Value||5.00 USD
				31-Dec-2025|Closing Value||US$5.00
				` + eqHeld},
			shares: "130", cash: "5", rows: []string{"transfer 30"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ext, problem := ReadEquityStatement(&PDFAnalysis{Pages: tt.layout.pages(tt.pages...)})
			if ext == nil {
				t.Fatalf("not read: %+v", problem)
			}
			if tt.start != "" && ext.Statement.PeriodStart != tt.start {
				t.Errorf("period starts %s, want %s", ext.Statement.PeriodStart, tt.start)
			}
			if len(ext.Positions) != 1 || ext.Positions[0].Symbol != "ACME" || !ext.Positions[0].Quantity.Equal(decimal.RequireFromString(tt.shares)) {
				t.Errorf("positions = %+v, want ACME %s", ext.Positions, tt.shares)
			}
			var rows []string
			cash := ""
			for _, r := range ext.Rows {
				if !r.Valid() {
					t.Errorf("invalid row %+v", r)
				}
				switch {
				case r.Activity == "closing" && r.Symbol == "":
					cash = r.Amount.String()
				case r.Activity == "opening" || r.Activity == "closing":
				case r.Activity == "buy" || r.Activity == "sell":
					rows = append(rows, r.Activity+" "+r.Amount.String()+" / "+r.Cash.String())
				default:
					rows = append(rows, r.Activity+" "+r.Amount.String())
				}
			}
			if cash != tt.cash || strings.Join(rows, ", ") != strings.Join(tt.rows, ", ") {
				t.Errorf("cash %q rows %q, want %q %q", cash, rows, tt.cash, tt.rows)
			}
		})
	}
}

func TestEquityStatementProblems(t *testing.T) {
	section := func(rows string) []string { return []string{eqTop + eqHead + "Stock: ACME - NYSE\n" + rows} }
	tests := []struct {
		name  string
		pages []string
		want  *StatementProblem
	}{
		{
			name:  "bank statement with an account summary",
			pages: []string{"Example Bank\nAccount Summary\nStatement Period: 01-Jan-2025 to 31-Jan-2025\nOpening balance $10.00\nClosing balance $20.00"},
		},
		{
			name:  "equity plan statement without activity",
			pages: []string{eqTop + "Summary of Share Units (RSU)\nThere were no transactions in this period"},
			want:  &StatementProblem{Code: eqNoActivity},
		},
		{
			name:  "unknown headings",
			pages: []string{eqTop + "Posted|What|Who|Money|Pieces\n" + eqHeld},
			want:  &StatementProblem{Code: eqBadColumns},
		},
		{
			name:  "dates that fit two orders",
			pages: section("01/01/2025|Opening Value|||100.000\n03/04/2025|Release|||30.000\n12/12/2025|Closing Value|||130.000"),
			want:  &StatementProblem{Code: eqBadDates, Section: 1, Page: 1},
		},
		{
			name:  "shares differ in the second section",
			pages: []string{eqTop + eqHead + eqHeld, eqHead + strings.Replace(eqHeld, "|30.000|", "|31.000|", 1)},
			want:  &StatementProblem{Code: eqSharesDiffer, Section: 2, Page: 2},
		},
		{
			name:  "cash differs",
			pages: section("01-Jan-2025|Opening Value||$1.00|100.000\n31-Dec-2025|Closing Value||$2.00|100.000"),
			want:  &StatementProblem{Code: eqCashDiffers, Section: 1, Page: 1},
		},
		{
			name:  "no closing value",
			pages: section("01-Jan-2025|Opening Value||$1.00|100.000"),
			want:  &StatementProblem{Code: eqNoClosing, Section: 1, Page: 1},
		},
		{
			name:  "undated changes that cancel out",
			pages: section("01-Jan-2025|Opening Value||$1.00|100.000\n(pending)|Deposit||$90.00\n(pending)|Withdrawal||$-90.00\n31-Dec-2025|Closing Value||$1.00|100.000"),
			want:  &StatementProblem{Code: eqBadRow, Section: 1, Page: 1},
		},
		{
			name:  "shares printed where the price belongs",
			pages: section("01-Jan-2025|Opening Value||||100.000||$5,000.00\n31-Dec-2025|Closing Value||||100.000||$7,000.00"),
			want:  &StatementProblem{Code: eqBadColumns},
		},
		{
			name: "cash in two currencies",
			pages: []string{eqTop + eqHead + `Stock: Cash - CAD
				01-Jan-2025|Opening Value||$3.00
				31-Dec-2025|Closing Value||$3.00
				` + eqHeld},
			want: &StatementProblem{Code: eqCurrencies, Section: 1, Page: 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ext, problem := ReadEquityStatement(&PDFAnalysis{Pages: eqWide.pages(tt.pages...)})
			if ext != nil {
				t.Fatalf("read %+v", ext.Rows)
			}
			if tt.want == nil {
				if problem != nil {
					t.Fatalf("problem = %+v, want none", problem)
				}
				return
			}
			if problem == nil || *problem != *tt.want {
				t.Fatalf("problem = %+v, want %+v", problem, tt.want)
			}
			if reason := problem.Reason(); strings.Contains(reason, "ACME") || strings.Contains(reason, "one Offbook knows") {
				t.Errorf("reason = %q", reason)
			}
		})
	}
}
