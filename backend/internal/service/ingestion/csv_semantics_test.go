package ingestion

import (
	"slices"
	"strings"
	"testing"
)

const semanticsCSV = `Activity/Trade Date,Transaction Date,Settlement Date,Activity Type,Description,Symbol,Cusip,Quantity #,Price $,Amount $,Commission,Category,Note
11/23/2026,11/23/2026,11/24/2026,Dividend,Example Growth ETF DIVIDEND REINVESTMENT,XYZ,--,0.375,80.01,-30.00,0.0,--,--
11/23/2026,11/23/2026,11/23/2026,Dividend,Example Growth ETF DIVIDEND,XYZ,--,,,30.08,0.0,--,--
`

func semanticsMapping() ColumnMapping {
	return ColumnMapping{
		Date: "Transaction Date", DateFormat: "MM/DD/YYYY", Description: "Description",
		Amount: "Amount $", Activity: "Activity Type", Symbol: "Symbol", Quantity: "Quantity #",
	}
}

func TestParseWithActivities_SameLabelDifferentMeaning(t *testing.T) {
	res, err := Parse(strings.NewReader(semanticsCSV), semanticsMapping())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(res.Rows) != 2 {
		t.Fatalf("rows = %+v", res.Rows)
	}
	reinvest, dividend := res.Rows[0], res.Rows[1]
	if !reinvest.ActivityUnresolved || reinvest.Valid() {
		t.Errorf("reinvestment without interpretation = %+v, want unresolved activity", reinvest)
	}
	if reinvest.Date.Format("2006-01-02") != "2026-11-23" || reinvest.Description != "Example Growth ETF DIVIDEND REINVESTMENT" {
		t.Errorf("original date/description lost before interpretation: %+v", reinvest)
	}
	if reinvest.OriginalAmount == nil || reinvest.OriginalAmount.String() != "-30" {
		t.Errorf("original cash amount lost before interpretation: %+v", reinvest)
	}
	if !dividend.Valid() || dividend.Activity != "dividend" || dividend.Symbol != "" || dividend.Cash != nil || dividend.Amount.String() != "30.08" {
		t.Errorf("plain dividend = %+v, want valid cash dividend", dividend)
	}

	res, err = ParseWithActivities(strings.NewReader(semanticsCSV), semanticsMapping(), map[int]string{2: "buy"})
	if err != nil {
		t.Fatalf("ParseWithActivities: %v", err)
	}
	reinvest, dividend = res.Rows[0], res.Rows[1]
	if !reinvest.Valid() || reinvest.ActivityUnresolved || reinvest.Activity != "buy" || reinvest.Symbol != "XYZ" ||
		reinvest.Amount.String() != "0.375" || reinvest.Cash == nil || reinvest.Cash.String() != "-30" {
		t.Errorf("reinterpreted reinvestment = %+v, want buy 0.375 XYZ for -30 cash", reinvest)
	}
	if !dividend.Valid() || dividend.Activity != "dividend" || dividend.Symbol != "" || dividend.Amount.String() != "30.08" {
		t.Errorf("other line changed by activity override: %+v", dividend)
	}
}

func TestParseWithActivities_InvalidChoiceStaysVisible(t *testing.T) {
	// A buy with positive cash or with units on the wrong side contradicts the
	// original values; the row stays unresolved instead of being guessed.
	for _, tc := range []struct {
		name, csv, activity string
		line                int
	}{
		{"buy with positive cash", "Date,Description,Activity,Symbol,Quantity,Amount\n2026-11-23,Reinvestment,Dividend,XYZ,0.5,30.00\n", "buy", 2},
		{"sell with positive units", "Date,Description,Activity,Symbol,Quantity,Amount\n2026-11-23,Dividend,Dividend,XYZ,1,30.00\n", "sell", 2},
		{"deposit on reinvestment with printed cash", "Date,Description,Activity,Symbol,Quantity,Amount\n2026-11-23,Dividend reinvestment,Dividend,XYZ,0.375,-30.00\n", "deposit", 2},
		{"withdrawal on share sale with printed cash", "Date,Description,Activity,Symbol,Quantity,Amount\n2026-11-23,Dividend sale,Dividend,XYZ,-1,30.00\n", "withdrawal", 2},
		{"unknown activity with units", "Date,Description,Activity,Symbol,Quantity,Amount\n2026-11-23,Event,Mystery,XYZ,1,-10.00\n", "mystery", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ParseWithActivities(strings.NewReader(tc.csv), ColumnMapping{}, map[int]string{tc.line: tc.activity})
			if err != nil {
				t.Fatalf("ParseWithActivities: %v", err)
			}
			row := res.Rows[0]
			if row.Valid() || !row.ActivityUnresolved {
				t.Errorf("row = %+v, want unresolved activity error", row)
			}
		})
	}
	// A share transfer with blank or zero cash is valid; a transfer choice must
	// not silently discard a printed cash amount.
	for _, tc := range []struct {
		name, amount string
		valid        bool
	}{
		{"blank transfer cash", "", true},
		{"zero transfer cash", "0.00", true},
		{"nonzero transfer cash", "-20.00", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			csv := "Date,Description,Activity,Symbol,Quantity,Amount\n2026-11-23,Transfer in,Transfer In,XYZ,2," + tc.amount + "\n"
			res, err := ParseWithActivities(strings.NewReader(csv), ColumnMapping{}, map[int]string{2: "transfer"})
			if err != nil {
				t.Fatalf("ParseWithActivities: %v", err)
			}
			row := res.Rows[0]
			if row.Valid() != tc.valid || row.ActivityUnresolved == tc.valid {
				t.Errorf("row valid=%v unresolved=%v err=%q, want valid=%v", row.Valid(), row.ActivityUnresolved, row.Err, tc.valid)
			}
			if tc.valid && (row.Activity != "transfer" || row.Symbol != "XYZ" || row.Amount.String() != "2" || row.Cash != nil) {
				t.Errorf("transfer row = %+v", row)
			}
		})
	}
	// A cash activity stated by the file itself must not silently discard the
	// printed trade cash either.
	for _, activity := range []string{"Deposit", "Withdrawal"} {
		csv := "Date,Description,Activity,Symbol,Quantity,Amount\n2026-11-23,Dividend reinvestment," + activity + ",XYZ,0.375,-30.00\n"
		res, err := Parse(strings.NewReader(csv), ColumnMapping{})
		if err != nil {
			t.Fatalf("Parse with stated %s: %v", activity, err)
		}
		row := res.Rows[0]
		if row.Valid() || !row.ActivityUnresolved {
			t.Errorf("stated %s row = %+v, want unresolved activity rather than dropping cash", activity, row)
		}
		if row.OriginalAmount == nil || row.OriginalAmount.String() != "-30" || row.Description != "Dividend reinvestment" {
			t.Errorf("stated %s row lost original values: %+v", activity, row)
		}
	}
	// A hard date error is not an activity choice.
	res, err := ParseWithActivities(strings.NewReader("Date,Description,Activity,Symbol,Quantity,Amount\nnot-a-date,Dividend,Dividend,XYZ,1,-10.00\n"), ColumnMapping{}, map[int]string{2: "buy"})
	if err != nil {
		t.Fatalf("ParseWithActivities: %v", err)
	}
	if res.Rows[0].Valid() || res.Rows[0].ActivityUnresolved {
		t.Errorf("bad date row = %+v, want hard parse error not activity choice", res.Rows[0])
	}
}

func TestParseCSV_RewardValueColumnStaysValid(t *testing.T) {
	csv := "Date,Description,Asset,Quantity,Amount\n2025-03-04,Staking reward,SIM,0.0125,8.25\n"
	res, err := Parse(strings.NewReader(csv), ColumnMapping{})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	row := res.Rows[0]
	if !row.Valid() || row.ActivityUnresolved || row.Activity != "reward" || row.Symbol != "SIM" ||
		row.Amount.String() != "0.0125" || row.Cash != nil {
		t.Errorf("reward row = %+v, want valid 0.0125 SIM reward without a cash leg", row)
	}
}

func TestApplyMappingProposal_ActivityFailureKeepsTrustedMoneyMapping(t *testing.T) {
	csv := "Trade Dt,Action,Symbol,Quantity,Price,Security Description,Net Cash\n" +
		"12/15/2026,Dividend,XYZ,0.375,80.01,Dividend reinvestment,-30.00\n" +
		"12/15/2026,Dividend,XYZ,,80.01,Dividend,30.08\n"
	s, err := ApplyMappingProposal([]byte(csv), MappingProposal{
		Date: "Trade Dt", DateFormat: "MM/DD/YYYY", Amount: "Net Cash", Description: "Security Description",
		Activity: "Action", Symbol: "Symbol", Quantity: "Quantity",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result == nil {
		t.Fatalf("activity ambiguity wiped trusted columns: mapping=%+v missing=%v", s.Mapping, s.Missing)
	}
	if s.Mapping.Amount != "Net Cash" || s.Mapping.Quantity != "Quantity" || s.Mapping.Date != "Trade Dt" {
		t.Errorf("mapping = %+v, want trusted date/amount/quantity kept", s.Mapping)
	}
	if len(s.Result.Rows) != 2 || !s.Result.Rows[0].ActivityUnresolved || !s.Result.Rows[1].Valid() {
		t.Errorf("rows = %+v, want first unresolved and second valid", s.Result.Rows)
	}
	if s.Result.Rows[0].Line != 2 || s.Result.Rows[1].Amount.String() != "30.08" {
		t.Errorf("rows = %+v, want original line 2 unresolved and line 3 cash 30.08", s.Result.Rows)
	}
}

func TestNormalizeActivityChoice(t *testing.T) {
	for input, want := range map[string]string{
		"buy": "buy", "Purchase": "buy", "REINVEST": "buy",
		"sell": "sell", "Sale": "sell",
		"Dividend": "dividend", "transfer in": "transfer", "TRANSFER": "transfer",
		"staking reward": "reward", "fee": "fee", "Interest": "interest",
		"deposit": "deposit", "Withdrawal": "withdrawal", "withdraw": "withdrawal",
		"mystery": "", "": "",
	} {
		if got := NormalizeActivityChoice(input); got != want {
			t.Errorf("NormalizeActivityChoice(%q) = %q, want %q", input, got, want)
		}
	}
	for _, choice := range ActivityChoices {
		if got := NormalizeActivityChoice(choice); got != choice {
			t.Errorf("canonical choice %q normalized to %q", choice, got)
		}
	}
}

// A line or cell that is not a transaction must not cost the columns that the
// rest of the file proves, and the readable rows must match the clean file.
func TestApplyMappingProposal_OddRowsKeepTrustedColumns(t *testing.T) {
	const brokerHeader = "Trade Dt,Settle Dt,Action,Details,Ticker,Units,Net Cash\n"
	const brokerRows = "12/15/2026,12/16/2026,Dividend,Example fund reinvestment,XYZ,0.375,-30.00\n" +
		"12/15/2026,12/15/2026,Dividend,Example fund dividend,XYZ,,30.08\n" +
		"12/18/2026,12/21/2026,Bought,Example fund,XYZ,2,-160.50\n"
	broker := MappingProposal{
		Date: "Trade Dt", DateFormat: "MM/DD/YYYY", Amount: "Net Cash", Description: "Details",
		Activity: "Action", Symbol: "Ticker", Quantity: "Units",
	}
	secondDate := broker
	secondDate.Date = "Settle Dt"
	const bankHeader = "Ref,Booked,Particulars,Out,In\n"
	const bankRows = "A,25/12/2026,Coffee,6.40,\nB,26/12/2026,Salary,,2500.00\n"
	bank := MappingProposal{
		Date: "Booked", DateFormat: "DD/MM/YYYY", Debit: "Out", Credit: "In", Description: "Particulars",
	}

	for _, tc := range []struct {
		name, header, rows, before, after string
		proposal                          MappingProposal
		added, skipped, notes             int
	}{
		{name: "title above the headings", before: "Activity for Example Account\n\n", header: brokerHeader, rows: brokerRows, proposal: broker},
		{name: "closing note in one cell", header: brokerHeader, rows: brokerRows, proposal: broker, after: "\n\"Values may be delayed, see terms.\"\n", notes: 1},
		{name: "closing note with bare commas", header: brokerHeader, rows: brokerRows, proposal: broker, after: "Values, prices, and dates, may be delayed, by one day\n", notes: 1},
		{name: "closing note with the second date column", header: brokerHeader, rows: brokerRows, proposal: secondDate, after: "Values, prices, and dates, may be delayed\n", notes: 1},
		{name: "undated total", header: brokerHeader, rows: brokerRows, proposal: broker, after: "Total,,,,,,-160.42\n", notes: 1},
		{name: "undated line that is no total", header: brokerHeader, rows: brokerRows, proposal: broker, after: "Total,,,,,,-161.42\n", skipped: 1},
		{name: "dash for the date", header: brokerHeader, rows: brokerRows, proposal: broker, after: "--,12/22/2026,Pending,Example fund,XYZ,1,-80.00\n", skipped: 1},
		{name: "dash for the amount", header: brokerHeader, rows: brokerRows, proposal: broker, after: "12/22/2026,12/22/2026,,Name change,--,--,--\n", notes: 1},
		{name: "text for the amount", header: brokerHeader, rows: brokerRows, proposal: broker, after: "12/22/2026,12/22/2026,,From savings,,,pending\n", skipped: 1},
		{name: "dashes on a cash row", header: brokerHeader, rows: brokerRows, proposal: broker, after: "12/22/2026,12/22/2026,Transfer,From savings,--,--,500.00\n", added: 1},
		{name: "stock notice without units or money", header: brokerHeader, rows: brokerRows, proposal: broker, after: "12/22/2026,12/22/2026,Notice,Name change,XYZ,--,--\n", notes: 1},
		{name: "bank closing note", header: bankHeader, rows: bankRows, proposal: bank, after: "End of statement,,,,\n", notes: 1},
		{name: "bank row without money", header: bankHeader, rows: bankRows, proposal: bank, after: "C,27/12/2026,Card replaced,,\n", notes: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			clean, err := ApplyMappingProposal([]byte(tc.header+tc.rows), tc.proposal)
			if err != nil || clean.Result == nil {
				t.Fatalf("clean file: %+v, %v", clean, err)
			}
			noisy, err := ApplyMappingProposal([]byte(tc.before+tc.header+tc.rows+tc.after), tc.proposal)
			if err != nil {
				t.Fatalf("ApplyMappingProposal: %v", err)
			}
			if noisy.Result == nil {
				t.Fatalf("columns lost: mapping=%+v missing=%v", noisy.Mapping, noisy.Missing)
			}
			if noisy.Mapping != clean.Mapping {
				t.Errorf("mapping = %+v, want %+v", noisy.Mapping, clean.Mapping)
			}
			var read []ParsedRow
			skipped := 0
			for _, row := range noisy.Result.Rows {
				if row.Err != "" && !row.ActivityUnresolved {
					skipped++
					continue
				}
				read = append(read, row)
			}
			if len(noisy.Result.Notes) != tc.notes {
				t.Errorf("notes = %+v, want %d", noisy.Result.Notes, tc.notes)
			}
			if skipped != tc.skipped || len(read) != len(clean.Result.Rows)+tc.added {
				t.Fatalf("read %d, skipped %d, want %d and %d: %+v", len(read), skipped, len(clean.Result.Rows)+tc.added, tc.skipped, noisy.Result.Rows)
			}
			for i, want := range clean.Result.Rows {
				got := read[i]
				if !got.Date.Equal(want.Date) || !got.Amount.Equal(want.Amount) || got.Description != want.Description ||
					got.Symbol != want.Symbol || got.Activity != want.Activity || got.ActivityUnresolved != want.ActivityUnresolved {
					t.Errorf("row %d = %+v, want %+v", i, got, want)
				}
			}
			for _, row := range read[len(clean.Result.Rows):] {
				if row.Symbol != "" || row.Amount.String() != "500" {
					t.Errorf("cash row = %+v, want 500 without a symbol", row)
				}
			}
		})
	}
}

// Text around the table is no transaction. A row with a number stays a problem
// to show, and so does every row when the columns read nothing.
func TestParseCSV_NotesAreNoRows(t *testing.T) {
	notes := "\"Terms, as printed\",,\n,Second line,\n"
	res, err := Parse(strings.NewReader("Date,Description,Amount\n2026-11-23,Coffee,-4.50\nbad,Damaged,bad\n,Lost date,-9.00\n"+notes), ColumnMapping{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 3 || !res.Rows[0].Valid() || res.Rows[1].Valid() || res.Rows[2].Err != "no date" {
		t.Errorf("rows = %+v, want the coffee, the damaged row and the row without a date", res.Rows)
	}
	if len(res.Notes) != 2 || res.Notes[0].Line != 5 || res.Notes[0].Text != "Terms, as printed" || res.Notes[1].Line != 6 || res.Notes[1].Text != "Second line" {
		t.Errorf("notes = %+v, want both lines below the table", res.Notes)
	}
	res, err = Parse(strings.NewReader("Date,Description,Amount\n"+notes), ColumnMapping{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Rows) != 2 || len(res.Notes) != 0 {
		t.Errorf("rows = %+v, notes = %+v, want both lines shown as unread", res.Rows, res.Notes)
	}
}

// A line that moves neither money nor units only tells something. It is a note
// wherever it stands, whatever it says. A number that no column explains can be
// the missing one, so that line stays.
func TestParseCSV_LinesThatMoveNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		csv         string
		mapping     ColumnMapping
		rows, notes []int
	}{
		"units and money": {
			csv: "Date,Description,Activity,Symbol,Quantity,Price,Amount\n" +
				"2026-11-23,Buy,Buy,XYZ,1,10,-10\n" +
				"2026-11-24,Tax paid 1.65,Dividend,XYZ,,12,0.00\n" +
				"2026-11-24,Renamed,Misc,XYZ,--,--,--\n" +
				"2026-11-24,Held,Buy,XYZ,0,,\n" +
				"2026-11-25,No money printed,Buy,XYZ,2,10,\n" +
				"2026-11-25,Unread,Misc,XYZ,,,many\n" +
				"2026-11-25,Total,Balance,,,,0.00\n" +
				"2026-11-26,Interest,Interest,,,,0.01\n",
			rows: []int{2, 6, 7, 8, 9}, notes: []int{3, 4, 5},
		},
		"other words, order and columns": {
			csv:     "Name;x\nBuchung,Betrag Soll,Betrag Haben,Text\n2026-11-23,0,0,Hinweis\n2026-11-23,4,,Kaffee\n",
			mapping: ColumnMapping{Date: "Buchung", Debit: "Betrag Soll", Credit: "Betrag Haben", Description: "Text"},
			rows:    []int{4}, notes: []int{3},
		},
		"a balance next to 0": {
			csv:  "Date,Description,Amount,Balance\n2026-11-23,Coffee,-4,96\n2026-11-23,Fee waived,0.00,96\n2026-11-24,Tea,,93\n",
			rows: []int{2, 4}, notes: []int{3},
		},
		"one side not mapped": {
			csv:     "Date,Description,Out,In\n2026-11-23,Coffee,4,\n2026-11-24,Salary,,900\n",
			mapping: ColumnMapping{Date: "Date", Description: "Description", Debit: "Out"},
			rows:    []int{2, 3},
		},
		"units in a column nobody read": {
			csv:  "Date,Description,Amount,Pieces\n2026-11-23,Coffee,-4,\n2026-11-24,Shares in,0.00,5\n",
			rows: []int{2, 3},
		},
		"nothing else": {
			csv:  "Date,Description,Amount\n2026-11-23,One,0.00\n2026-11-24,Two,0.00\n",
			rows: []int{2, 3},
		},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Parse(strings.NewReader(tc.csv), tc.mapping)
			if err != nil {
				t.Fatal(err)
			}
			var rows, notes []int
			for _, r := range res.Rows {
				rows = append(rows, r.Line)
			}
			for _, n := range res.Notes {
				notes = append(notes, n.Line)
			}
			if !slices.Equal(rows, tc.rows) || !slices.Equal(notes, tc.notes) {
				t.Errorf("rows %v, notes %v; want %v and %v", rows, notes, tc.rows, tc.notes)
			}
		})
	}
}

// Money with a word no rule knows can be imported, and is what AI may explain.
// A known word, an empty mark and a line without an activity are settled here.
func TestParseCSV_UndecidedMoney(t *testing.T) {
	csv := "Date,Description,Activity,Symbol,Quantity,Amount\n" +
		"2026-11-13,Example Bank,Interest Income,,,5.25\n" +
		"2026-11-14,Example fund,Cash Movement,XYZ,,1.75\n" +
		"2026-11-15,Example Bank,Interest,,,5.25\n" +
		"2026-11-16,Example Bank,--,,,5.25\n" +
		"2026-11-17,Example Bank,,,,5.25\n" +
		"2026-11-18,Example Bank,Account Value,,,99\n" +
		"2026-11-19,Example fund,Cash Movement,XYZ,2,1.75\n" +
		"2026-11-20,New account,Reward,,,50\n"
	res, err := Parse(strings.NewReader(csv), ColumnMapping{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]string{2: "Interest Income", 3: "Cash Movement"}
	for _, row := range res.Rows {
		if word, ok := want[row.Line]; row.Undecided() != ok || ok && row.Stated != word {
			t.Errorf("line %d undecided = %v (%q), want %v (%q)", row.Line, row.Undecided(), row.Stated, ok, word)
		}
	}
	if bonus := res.Rows[7]; !bonus.Valid() || bonus.Kind() != "reward" || bonus.Symbol != "" || bonus.Amount.String() != "50" {
		t.Errorf("cash reward = %+v", bonus)
	}
	chosen, err := ParseWithActivities(strings.NewReader(csv), ColumnMapping{}, map[int]string{2: "interest"})
	if err != nil {
		t.Fatal(err)
	}
	if row := chosen.Rows[0]; row.Undecided() || row.Kind() != "interest" || row.Amount.String() != "5.25" {
		t.Errorf("chosen interest = %+v", row)
	}
}

// Files differ in how they print the direction of a trade. The word says it
// where no sign does. A sign that the file uses is not overruled.
func TestParseCSV_TradeSigns(t *testing.T) {
	const signed = "Date,Description,Activity,Symbol,Quantity,Amount\n"
	const split = "Date,Description,Activity,Symbol,Quantity,Debit,Credit\n"
	for name, c := range map[string]struct {
		file   string
		want   []string
		chosen map[int]string
	}{
		"signed units and cash":      {signed + "2026-05-01,A,Buy,AAA,6,-60\n2026-05-02,B,Sell,AAA,-2,22\n", []string{"6 -60", "-2 22"}, nil},
		"units without a sign":       {signed + "2026-05-01,A,Buy,AAA,6,-60\n2026-05-02,B,Sell,AAA,2,22\n", []string{"6 -60", "-2 22"}, nil},
		"no signs":                   {signed + "2026-05-01,A,Buy,AAA,6,60\n2026-05-02,B,Sell,AAA,2,22\n", []string{"6 -60", "-2 22"}, nil},
		"cost is positive":           {signed + "2026-05-01,A,Buy,AAA,6,60\n2026-05-02,B,Sell,AAA,-2,-22\n", []string{"6 -60", "-2 22"}, nil},
		"debit and credit":           {split + "2026-05-01,A,Buy,AAA,6,60,\n2026-05-02,B,Sell,AAA,2,,22\n2026-05-03,C,Dividend,AAA,,,3\n", []string{"6 -60", "-2 22", "3"}, nil},
		"a buy with money in":        {signed + "2026-05-01,A,Buy,AAA,6,-60\n2026-05-02,B,Buy,AAA,1,10\n", []string{"6 -60", "?"}, nil},
		"a sale that adds":           {signed + "2026-05-01,A,Sell,AAA,-6,60\n2026-05-02,B,Sell,AAA,1,10\n", []string{"-6 60", "?"}, nil},
		"a purchase taken back":      {signed + "2026-05-01,A,Buy,AAA,6,60\n2026-05-02,B,Buy,AAA,-1,-10\n", []string{"6 -60", "?"}, nil},
		"words that only AI reads":   {signed + "2026-05-01,A,Achat,AAA,6,60\n2026-05-02,B,Vente,AAA,2,22\n", []string{"6 -60", "-2 22"}, map[int]string{2: "buy", 3: "sell"}},
		"the same with signed cash":  {signed + "2026-05-01,A,Achat,AAA,6,-60\n2026-05-02,B,Vente,AAA,2,22\n", []string{"6 -60", "-2 22"}, map[int]string{2: "buy", 3: "sell"}},
		"a dividend chosen as a buy": {signed + "2026-05-01,A,Buy,AAA,6,60\n2026-05-02,B,Payout,AAA,6,3\n", []string{"6 -60", "?"}, map[int]string{3: "buy"}},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := ParseWithActivities(strings.NewReader(c.file), ColumnMapping{}, c.chosen)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range res.Rows {
				switch {
				case !r.Valid():
					got = append(got, "?")
				case r.Cash == nil:
					got = append(got, r.Amount.String())
				default:
					got = append(got, r.Amount.String()+" "+r.Cash.String())
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("rows = %q, want %q", got, c.want)
			}
		})
	}
}
