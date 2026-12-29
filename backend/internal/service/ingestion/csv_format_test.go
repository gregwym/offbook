package ingestion

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

type csvCase struct {
	name, csv string
	choices   map[int]string
	want      []string
}

// Each want is "line date activity symbol units/cash currency": a refused line
// ends with the start of its reason, and a note is "line note".
func runCSVCases(t *testing.T, cases []csvCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := ParseWithActivities(strings.NewReader(tc.csv), ColumnMapping{}, tc.choices)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range res.Rows {
				line := []string{fmt.Sprint(r.Line)}
				if !r.Date.IsZero() {
					line = append(line, r.Date.Format("2006-01-02"))
				}
				if r.Valid() {
					line = append(line, r.Activity, r.Symbol, r.Amount.String())
					if r.Cash != nil {
						line = append(line, "for", r.Cash.String())
					}
					line = append(line, r.Currency)
				} else {
					line = append(line, "refused:", r.Err)
				}
				line = slices.DeleteFunc(line, func(s string) bool { return s == "" })
				got = append(got, strings.Join(line, " "))
			}
			for _, n := range res.Notes {
				got = append(got, fmt.Sprintf("%d note", n.Line))
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(tc.want, "\n"))
			}
			for i, want := range tc.want {
				same := got[i] == want
				if strings.Contains(want, "refused") {
					same = strings.HasPrefix(got[i], want)
				}
				if !same {
					t.Errorf("got  %s\nwant %s", got[i], want)
				}
			}
		})
	}
}

func TestParseCSV_SeparatorsAndDecimalMarks(t *testing.T) {
	runCSVCases(t, []csvCase{
		{name: "semicolons and decimal commas",
			csv:  "Date;Description;Activity;Symbol;Quantity;Amount\n2026-03-02;A, B and C;buy;XYZ;1,5;-1.234,50\n2026-03-03;D;sell;XYZ;-2;1.000\n",
			want: []string{"2 2026-03-02 buy XYZ 1.5 for -1234.5", "3 2026-03-03 sell XYZ -2 for 1000"}},
		{name: "tabs",
			csv:  "Date\tDescription\tAmount\n2026-03-02\tRent, March; paid\t-12.50\n2026-03-03\tPay\t1,200.00\n",
			want: []string{"2 2026-03-02 -12.5", "3 2026-03-03 1200"}},
		{name: "quoted decimal commas between commas",
			csv:  "Date,Description,Amount\n2026-03-02,A,\"-12,50\"\n2026-03-03,B,\"1,234\"\n",
			want: []string{"2 2026-03-02 -12.5", "3 2026-03-03 1.234"}},
		{name: "three digits after the comma are thousands between commas",
			csv:  "Date,Description,Amount\n2026-03-02,A,\"-1,250\"\n",
			want: []string{"2 2026-03-02 -1250"}},
		{name: "three digits after the comma are decimals between semicolons",
			csv:  "Date;Description;Amount\n2026-03-02;A;-1,250\n",
			want: []string{"2 2026-03-02 -1.25"}},
		{name: "three digits after the comma are thousands between tabs",
			csv:  "Date\tDescription\tAmount\n2026-03-02\tA\t-1,250\n",
			want: []string{"2 2026-03-02 -1250"}},
		{name: "one decimal point keeps each comma a thousands mark",
			csv:  "Date,Description,Amount\n2026-03-02,A,\"-1,234.50\"\n2026-03-03,B,\"12,34\"\n",
			want: []string{"2 2026-03-02 -1234.5", "3 2026-03-03 refused:"}},
		{name: "a point stays a decimal point between semicolons",
			csv:  "Date;Description;Amount\n2026-03-02;A, B, C, D;-1.250\n2026-03-03;B;3.5\n",
			want: []string{"2 2026-03-02 -1.25", "3 2026-03-03 3.5"}},
	})
}

func TestParseCSV_DateCells(t *testing.T) {
	file := func(days ...string) string {
		out := "Date,Description,Amount\n"
		for _, d := range days {
			out += d + ",A,-1.50\n"
		}
		return out
	}
	runCSVCases(t, []csvCase{
		{name: "a time of day follows the date",
			csv:  file("2026-03-02T09:15:01.123Z", "2026-03-03 21:05:00", "2026-03-04 09:15 PM"),
			want: []string{"2 2026-03-02 -1.5", "3 2026-03-03 -1.5", "4 2026-03-04 -1.5"}},
		{name: "a second date follows the first",
			csv:  file("03/02/2026 as of 02/27/2026", "03/03/2026"),
			want: []string{"2 2026-03-02 -1.5", "3 2026-03-03 -1.5"}},
		{name: "another text makes it no date",
			csv:  file("03/02/2026", "03/03/2026 pending", "03/04/2026"),
			want: []string{"2 2026-03-02 -1.5", "3 refused:", "4 2026-03-04 -1.5"}},
		{name: "a number between two dates",
			csv:  file("03/02/2026", "03/03/2026 12345678 03/04/2026", "03/04/2026"),
			want: []string{"2 2026-03-02 -1.5", "3 refused:", "4 2026-03-04 -1.5"}},
		{name: "one day above 12 gives the order of all",
			csv:  file("09/08/2026", "24/08/2026"),
			want: []string{"2 2026-08-09 -1.5", "3 2026-08-24 -1.5"}},
		{name: "without one the usual order stays",
			csv:  file("09/08/2026", "10/08/2026"),
			want: []string{"2 2026-09-08 -1.5", "3 2026-10-08 -1.5"}},
		{name: "no order reads all, so none is guessed",
			csv:  file("09/08/2026", "24/08/2026", "08/24/2026"),
			want: []string{"2 2026-09-08 -1.5", "3 refused:", "4 2026-08-24 -1.5"}},
	})
}

func TestParseCSV_CurrencyInTheAmount(t *testing.T) {
	runCSVCases(t, []csvCase{
		{name: "code before or after the number",
			csv:  "Date,Description,Amount\n2026-03-02,A,USD 12.50\n2026-03-03,B,\"-1,200.00 EUR\"\n",
			want: []string{"2 2026-03-02 12.5 USD", "3 2026-03-03 -1200 EUR"}},
		{name: "a column of its own goes first",
			csv:  "Date,Description,Amount,Currency\n2026-03-02,A,12.50,CAD\n",
			want: []string{"2 2026-03-02 12.5 CAD"}},
		{name: "letters that are no currency",
			csv:  "Date,Description,Amount\n2026-03-02,A,QQQ 12.50\n2026-03-03,B,2.50\n",
			want: []string{"2 2026-03-02 refused:", "3 2026-03-03 2.5"}},
	})
}

const securityHead = "Date,Description,Activity,Symbol,Quantity,Price,Amount\n"

func TestParseCSV_UnitsThatDoNotMove(t *testing.T) {
	runCSVCases(t, []csvCase{
		{name: "0 units, or 1 without a security, on a line of money",
			csv:  securityHead + "2026-03-02,Wire,transfer,,0,,500.00\n2026-03-03,Monthly,fee,,1,,-3.00\n2026-03-04,XYZ,dividend,XYZ,0.000,,4.50\n",
			want: []string{"2 2026-03-02 transfer 500", "3 2026-03-03 fee -3", "4 2026-03-04 dividend 4.5"}},
		{name: "units that a dividend or a tax was counted on",
			csv:     securityHead + "2026-03-02,Paid,Event,XYZ,40,0.25,10.00\n2026-03-02,Withheld,Event,XYZ,40,,-1.50\n",
			choices: map[int]string{2: "dividend", 3: "fee"},
			want:    []string{"2 2026-03-02 dividend 10", "3 2026-03-02 fee -1.5"}},
		{name: "units that came in for money are no income",
			csv:     securityHead + "2026-03-02,Reinvested,Event,XYZ,0.25,40,-10.00\n2026-03-02,Reinvested,Event,XYZ,0.25,40,-10.00\n",
			choices: map[int]string{2: "dividend", 3: "interest"},
			want:    []string{"2 2026-03-02 refused:", "3 2026-03-02 refused:"}},
		{name: "units at the price of the file are a trade, not what a fee was counted on",
			csv: securityHead + "2026-03-02,Example Corp,buy,XYZ,10,50.00,-500.00\n2026-03-03,Reinvested,Event,XYZ,0.25,40,-10.00\n" +
				"2026-03-04,Withheld,Event,XYZ,40,,-1.50\n2026-03-05,Custody,Event,,1,50.00,-50.00\n",
			choices: map[int]string{3: "fee", 4: "fee", 5: "fee"},
			want:    []string{"2 2026-03-02 buy XYZ 10 for -500", "3 2026-03-03 refused: The units times the price are the money", "4 2026-03-04 fee -1.5", "5 2026-03-05 fee -50"}},
		{name: "a trade whose units are not in their column",
			csv:  securityHead + "2026-03-02,Buy 3 units,buy,XYZ,,40,-120.00\n",
			want: []string{"2 2026-03-02 refused: The file prints no units for this trade"}},
	})
}

func TestParseCSV_DirectionOfUnitsWithoutASign(t *testing.T) {
	const sale = "2026-03-02,Sold,sell,ABC,5,2.00,10.00\n"
	const refused = " refused: This file prints units without a sign"
	moves := "2026-03-03,Name change,Event,XYZ,30,,\n2026-03-03,Name change,Event,QRS,30,,\n"
	runCSVCases(t, []csvCase{
		{name: "the word says it",
			csv: securityHead + sale + moves, choices: map[int]string{3: "withdrawal", 4: "deposit"},
			want: []string{"2 2026-03-02 sell ABC -5 for 10", "3 2026-03-03 withdrawal XYZ -30", "4 2026-03-03 deposit QRS 30"}},
		{name: "a word that does not say it leaves the line open",
			csv: securityHead + sale + moves, choices: map[int]string{3: "transfer", 4: "transfer"},
			want: []string{"2 2026-03-02 sell ABC -5 for 10", "3 2026-03-03" + refused, "4 2026-03-03" + refused}},
		{name: "units with signs need no word",
			csv: securityHead + "2026-03-02,Sold,sell,ABC,-5,2.00,10.00\n" + moves, choices: map[int]string{3: "transfer", 4: "transfer"},
			want: []string{"2 2026-03-02 sell ABC -5 for 10", "3 2026-03-03 transfer XYZ 30", "4 2026-03-03 transfer QRS 30"}},
	})
}

func TestParseCSV_ContractsAreNotTheirSecurity(t *testing.T) {
	const refused = " refused: This is an option or another contract on XYZ, not XYZ itself"
	runCSVCases(t, []csvCase{
		{name: "money is 100 times units and price",
			csv: securityHead + "2026-03-02,Example Corp,buy,XYZ,10,50.00,-500.00\n" +
				"2026-03-03,CALL Example Corp 04/17/26 55,sell,XYZ,-2,1.25,249.10\n" +
				"2026-03-04,CALL Example Corp 04/17/26 55,buy,XYZ,1,,0.00\n",
			want: []string{"2 2026-03-02 buy XYZ 10 for -500", "3 2026-03-03" + refused, "4 2026-03-04" + refused}},
		{name: "the only trade of the file",
			csv:  securityHead + "2026-03-03,CALL Example Corp 04/17/26 55,sell,XYZ,-2,1.25,249.10\n",
			want: []string{"2 2026-03-03" + refused}},
		{name: "a commission at a hundredth of the price",
			csv: "Date,Description,Activity,Symbol,Quantity,Price,Commission,Amount\n" +
				"2026-03-02,Target 2045 Fund 500,buy,XYZ,10,50.00,0.50,-500.50\n",
			want: []string{"2 2026-03-02 buy XYZ 10 for -500.5"}},
		{name: "a security with numbers in its name",
			csv:  securityHead + "2026-03-02,Target 2045 Fund 500,buy,XYZ,10,50.00,-500.00\n2026-03-03,Target 2045 Fund 500,sell,XYZ,-2,51.00,102.00\n",
			want: []string{"2 2026-03-02 buy XYZ 10 for -500", "3 2026-03-03 sell XYZ -2 for 102"}},
		{name: "a price in hundredths on every line of a plain name",
			csv:  securityHead + "2026-03-02,Example Corp,buy,XYZ,10,0.50,-500.00\n2026-03-03,Example Corp,sell,XYZ,-2,0.51,102.00\n",
			want: []string{"2 2026-03-02 buy XYZ 10 for -500", "3 2026-03-03 sell XYZ -2 for 102"}},
	})
}

func TestParseCSV_TotalsAndShiftedLines(t *testing.T) {
	runCSVCases(t, []csvCase{
		{name: "a total of the other lines",
			csv:  securityHead + "2026-03-02,A,deposit,,,,100.00\n2026-03-03,B,fee,,,,-2.50\nTotal,,,,,,97.50\n",
			want: []string{"2 2026-03-02 deposit 100", "3 2026-03-03 fee -2.5", "4 note"}},
		{name: "another number without a date",
			csv:  securityHead + "2026-03-02,A,deposit,,,,100.00\n2026-03-03,B,fee,,,,-2.50\nTotal,,,,,,97.40\n",
			want: []string{"2 2026-03-02 deposit 100", "3 2026-03-03 fee -2.5", "4 refused:"}},
		{name: "0 below the wrong heading",
			csv:  securityHead + "2026-03-02,A,buy,XYZ,2,5.00,-10.00\n2026-03-03,B,sell,XYZ,-1,5.00,5.00\n2026-03-04,C,buy,XYZ,0,USD,0\n",
			want: []string{"2 2026-03-02 buy XYZ 2 for -10", "3 2026-03-03 sell XYZ -1 for 5", "4 2026-03-04 refused:"}},
	})
}

func TestApplyMappingProposal_BalancePerCurrency(t *testing.T) {
	proposal := MappingProposal{Date: "Day", Amount: "Sum", Description: "Text", Balance: "Left"}
	check := func(name, file string, want bool) {
		t.Run(name, func(t *testing.T) {
			s, err := ApplyMappingProposal([]byte(file), proposal)
			if err != nil {
				t.Fatal(err)
			}
			if got := s.Mapping.Amount == "Sum"; got != want {
				t.Errorf("amount column accepted = %v, want %v", got, want)
			}
		})
	}
	check("two currencies and a gap", "Day,Text,Sum,Left,Currency\n2026-03-02,A,10.00,10.00,USD\n2026-03-02,B,7.00,7.00,EUR\n2026-03-03,C,5.00,15.00,USD\n"+
		"2026-03-04,D,-1.00,6.00,EUR\n2026-03-05,E,-2.00,30.00,USD\n2026-03-06,F,-4.00,26.00,USD\n", true)
	check("another number than the money", "Day,Text,Sum,Left\n2026-03-02,A,10.00,10.00\n2026-03-03,B,5.00,18.00\n2026-03-04,C,6.00,11.00\n2026-03-05,D,7.00,90.00\n", false)
}

func TestRedactSampleValue_KeepsTheNumberOfASecurity(t *testing.T) {
	// The last digit of an ISIN checks the others. A changed one is any identifier.
	if got := redactSampleValue("ZZ0000ABC128"); got != "ZZ0000ABC128" {
		t.Errorf("ISIN = %q", got)
	}
	if got := redactSampleValue("ZZ1234567890"); strings.Contains(got, "1234567890") {
		t.Errorf("identifier = %q, want it redacted", got)
	}
}

// Dates stay as they are. A number between two of them can be an account.
func TestRedactSampleValue_NumberBetweenDates(t *testing.T) {
	if got := redactSampleValue("03/03/2026 as of 03/04/2026"); got != "03/03/2026 as of 03/04/2026" {
		t.Errorf("dates = %q", got)
	}
	for _, cell := range []string{"03/03/2026 987654321 03/04/2026", "03/03/2026 account 987654321 03/04/2026", "03/03/2026 a1@example.com 03/04/2026"} {
		if got := redactSampleValue(cell); strings.Contains(got, "987654321") || strings.Contains(got, "@") {
			t.Errorf("%q went out as %q", cell, got)
		}
	}
}

func TestColumnMapping_Completed(t *testing.T) {
	m := ColumnMapping{Date: "Date", Quantity: "Quantity", Symbol: "Symbol"}
	if !m.LacksTradeColumn() {
		t.Error("units without an activity and money need them")
	}
	if (ColumnMapping{Date: "Date", Amount: "Amount"}).LacksTradeColumn() {
		t.Error("a file of money needs no trade columns")
	}
	got := m.Completed(ColumnMapping{Date: "Other", Activity: "Kind", Symbol: "Name", Debit: "Out", Credit: "In"})
	if want := (ColumnMapping{Date: "Date", Quantity: "Quantity", Symbol: "Symbol", Activity: "Kind", Debit: "Out", Credit: "In"}); got != want {
		t.Errorf("completed = %+v, want %+v", got, want)
	}
	// What a file says about the direction of its money is about one column.
	m = ColumnMapping{Date: "Date", Amount: "Amount"}
	for amount, want := range map[string]ColumnMapping{
		"Amount": {Date: "Date", Amount: "Amount", FlipSign: true},
		"Price":  m,
	} {
		if got := m.Completed(ColumnMapping{Amount: amount, FlipSign: true}); got != want {
			t.Errorf("completed with %s = %+v, want %+v", amount, got, want)
		}
	}
}

func TestParse_OnlyIn(t *testing.T) {
	const head = "Date,Description,Symbol,Quantity,Amount\n"
	for file, want := range map[string]bool{
		"2026-12-01,Pay,,,5.00\n2026-12-02,Upkeep,,,1.00\n":         true,
		"2026-12-01,Pay,,,5.00\n2026-12-02,Upkeep,,,-1.00\n":        false,
		"2026-12-01,Bought,XYZ,1,5.00\n2026-12-02,Bought,XYZ,1,6\n": false,
	} {
		res, err := Parse(strings.NewReader(head+file), ColumnMapping{})
		if err != nil || res.OnlyIn != want {
			t.Errorf("%q: %+v, %v", file, res, err)
		}
	}
}

// A position, a balance and a line of a document have no place for a currency.
func TestCurrencyCodeOutsideTransactions(t *testing.T) {
	if r := NewRow(1, "2026-03-02", "EUR 500.00", "A", 1); r.Valid() {
		t.Errorf("row = %+v", r)
	}
	if r := cashLine(1, "", "EUR 500.00"); r.Err == "" {
		t.Errorf("cash = %+v", r)
	}
	if _, _, ok := ParseClosingBalance("EUR 500.00", "2026-03-02"); ok {
		t.Error("closing balance in another currency accepted")
	}
}
