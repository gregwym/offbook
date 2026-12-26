package ingestion

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// told is one line as a reader reports it: table, page, day, activity,
// quantity, cash, reference, then the figures of a release or sale by name.
func told(t *testing.T, text string) (ParsedRow, ShareLine, bool) {
	t.Helper()
	f := strings.Split(text, "|")
	for len(f) < 9 {
		f = append(f, "")
	}
	for i := range f {
		f[i] = strings.TrimSpace(f[i])
	}
	facts := ShareFacts{Table: f[0], Security: f[7]}
	for _, figure := range strings.Fields(f[8]) {
		name, value, _ := strings.Cut(figure, "=")
		*map[string]*string{"released": &facts.Released, "withheld": &facts.Withheld, "sold": &facts.Sold, "kept": &facts.Kept,
			"proceeds": &facts.Proceeds, "fees": &facts.Fees, "paid": &facts.PaidOut}[name] = value
	}
	row := NewRow(1, f[2], f[5], f[3], 0.9)
	row.Page, row.Reference = int(f[1][0]-'0'), f[6]
	line, ok := NewShareLine(row, f[3], "", f[4], f[5], facts)
	return row, line, ok
}

func booked(rows []ParsedRow) []string {
	var out []string
	for _, r := range rows {
		if r.Report() {
			continue
		}
		text := r.Date.Format(time.DateOnly) + " " + r.Symbol + " " + r.Amount.String()
		if r.Cash != nil {
			text += " for " + r.Cash.String()
		}
		if r.Err != "" {
			text += " error: " + r.Err
		}
		out = append(out, strings.ReplaceAll(text, "  ", " "))
	}
	return out
}

func TestMergeShares(t *testing.T) {
	held := func(shares string) []ParsedPosition {
		return []ParsedPosition{NewPosition(1, "KTE", "Kite Lab Inc.", "equity", shares, "", "", "2026-12-31", time.Time{}, 1)}
	}
	for _, tc := range []struct {
		name      string
		lines     []string
		positions []ParsedPosition
		want      []string
		notices   []string // a part of each
	}{
		{"a release without details is one net entry", []string{
			"activity|1|2026-01-01|opening|0|||Kite Lab",
			"activity|1|2026-03-10|release|64||R-1|Kite Lab",
			"activity|1|2026-12-31|closing|64|||Kite Lab",
		}, held("64"), []string{"2026-03-10 KTE 64"}, nil},
		{"the list alone tells the whole release", []string{
			"list|1|2026-03-10|release|||R-1|Kite Lab|released=100 withheld=30 sold=6 kept=64",
		}, held("64"), []string{"2026-03-10 KTE 100", "2026-03-10 KTE -30", "2026-03-10 KTE -6"}, nil},
		{"two grants of one day with the same shares stay two", []string{
			"activity|1|2026-01-01|opening|0|||Kite Lab",
			"activity|1|2026-03-12|Release (R-1)|64||R-1|Kite Lab",
			"activity|1|2026-03-12|Release (R-2)|64||R-2|Kite Lab",
			"activity|1|2026-12-31|closing|128|||Kite Lab",
			"detail|2|2026-03-10|release|||R1|Kite Lab|released=100 withheld=36 kept=64",
			"detail|3|2026-03-10|release|||R2|Kite Lab|released=100 withheld=36 kept=64",
		}, held("128"), []string{"2026-03-10 KTE 100", "2026-03-10 KTE -36", "2026-03-10 KTE 100", "2026-03-10 KTE -36"}, nil},
		{"tables without numbers meet by shares and days", []string{
			"list|1|2026-03-10|release|||R-1|Kite Lab|released=100 withheld=36 kept=64",
			"activity|2|2026-01-01|opening|0|||Kite Lab",
			"activity|2|2026-03-13|release|64|||Kite Lab",
			"activity|2|2026-12-31|closing|64|||Kite Lab",
		}, held("64"), []string{"2026-03-10 KTE 100", "2026-03-10 KTE -36"}, nil},
		{"a release sold at once is only in the details", []string{
			"activity|1|2026-01-01|opening|5|||Kite Lab",
			"activity|1|2026-12-31|closing|5|||Kite Lab",
			"detail|2|2026-05-10|release|||R-1|Kite Lab|released=100 withheld=36 sold=64 kept=0 proceeds=640.00 fees=0.40 paid=639.60",
			"detail|3|2026-05-12|sale|-64||W-9|Kite Lab|proceeds=640.00 fees=0.40 paid=639.60",
		}, held("5"), []string{"2026-05-10 KTE 100", "2026-05-10 KTE -36", "2026-05-10 KTE -64 for 639.6", "2026-05-10 -639.6"}, nil},
		{"a sale and its payment are one, newest line first", []string{
			"activity|1|2026-12-31|closing|34|||Kite Lab",
			"activity|1|2026-06-05|sale|-30|||Kite Lab",
			"activity|1|2026-01-01|opening|64|||Kite Lab",
			"detail|2|2026-06-04|sale|30||W-1|Kite Lab|proceeds=300.00 fees=1.00",
		}, held("34"), []string{"2026-06-05 KTE -30 for 299"}, nil},
		{"two sales of the same shares stay two", []string{
			"activity|1|2026-01-01|opening|64|||Kite Lab",
			"activity|1|2026-06-05|sale|-30||W-1|Kite Lab",
			"activity|1|2026-06-05|sale|-30||W-2|Kite Lab",
			"activity|1|2026-12-31|closing|4|||Kite Lab",
			"detail|2|2026-06-05|sale|30||W-1|Kite Lab|proceeds=300.00",
			"detail|3|2026-06-05|sale|30||W-2|Kite Lab|proceeds=330.00",
		}, held("4"), []string{"2026-06-05 KTE -30 for 300", "2026-06-05 KTE -30 for 330"}, nil},
		{"a payment with another number belongs to another sale", []string{
			"activity|1|2026-01-01|opening|64|||Kite Lab",
			"activity|1|2026-06-05|sale|-30||W-1|Kite Lab",
			"activity|1|2026-12-31|closing|34|||Kite Lab",
			"detail|2|2026-06-05|sale|30||W-2|Kite Lab|proceeds=330.00 fees=1.00",
		}, held("34"), []string{"2026-06-05 KTE -30"}, []string{"A sale of 30 shares on 2026-06-05 is not in the activity table"}},
		{"a list that the reader called an activity table", []string{
			"activity|1|2026-03-10|release|||R-1|Kite Lab|released=100 withheld=36 kept=64",
			"activity|2|2026-01-01|opening|0|||Kite Lab",
			"activity|2|2026-03-12|release|64||R-1|Kite Lab",
			"activity|2|2026-12-31|closing|64|||Kite Lab",
		}, held("64"), []string{"2026-03-10 KTE 100", "2026-03-10 KTE -36"}, nil},
		{"a table goes on without its heading", []string{
			"activity|1|2026-01-01|opening|0|||Kite Lab",
			"activity|2|2026-06-30|ESPP purchase|10",
			"activity|2|2026-12-31|closing|10",
			"activity|3|2026-01-01|opening|7|||Other Works",
			"activity|3|2026-12-31|closing|7|||Other Works",
		}, held("10"), []string{"2026-06-30 KTE 10"}, nil},
		{"a table that does not add up", []string{
			"activity|1|2026-01-01|opening|0|||Kite Lab",
			"activity|1|2026-03-10|release|64||R-1|Kite Lab",
			"activity|1|2026-12-31|closing|70|||Kite Lab",
		}, held("70"), []string{"2026-03-10 KTE 64"}, []string{"The activity table of KTE goes from 0 to 70 shares, but its lines add up to 64: a difference of 6 shares."}},
		{"tables and holdings differ", []string{
			"activity|1|2026-01-01|opening|0|||Kite Lab",
			"activity|1|2026-03-10|release|64||R-1|Kite Lab",
			"activity|1|2026-12-31|closing|64|||Kite Lab",
			"activity|2|2026-01-01|opening|0|||Kite Lab",
			"activity|2|2026-06-30|ESPP purchase|10|||Kite Lab",
			"activity|2|2026-12-31|closing|10|||Kite Lab",
		}, held("75"), []string{"2026-03-10 KTE 64", "2026-06-30 KTE 10"}, []string{"The activity tables of KTE close at 74 shares together, but the holdings list 75: a difference of 1 shares."}},
		{"details that contradict the activity", []string{
			"activity|1|2026-01-01|opening|0|||Kite Lab",
			"activity|1|2026-03-10|release|60||R-1|Kite Lab",
			"activity|1|2026-12-31|closing|60|||Kite Lab",
			"detail|2|2026-03-10|release|||R-1|Kite Lab|released=100 withheld=36 sold=0 kept=64",
		}, held("60"), []string{"2026-03-10 KTE 60"}, []string{"Release R1: 100 released, 36 withheld and 0 sold leave 64 shares, but the statement shows 60."}},
		{"figures that cannot be read stay visible", []string{
			"list|1|2026-03-10|release|||R-1|Kite Lab|released=1x0 kept=64",
		}, held("64"), []string{"2026-03-10 KTE 0 error: Missing or invalid signed quantity"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := &Extraction{Statement: &StatementMetadata{}, Positions: tc.positions}
			var lines []ShareLine
			for _, text := range tc.lines {
				_, line, ok := told(t, text)
				if !ok {
					t.Fatalf("%q is not a line about shares", text)
				}
				lines = append(lines, line)
			}
			ext.MergeShares(lines)
			if got := booked(ext.Rows); !slices.Equal(got, tc.want) {
				t.Errorf("entries:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
			_, notices := CheckTotals(ext)
			notices = append(notices, ext.Statement.Issues...)
			if len(notices) != len(tc.notices) {
				t.Fatalf("notices = %+v, want %v", notices, tc.notices)
			}
			for i, n := range notices {
				if !strings.Contains(n.Message, tc.notices[i]) {
					t.Errorf("notice %q, want %q", n.Message, tc.notices[i])
				}
			}
		})
	}
}

// A statement can list the money in a cash table of its own as well.
func TestMergeSharesBooksMoneyOnce(t *testing.T) {
	ext := &Extraction{Statement: &StatementMetadata{}}
	var lines []ShareLine
	for i, text := range []string{
		"activity|1|2026-01-01|opening||0",
		"activity|1|2026-06-05|Sale proceeds||299",
		"activity|1|2026-06-06|Paid to bank||-299",
		"activity|1|2026-06-20|Dividend||4",
		"activity|2|2026-01-01|opening|64|||Kite Lab",
		"activity|2|2026-06-05|sale|-30|||Kite Lab",
		"activity|2|2026-12-31|closing|34|||Kite Lab",
		"detail|3|2026-06-05|sale|30||W-1|Kite Lab|proceeds=300 fees=1 paid=299",
	} {
		row, line, ok := told(t, text)
		if ok {
			lines = append(lines, line)
			continue
		}
		row.Line = i + 1
		if row.Description != "opening" {
			ext.Rows = append(ext.Rows, row)
		}
	}
	ext.MergeShares(lines)
	want := []string{"2026-06-06 -299", "2026-06-20 4", "2026-06-05 KITE-LAB -30 for 299"}
	if got := booked(ext.Rows); !slices.Equal(got, want) {
		t.Errorf("entries:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A brokerage row keeps its own path, whatever else the reader fills in.
func TestNewShareLineLeavesOrdinaryRows(t *testing.T) {
	for _, f := range []ShareFacts{{}, {Security: "Kite Lab"}} {
		if _, ok := NewShareLine(NewRow(1, "2026-06-05", "300", "Sold", 1), "sell", "KTE", "-30", "300", f); ok {
			t.Errorf("%+v made a brokerage row a line of a stock plan", f)
		}
	}
}
