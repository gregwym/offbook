package ingestion

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const brokerageActivity = `Activity for period

Trade Dt,Action,Symbol,Quantity,Price,Security Description,Net Cash
12/15/2026,Buy,ABC,2,40,"Buy Example, Inc.",-81.00
12/17/2026,Sell,ABC,-1,44,Sell Example,43.00
12/18/2026,Buy,ABC,1,41,Buy Third Example,-42.00
`

// The manual mapping UI needs records under the headings, aligned by original
// column, without the statement preamble.
func TestParse_UnmappableProvidesAlignedSampleRows(t *testing.T) {
	_, err := Parse(strings.NewReader(brokerageActivity), ColumnMapping{})
	var ue *UnmappableError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want UnmappableError", err)
	}
	wantHeaders := []string{"Trade Dt", "Action", "Symbol", "Quantity", "Price", "Security Description", "Net Cash"}
	if !slices.Equal(ue.Headers, wantHeaders) {
		t.Fatalf("headers = %v, want %v", ue.Headers, wantHeaders)
	}
	if len(ue.Samples) != 3 {
		t.Fatalf("samples = %+v, want 3 rows", ue.Samples)
	}
	if ue.Samples[0].Line != 4 || ue.Samples[1].Line != 5 {
		t.Errorf("sample lines = %d,%d, want 4,5", ue.Samples[0].Line, ue.Samples[1].Line)
	}
	wantFirst := []string{"12/15/2026", "Buy", "ABC", "2", "40", "Buy Example, Inc.", "-81.00"}
	if !slices.Equal(ue.Samples[0].Values, wantFirst) {
		t.Errorf("sample 1 = %v, want %v", ue.Samples[0].Values, wantFirst)
	}
	wantSecond := []string{"12/17/2026", "Sell", "ABC", "-1", "44", "Sell Example", "43.00"}
	if !slices.Equal(ue.Samples[1].Values, wantSecond) {
		t.Errorf("sample 2 = %v, want %v", ue.Samples[1].Values, wantSecond)
	}
}

func TestParse_UnmappableSamplesKeepQuotedCommasNewlinesAndEmptyCells(t *testing.T) {
	file := "When,Memo,Out,In\n2026-12-01,\"Coffee, tea\",4.50,\n2026-12-02,\"Line one\nLine two\",,20\n"
	_, err := Parse(strings.NewReader(file), ColumnMapping{})
	var ue *UnmappableError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want UnmappableError", err)
	}
	if len(ue.Samples) != 2 {
		t.Fatalf("samples = %+v", ue.Samples)
	}
	first, second := ue.Samples[0].Values, ue.Samples[1].Values
	if len(first) != 4 || len(second) != 4 {
		t.Fatalf("column counts shifted: %v / %v", first, second)
	}
	if first[1] != "Coffee, tea" || first[2] != "4.50" || first[3] != "" {
		t.Errorf("first row = %q", first)
	}
	if second[1] != "Line one\nLine two" || second[2] != "" || second[3] != "20" {
		t.Errorf("second row = %q", second)
	}
}

func TestParse_UnmappableSamplesNumberedHeadlessColumnsKeepFirstRow(t *testing.T) {
	file := "2026-12-01,-4.50,Coffee\n2026-12-02,20,Refund\n2026-12-03,-2,Tea\n"
	_, err := Parse(strings.NewReader(file), ColumnMapping{})
	var ue *UnmappableError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want UnmappableError", err)
	}
	if !slices.Equal(ue.Headers, []string{"Column 1", "Column 2", "Column 3"}) {
		t.Fatalf("headers = %v", ue.Headers)
	}
	if len(ue.Samples) != 3 || ue.Samples[0].Line != 1 || ue.Samples[0].Values[0] != "2026-12-01" || ue.Samples[0].Values[2] != "Coffee" || ue.Samples[1].Values[1] != "20" {
		t.Fatalf("samples = %+v", ue.Samples)
	}
}

func TestParse_UnmappableSamplesOneRowShowsOne(t *testing.T) {
	_, err := Parse(strings.NewReader("Trade Dt,Action,Symbol,Net Cash\n12/15/2026,Buy,ABC,-81.00\n"), ColumnMapping{})
	var ue *UnmappableError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want UnmappableError", err)
	}
	if len(ue.Samples) != 1 || ue.Samples[0].Values[2] != "ABC" {
		t.Fatalf("samples = %+v", ue.Samples)
	}
}

func TestParse_ExplicitDateFormat(t *testing.T) {
	file := "Booked,Particulars,Money Paid,Money Got\n25/12/2026,Coffee,6.40,\n03/01/2027,Salary,,2500.00\n"
	res, err := Parse(strings.NewReader(file), ColumnMapping{
		Date: "Booked", DateFormat: "DD/MM/YYYY", Debit: "Money Paid", Credit: "Money Got", Description: "Particulars",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if res.Mapping.DateFormat != "DD/MM/YYYY" {
		t.Errorf("date format = %q, want DD/MM/YYYY", res.Mapping.DateFormat)
	}
	if got := res.Rows[0].Date.Format("2006-01-02"); got != "2026-12-25" {
		t.Errorf("row 1 date = %s, want 2026-12-25", got)
	}
	if got := res.Rows[1].Date.Format("2006-01-02"); got != "2027-01-03" {
		t.Errorf("row 2 date = %s, want 2027-01-03", got)
	}
	if res.Rows[0].Amount.String() != "-6.4" || res.Rows[1].Amount.String() != "2500" {
		t.Errorf("amounts = %s, %s", res.Rows[0].Amount, res.Rows[1].Amount)
	}
}

func TestApplyMappingProposal_BrokerageActivity(t *testing.T) {
	s, err := ApplyMappingProposal([]byte(brokerageActivity), MappingProposal{
		Date: "Trade Dt", DateFormat: "MM/DD/YYYY", Amount: "Net Cash", Description: "Security Description", Activity: "Action",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result == nil {
		t.Fatalf("result = nil, missing = %v, mapping = %+v", s.Missing, s.Mapping)
	}
	if s.Mapping.Date != "Trade Dt" || s.Mapping.DateFormat != "MM/DD/YYYY" || s.Mapping.Amount != "Net Cash" ||
		s.Mapping.Description != "Security Description" || s.Mapping.Activity != "Action" ||
		s.Mapping.Symbol != "Symbol" || s.Mapping.Quantity != "Quantity" {
		t.Errorf("mapping = %+v", s.Mapping)
	}
	rows := s.Result.Rows
	if len(rows) != 3 {
		t.Fatalf("rows = %d, want 3", len(rows))
	}
	buy, sell := rows[0], rows[1]
	if !buy.Valid() || buy.Line != 4 || buy.Date.Format("2006-01-02") != "2026-12-15" || buy.Activity != "buy" || buy.Symbol != "ABC" ||
		buy.Amount.String() != "2" || buy.Cash == nil || buy.Cash.String() != "-81" || buy.Description != "Buy Example, Inc." {
		t.Errorf("buy row = %+v", buy)
	}
	if !sell.Valid() || sell.Line != 5 || sell.Date.Format("2006-01-02") != "2026-12-17" || sell.Activity != "sell" || sell.Symbol != "ABC" ||
		sell.Amount.String() != "-1" || sell.Cash == nil || sell.Cash.String() != "43" {
		t.Errorf("sell row = %+v", sell)
	}
}

func TestApplyMappingProposal_BankSplitWithDayMonthDates(t *testing.T) {
	file := "Booked,Particulars,Money Paid,Money Got\n25/12/2026,Coffee,6.40,\n03/01/2027,Salary,,2500.00\n"
	s, err := ApplyMappingProposal([]byte(file), MappingProposal{
		Date: "Booked", DateFormat: "DD/MM/YYYY", Debit: "Money Paid", Credit: "Money Got", Description: "Particulars",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result == nil {
		t.Fatalf("result = nil, missing = %v", s.Missing)
	}
	if s.Mapping.Debit != "Money Paid" || s.Mapping.Credit != "Money Got" || s.Mapping.Amount != "" || s.Mapping.DateFormat != "DD/MM/YYYY" {
		t.Errorf("mapping = %+v", s.Mapping)
	}
	rows := s.Result.Rows
	if len(rows) != 2 || rows[0].Date.Format("2006-01-02") != "2026-12-25" || rows[1].Date.Format("2006-01-02") != "2027-01-03" {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Amount.String() != "-6.4" || rows[1].Amount.String() != "2500" {
		t.Errorf("amounts = %s, %s", rows[0].Amount, rows[1].Amount)
	}
}

func TestApplyMappingProposal_SignFlippedOnce(t *testing.T) {
	file := "When,What,Charged\n2026-12-01,Coffee,12.50\n2026-12-02,Refund,-40.00\n"
	s, err := ApplyMappingProposal([]byte(file), MappingProposal{
		Date: "When", DateFormat: "YYYY-MM-DD", Amount: "Charged", Description: "What", MoneyOut: "12.50", MoneyIn: "-40.00",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result == nil {
		t.Fatalf("result = nil, missing = %v", s.Missing)
	}
	if !s.Mapping.FlipSign {
		t.Errorf("flip sign not kept: %+v", s.Mapping)
	}
	if got := s.Result.Rows[0].Amount.String(); got != "-12.5" {
		t.Errorf("first amount = %s, want -12.5 (flipped once)", got)
	}
	if got := s.Result.Rows[1].Amount.String(); got != "40" {
		t.Errorf("second amount = %s, want 40 (flipped once)", got)
	}
}

// Two cells that AI quotes say which way money goes. A quote that is not in the
// file says nothing, and neither does one of a column without any sign if the
// activity of each line gives the direction.
func TestApplyMappingProposal_SignNeedsEvidence(t *testing.T) {
	const card = "When,Kind,What,Charged\n2026-12-01,A,Coffee,12.50\n2026-12-02,B,Refund,-40.00\n"
	const unsigned = "When,Kind,What,Charged\n2026-12-01,A,Coffee,12.50\n2026-12-02,B,Refund,40.00\n"
	for _, tc := range []struct {
		name, file, out, in, activity string
		flip                          bool
	}{
		{"money out is positive", card, "12.50", "-40.00", "Kind", true},
		{"one example", card, "12.50", "", "Kind", true},
		{"money in is positive too", card, "12.50", "12.50", "", false},
		{"money out is negative", card, "-40.00", "12.50", "", false},
		{"not in the file", card, "99.00", "", "", false},
		{"no example", card, "", "", "", false},
		{"no sign, but an activity", unsigned, "12.50", "", "Kind", false},
		{"no sign and only purchases", unsigned, "12.50", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, err := ApplyMappingProposal([]byte(tc.file), MappingProposal{Date: "When", Amount: "Charged", Description: "What", Activity: tc.activity, MoneyOut: tc.out, MoneyIn: tc.in})
			if err != nil || s.Result == nil || s.Mapping.FlipSign != tc.flip {
				t.Errorf("suggestion = %+v, %v, want flip %t", s, err, tc.flip)
			}
		})
	}
}

// An amount column without any sign does not say which way money went, if AI
// quotes a positive cell for both ways. The activity of each line does, and a
// line whose activity can be either one stays a question.
func TestApplyMappingProposal_MoneyWithoutSigns(t *testing.T) {
	const file = "When,What,Charged,Left\n" +
		"2026-12-01,Dividend,2.00,102.00\n2026-12-02,Fee,1.00,101.00\n2026-12-03,Transfer,40.00,61.00\n2026-12-04,Interest,3.00,64.00\n2026-12-05,Payslip,50.00,114.00\n"
	const open = "open"
	for _, tc := range []struct {
		name, file string
		p          MappingProposal
		want       []string
	}{
		{"AI quotes both ways", file, MappingProposal{Description: "What", MoneyOut: "1.00", MoneyIn: "50.00"}, []string{"2", "-1", open, open, open}},
		{"one column is description and activity", file, MappingProposal{Description: "What", Activity: "What", MoneyOut: "1.00", MoneyIn: "2.00"}, []string{"2", "-1", open, open, open}},
		{"an activity column and one way", file, MappingProposal{Activity: "What", MoneyOut: "1.00"}, []string{"2", "-1", open, open, open}},
		{"with a balance", file, MappingProposal{Description: "What", Balance: "Left", MoneyOut: "1.00", MoneyIn: "50.00"}, []string{"2", "-1", open, open, open}},
		{"a sign on one line", strings.Replace(file, "Fee,1.00", "Fee,-1.00", 1), MappingProposal{Description: "What", MoneyOut: "40.00", MoneyIn: "50.00"}, []string{"2", "-1", "40", "3", "50"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.p.Date, tc.p.Amount = "When", "Charged"
			s, err := ApplyMappingProposal([]byte(tc.file), tc.p)
			if err != nil || s.Result == nil {
				t.Fatalf("suggestion = %+v, %v", s, err)
			}
			var got []string
			for _, row := range s.Result.Rows {
				if row.ActivityUnresolved {
					got = append(got, open)
				} else {
					got = append(got, row.Amount.String())
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("amounts = %v, want %v", got, tc.want)
			}
		})
	}
}

// The same column of a brokerage file: a purchase goes out and a sale comes in,
// also if somebody chose that, and what a person chooses gives cash its way. A
// column with a minus sign somewhere is never read like this.
func TestParseWithActivities_MoneyWithoutSigns(t *testing.T) {
	const file = "Date,Description,Activity,Symbol,Quantity,Amount\n" +
		"2026-12-01,Example Fund,Buy,XYZ,4,20.00\n2026-12-02,Example Fund,Order,XYZ,2,10.00\n2026-12-03,Example Fund,Order,XYZ,-1,6.00\n" +
		"2026-12-04,Interest,Interest,,,1.00\n2026-12-05,Moved,Transfer,,,9.00\n2026-12-06,Total,Closing balance,,,30.00\n"
	chosen := map[int]string{3: "buy", 4: "sell", 5: "interest", 6: "withdrawal"}
	for name, tc := range map[string]struct {
		file     string
		mapping  ColumnMapping
		unsigned bool
		want     []string
	}{
		"no sign":        {file, ColumnMapping{Unsigned: true}, true, []string{"-20", "-10", "6", "1", "-9", "30"}},
		"flipped":        {file, ColumnMapping{Unsigned: true, FlipSign: true}, true, []string{"-20", "-10", "6", "-1", "9", "30"}},
		"one minus sign": {strings.Replace(file, ",9.00", ",-9.00", 1), ColumnMapping{Unsigned: true}, false, nil},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := ParseWithActivities(strings.NewReader(tc.file), tc.mapping, chosen)
			if err != nil || res.Mapping.Unsigned != tc.unsigned {
				t.Fatalf("mapping = %+v, %v", res.Mapping, err)
			}
			for i, want := range tc.want {
				row := res.Rows[i]
				got := row.Amount
				if row.Cash != nil {
					got = *row.Cash
				}
				if !row.Valid() || got.String() != want {
					t.Errorf("line %d = %+v, want %s", row.Line, row, want)
				}
			}
		})
	}
}

func TestColumnMapping_CompletedKeepsUnsigned(t *testing.T) {
	with := ColumnMapping{Amount: "Sum", Unsigned: true, Currency: "Code"}
	for amount, want := range map[string]bool{"": true, "Sum": true, "Other": false} {
		if got := (ColumnMapping{Amount: amount}).Completed(with); got.Unsigned != want {
			t.Errorf("amount %q: %+v, want unsigned %t", amount, got, want)
		}
	}
}

// The currency of the money is never guessed. AI names a column of codes or the
// code that the file states, and the file must not contradict it.
func TestApplyMappingProposal_Currency(t *testing.T) {
	const two = "When,What,Net,Money kind,Priced in\n2026-12-01,Coffee,-6.40,SEK,USD\n2026-12-02,Salary,40.00,SEK,EUR\n"
	const odd = "When,What,Net,Money kind\n2026-12-01,Coffee,-6.40,Kronor\n2026-12-02,Salary,40.00,Kronor\n"
	const mixed = "When,What,Net,Money kind\n2026-12-01,Coffee,-6.40,USD\n2026-12-02,Salary,40.00,EUR\n"
	for _, tc := range []struct {
		name, file, column, code string
		currency                 string
		missing                  []string
	}{
		{"column", two, "Money kind", "", "SEK", nil},
		{"column that is not codes, with its code", odd, "Money kind", "SEK", "SEK", nil},
		{"column that is not codes", odd, "Money kind", "", "", []string{FieldCurrency}},
		{"code against a full column", two, "", "GBP", "", nil},
		{"code against a column with several", mixed, "", "USD", "", nil},
		{"code against a column with several, in the heading", strings.Replace(mixed, "Net", "Net (USD)", 1), "", "USD", "USD", nil},
		{"code in the heading of a price only", "When,What,Net,Money kind,Price (USD)\n2026-12-01,Coffee,-6.40,USD,3.20\n2026-12-02,Salary,40.00,EUR,4.10\n", "", "USD", "", nil},
		{"nothing", two, "", "", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			amount := strings.Split(tc.file, ",")[2]
			s, err := ApplyMappingProposal([]byte(tc.file), MappingProposal{Date: "When", Amount: amount, Description: "What", Currency: tc.column, CurrencyCode: tc.code})
			if err != nil || !slices.Equal(s.Missing, tc.missing) {
				t.Fatalf("suggestion = %+v, %v, want missing %v", s, err, tc.missing)
			}
			if tc.missing != nil {
				return
			}
			if got := s.Result.Rows[0].Currency; got != tc.currency {
				t.Errorf("currency = %q, want %q", got, tc.currency)
			}
			// Without an answer, the import hears which currencies the file prints.
			if want := tc.currency == ""; (len(s.Result.Currencies) > 0) != want {
				t.Errorf("currencies = %v", s.Result.Currencies)
			}
		})
	}
}

func TestApplyMappingProposal_RejectsPriceAsAmount(t *testing.T) {
	s, err := ApplyMappingProposal([]byte(brokerageActivity), MappingProposal{
		Date: "Trade Dt", DateFormat: "MM/DD/YYYY", Amount: "Price", Description: "Security Description", Activity: "Action",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result != nil {
		t.Fatalf("Price was accepted as Amount: %+v", s.Result.Rows)
	}
	if !slices.Contains(s.Missing, FieldAmount) {
		t.Errorf("missing = %v, want amount", s.Missing)
	}
	if s.Mapping.Date != "Trade Dt" || s.Mapping.DateFormat != "MM/DD/YYYY" || s.Mapping.Description != "Security Description" {
		t.Errorf("trusted fields lost: %+v", s.Mapping)
	}
	if s.Mapping.Amount != "" {
		t.Errorf("amount = %q, want empty", s.Mapping.Amount)
	}
	if len(s.Samples) != 3 {
		t.Errorf("samples = %+v, want 3", s.Samples)
	}
}

func TestApplyMappingProposal_KeepsTrustedPartWhenUncertain(t *testing.T) {
	s, err := ApplyMappingProposal([]byte(brokerageActivity), MappingProposal{
		Date: "Trade Dt", DateFormat: "MM/DD/YYYY", Description: "Security Description",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result != nil || !slices.Contains(s.Missing, FieldAmount) {
		t.Fatalf("result=%v missing=%v, want missing amount", s.Result, s.Missing)
	}
	if s.Mapping.Date != "Trade Dt" || s.Mapping.Description != "Security Description" || s.Mapping.Amount != "" {
		t.Errorf("mapping = %+v", s.Mapping)
	}
}

func TestApplyMappingProposal_IgnoresColumnsNotInFile(t *testing.T) {
	s, err := ApplyMappingProposal([]byte(brokerageActivity), MappingProposal{
		Date: "Not A Column", DateFormat: "MM/DD/YYYY", Amount: "Net Cash", Description: "Security Description",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result != nil || !slices.Contains(s.Missing, FieldDate) {
		t.Fatalf("result=%v missing=%v, want missing date", s.Result, s.Missing)
	}
	if s.Mapping.Date != "" || s.Mapping.Amount != "Net Cash" {
		t.Errorf("mapping = %+v", s.Mapping)
	}
}

// AI sees a few dates and the file has them all. Whatever it says about the order
// of day and month, the only order that reads every line is used.
func TestApplyMappingProposal_FileDecidesDateOrder(t *testing.T) {
	const proven = "Booked,Particulars,Net\n03/04/2026,Coffee,-6.40\n25/12/2026,Salary,2500.00\nEnd of statement,,\n"
	const open = "Booked,Particulars,Net\n03/04/2026,Coffee,-6.40\n05/06/2026,Salary,2500.00\n"
	for _, said := range []string{"DD/MM/YYYY", "MM/DD/YYYY", "YYYY-DD-MM", ""} {
		p := MappingProposal{Date: "Booked", DateFormat: said, Amount: "Net", Description: "Particulars"}
		s, err := ApplyMappingProposal([]byte(proven), p)
		if err != nil || s.Result == nil || s.Mapping.DateFormat != "DD/MM/YYYY" || s.Result.Rows[0].Date.Month() != 4 {
			t.Errorf("%q: suggestion = %+v, %v, want the day first", said, s, err)
		}
		s, err = ApplyMappingProposal([]byte(open), p)
		if err != nil || s.Result != nil || s.Mapping.Date != "" || !slices.Equal(s.Missing, []string{FieldDate}) || s.Mapping.Amount != "Net" {
			t.Errorf("%q: suggestion = %+v, %v, want a person to choose the date", said, s, err)
		}
	}
}

func TestApplyMappingProposal_SplitRowWithoutMoneyIsANote(t *testing.T) {
	file := "Booked,Particulars,Out,In\n25/12/2026,Coffee,6.40,\n26/12/2026,Nothing,,\n"
	s, err := ApplyMappingProposal([]byte(file), MappingProposal{
		Date: "Booked", DateFormat: "DD/MM/YYYY", Debit: "Out", Credit: "In", Description: "Particulars",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result == nil || len(s.Result.Rows) != 1 || !s.Result.Rows[0].Valid() || len(s.Result.Notes) != 1 {
		t.Fatalf("suggestion = %+v, want the payment read and the empty row as a note", s)
	}
	if s.Mapping.Debit != "Out" || s.Mapping.Credit != "In" {
		t.Errorf("mapping = %+v, want both money columns", s.Mapping)
	}
}

// Rows with money only in a column that the proposal left out are not skipped
// one by one: the money column was not understood.
func TestApplyMappingProposal_MoneyInUnnamedColumnNeedsAPerson(t *testing.T) {
	file := "Booked,Particulars,Out,In\n25/12/2026,Coffee,6.40,\n26/12/2026,Salary,,2500.00\nEnd of statement,,,\n"
	s, err := ApplyMappingProposal([]byte(file), MappingProposal{
		Date: "Booked", DateFormat: "DD/MM/YYYY", Credit: "In", Description: "Particulars",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result != nil || !slices.Contains(s.Missing, FieldAmount) {
		t.Fatalf("suggestion = %+v, want manual amount", s)
	}
	if s.Mapping.Credit != "" || s.Mapping.Date != "Booked" || s.Mapping.Description != "Particulars" {
		t.Errorf("mapping = %+v, want only the trusted fields", s.Mapping)
	}
}

// A row without a balance must not make a running balance look like the amount.
func TestApplyMappingProposal_BalanceWithGapIsStillNotTheAmount(t *testing.T) {
	file := "Booked,Particulars,Out,In,Left\n25/12/2026,Coffee,6.40,,993.60\n26/12/2026,Card replaced,,,\n" +
		"27/12/2026,Salary,,2500.00,3493.60\n28/12/2026,Rent,900.00,,2593.60\n"
	p := MappingProposal{Date: "Booked", DateFormat: "DD/MM/YYYY", Amount: "Left", Description: "Particulars"}
	s, err := ApplyMappingProposal([]byte(file), p)
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result != nil || s.Mapping.Amount != "" || !slices.Contains(s.Missing, FieldAmount) {
		t.Errorf("suggestion = %+v, want manual amount", s)
	}
	p.Amount, p.Debit, p.Credit, p.Balance = "", "Out", "In", "Left"
	s, err = ApplyMappingProposal([]byte(file), p)
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result == nil || s.Mapping.Debit != "Out" || s.Mapping.Credit != "In" || s.Mapping.Balance != "Left" {
		t.Errorf("suggestion = %+v, want the split and its balance", s)
	}
}

// A date column that is empty on most payments does not date them. The one that
// has a date on all of them does. Two such columns are for a person to choose.
func TestApplyMappingProposal_MostlyEmptyDateColumn(t *testing.T) {
	p := MappingProposal{Date: "Cleared", DateFormat: "YYYY-MM-DD", Amount: "Net", Description: "Particulars"}
	for _, tc := range []struct{ file, date string }{
		{"Booked,Cleared,Particulars,Net\n2026-12-25,2026-12-26,Coffee,-6.40\n2026-12-26,,Salary,2500.00\n2026-12-27,--,Rent,-900.00\n", "Booked"},
		{"Booked,Cleared,Particulars,Net,Seen\n2026-12-25,2026-12-26,Coffee,-6.40,2026-12-26\n2026-12-26,,Salary,2500.00,2026-12-27\n2026-12-27,--,Rent,-900.00,2026-12-28\n", ""},
	} {
		s, err := ApplyMappingProposal([]byte(tc.file), p)
		if err != nil {
			t.Fatal(err)
		}
		if s.Mapping.Date != tc.date || (s.Result != nil) != (tc.date != "") {
			t.Errorf("suggestion = %+v, want date column %q", s, tc.date)
		}
	}
}

func TestApplyMappingProposal_TextColumnIsNotTheAmount(t *testing.T) {
	file := "Booked,Particulars,Memo,Net\n2026-12-25,Coffee,12,-6.40\n2026-12-26,Salary,December,2500.00\n2026-12-27,Rent,January,-900.00\n"
	s, err := ApplyMappingProposal([]byte(file), MappingProposal{
		Date: "Booked", DateFormat: "YYYY-MM-DD", Amount: "Memo", Description: "Particulars",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result != nil || !slices.Contains(s.Missing, FieldAmount) {
		t.Errorf("suggestion = %+v, want manual amount", s)
	}
}

func TestRedactCSVSamplesDropsIdentifiersAndKeepsMappingValues(t *testing.T) {
	headers := []string{"Account Number", "Booked", "Particulars", "Money Paid", "Money Got", "Contact", "Memo", "Account Balance"}
	rows := [][]string{
		{"1234567890", "25/12/2026", "Coffee", "6.40", "", "alice@example.com", "Paid from acct 9876543210 ref AB12", "1000.00"},
		{"0987654321", "03/01/2027", "Salary", "", "2500.00", "bob@example.com", "Call 555-123-4567", "3500.00"},
	}
	outHeaders, outRows := RedactCSVSamples(headers, rows)
	if slices.Contains(outHeaders, "Account Number") || slices.Contains(outHeaders, "Contact") {
		t.Fatalf("identifier columns were kept: %v", outHeaders)
	}
	if !slices.Equal(outHeaders, []string{"Booked", "Particulars", "Money Paid", "Money Got", "Memo", "Account Balance"}) {
		t.Fatalf("headers = %v", outHeaders)
	}
	flat := strings.Join(outHeaders, ",")
	for _, row := range outRows {
		flat += "|" + strings.Join(row, ",")
	}
	for _, leaked := range []string{"1234567890", "0987654321", "alice@example.com", "bob@example.com", "9876543210", "555-123-4567"} {
		if strings.Contains(flat, leaked) {
			t.Errorf("redacted samples leaked %q: %s", leaked, flat)
		}
	}
	for _, want := range []string{"25/12/2026", "03/01/2027", "Coffee", "6.40", "2500.00", "1000.00", "[redacted]"} {
		if !strings.Contains(flat, want) {
			t.Errorf("redacted samples lost %q: %s", want, flat)
		}
	}
	if len(outRows) != 2 || len(outRows[0]) != len(outHeaders) || len(outRows[1]) != len(outHeaders) {
		t.Fatalf("rows lost alignment: headers=%v rows=%v", outHeaders, outRows)
	}
	// The owner's local rows are untouched by redaction.
	if rows[0][0] != "1234567890" || rows[0][5] != "alice@example.com" {
		t.Errorf("original samples were mutated: %v", rows)
	}
}

func TestRedactCSVSamples_TrailingPeriodDoesNotIdentifyMoney(t *testing.T) {
	_, rows := RedactCSVSamples([]string{"Memo", "Flow", "When"}, [][]string{{"9876543210.", "12345678.90", "2026-12-15"}})
	if !slices.Equal(rows[0], []string{"[redacted].", "12345678.90", "2026-12-15"}) {
		t.Fatalf("redacted samples = %v", rows)
	}
}

// A column whose heading no rule knows can hold a short account number.
func TestRedactCSVSamples_ShortNumberWithoutKnownMeaning(t *testing.T) {
	_, rows := RedactCSVSamples([]string{"Konto", "Pieces", "Flow", "When"}, [][]string{{"48213", "1200", "-12345.00", "2026-12-15"}})
	if !slices.Equal(rows[0], []string{"[redacted]", "1200", "-12345.00", "2026-12-15"}) {
		t.Fatalf("redacted samples = %v", rows)
	}
}

func TestApplyMappingProposal_RejectsRunningBalanceAsAmount(t *testing.T) {
	file := "When,What,Amount,Balance\n2026-12-01,Coffee,-5.00,1000.00\n2026-12-02,Salary,2000.00,3000.00\n2026-12-03,Rent,-1500.00,1500.00\n"
	for _, proposal := range []MappingProposal{
		{Date: "When", DateFormat: "YYYY-MM-DD", Description: "What", Amount: "Balance"},
		{Date: "When", DateFormat: "YYYY-MM-DD", Description: "What", Amount: "Balance", Balance: "Amount"},
	} {
		s, err := ApplyMappingProposal([]byte(file), proposal)
		if err != nil {
			t.Fatalf("ApplyMappingProposal: %v", err)
		}
		if s.Result != nil {
			t.Fatalf("running balance accepted as Amount: %+v", s.Result.Rows)
		}
		if !slices.Contains(s.Missing, FieldAmount) {
			t.Errorf("missing = %v, want amount", s.Missing)
		}
		if s.Mapping.Date != "When" || s.Mapping.Description != "What" || s.Mapping.Amount != "" || s.Mapping.Balance != "" {
			t.Errorf("mapping = %+v", s.Mapping)
		}
	}

	// The real amount reconciles with the running balance and is accepted.
	s, err := ApplyMappingProposal([]byte(file), MappingProposal{
		Date: "When", DateFormat: "YYYY-MM-DD", Description: "What", Amount: "Amount", Balance: "Balance",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result == nil || s.Mapping.Amount != "Amount" || s.Mapping.Balance != "Balance" {
		t.Fatalf("reconciled amount/balance rejected: mapping=%+v missing=%v", s.Mapping, s.Missing)
	}
	if len(s.Result.Rows) != 3 || s.Result.Rows[0].Amount.String() != "-5" || s.Result.Rows[1].Amount.String() != "2000" || s.Result.Rows[2].Amount.String() != "-1500" {
		t.Errorf("rows = %+v", s.Result.Rows)
	}

	// A single row named as a balance is refused too: its heading alone proves
	// the column holds balances, not transaction amounts.
	oneRow := "When,What,Balance\n2026-12-01,Coffee,1000.00\n"
	got, err := ApplyMappingProposal([]byte(oneRow), MappingProposal{
		Date: "When", DateFormat: "YYYY-MM-DD", Description: "What", Amount: "Balance",
	})
	if err != nil || got.Result != nil || got.Mapping.Amount != "" || !slices.Contains(got.Missing, FieldAmount) {
		t.Fatalf("single-row balance accepted as amount: result=%v mapping=%+v missing=%v err=%v", got.Result, got.Mapping, got.Missing, err)
	}
}

func TestApplyMappingProposal_RejectsAmbiguousDateOrder(t *testing.T) {
	file := "When,What,Amount\n03/04/2026,Coffee,-5.00\n05/06/2026,Salary,2000.00\n"
	for _, format := range []string{"MM/DD/YYYY", "DD/MM/YYYY"} {
		s, err := ApplyMappingProposal([]byte(file), MappingProposal{
			Date: "When", DateFormat: format, Description: "What", Amount: "Amount",
		})
		if err != nil {
			t.Fatalf("ApplyMappingProposal: %v", err)
		}
		if s.Result != nil {
			t.Fatalf("%s accepted on dates that read both ways: %+v", format, s.Result.Rows)
		}
		if s.Mapping.Date != "" || s.Mapping.DateFormat != "" || !slices.Contains(s.Missing, FieldDate) {
			t.Errorf("ambiguous date kept: mapping=%+v missing=%v", s.Mapping, s.Missing)
		}
		if s.Mapping.Amount != "Amount" || s.Mapping.Description != "What" {
			t.Errorf("trusted columns lost: %+v", s.Mapping)
		}
	}
	// One row with a day above 12 proves the order.
	clear := "When,What,Amount\n25/12/2026,Coffee,-5.00\n03/01/2027,Salary,2000.00\n"
	s, err := ApplyMappingProposal([]byte(clear), MappingProposal{
		Date: "When", DateFormat: "DD/MM/YYYY", Description: "What", Amount: "Amount",
	})
	if err != nil || s.Result == nil || s.Mapping.DateFormat != "DD/MM/YYYY" {
		t.Fatalf("clear day/month order rejected: result=%v mapping=%+v err=%v", s.Result, s.Mapping, err)
	}
}

func TestApplyMappingProposal_ManualMappingStillWorksWithoutSuggestion(t *testing.T) {
	// The baseline repro: mapping only the three needed columns parses both
	// securities rows and keeps their signs and cash amounts.
	res, err := Parse(strings.NewReader(brokerageActivity), ColumnMapping{
		Date: "Trade Dt", Amount: "Net Cash", Description: "Security Description",
	})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(res.Rows) != 3 || !res.Rows[0].Valid() || !res.Rows[1].Valid() {
		t.Fatalf("rows = %+v", res.Rows)
	}
	if res.Rows[0].Activity != "buy" || res.Rows[0].Cash == nil || res.Rows[0].Cash.String() != "-81" {
		t.Errorf("buy = %+v", res.Rows[0])
	}
	if res.Rows[1].Activity != "sell" || res.Rows[1].Cash == nil || res.Rows[1].Cash.String() != "43" {
		t.Errorf("sell = %+v", res.Rows[1])
	}
}

func TestApplyMappingProposal_SellOnly(t *testing.T) {
	const file = "Trade Dt,Action,Symbol,Quantity,Price,Security Description,Net Cash\n12/17/2026,Sell,ABC,-2,40,Sell Example,79.00\n"
	p := MappingProposal{Date: "Trade Dt", DateFormat: "MM/DD/YYYY", Description: "Security Description", Activity: "Action", Symbol: "Symbol", Quantity: "Quantity"}
	for _, name := range []string{"amount", "credit", "net"} {
		t.Run(name, func(t *testing.T) {
			proposal := p
			switch name {
			case "amount":
				proposal.Amount = "Price"
			case "credit":
				proposal.Credit = "Price"
			case "net":
				proposal.Amount = "Net Cash"
			}
			s, err := ApplyMappingProposal([]byte(file), proposal)
			if err != nil {
				t.Fatal(err)
			}
			if name == "net" {
				if s.Result == nil || len(s.Result.Rows) != 1 || s.Result.Rows[0].Cash == nil || s.Result.Rows[0].Cash.String() != "79" || s.Result.Rows[0].Amount.String() != "-2" {
					t.Fatalf("wrong sale: %+v", s)
				}
				return
			}
			if s.Result != nil || !slices.Equal(s.Missing, []string{FieldAmount}) || s.Mapping.Quantity != p.Quantity || s.Mapping.Activity != p.Activity || s.Mapping.Symbol != p.Symbol {
				t.Fatalf("expected only cash to need mapping: %+v", s)
			}
		})
	}
}

func TestApplyMappingProposal_BalanceOrder(t *testing.T) {
	lines := []string{"2026-12-01,Coffee,-5,1000", "2026-12-02,Salary,2000,3000", "2026-12-03,Rent,-1500,1500"}
	for _, name := range []string{"oldest first", "newest first"} {
		t.Run(name, func(t *testing.T) {
			rows := slices.Clone(lines)
			if name == "newest first" {
				slices.Reverse(rows)
			}
			file := []byte("When,What,Flow,Ledger Total\n" + strings.Join(rows, "\n") + "\n")
			p := MappingProposal{Date: "When", DateFormat: "YYYY-MM-DD", Description: "What", Amount: "Ledger Total"}
			s, err := ApplyMappingProposal(file, p)
			if err != nil || s.Result != nil || !slices.Equal(s.Missing, []string{FieldAmount}) || s.Mapping.Date != p.Date || s.Mapping.Description != p.Description {
				t.Errorf("expected only amount to need mapping: %+v, %v", s, err)
			}
			p.Amount, p.Balance = "Flow", "Ledger Total"
			s, err = ApplyMappingProposal(file, p)
			if err != nil || s.Result == nil || s.Mapping.Amount != p.Amount || s.Mapping.Balance != p.Balance {
				t.Errorf("reconciled flow rejected: %+v, %v", s, err)
			}
			p.MoneyOut, p.MoneyIn = "2000", "-5"
			s, err = ApplyMappingProposal(file, p)
			if err != nil || s.Result == nil || s.Mapping.FlipSign {
				t.Errorf("wrong examples beat the balance: %+v, %v", s, err)
			}
		})
	}
}

func TestApplyMappingProposal_FlowDifferenceMatchesOlderBalance(t *testing.T) {
	const older = "2026-12-01,Refund,10,20\n"
	const newer = "2026-12-02,Deposit,30,50\n"
	for _, tc := range []struct{ name, rows, firstAmount string }{
		{"oldest first", older + newer, "10"},
		{"newest first", newer + older, "30"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := []byte("When,What,Flow,Ledger Total\n" + tc.rows)
			p := MappingProposal{Date: "When", DateFormat: "YYYY-MM-DD", Description: "What", Amount: "Flow", Balance: "Ledger Total"}
			s, err := ApplyMappingProposal(file, p)
			if err != nil || s.Result == nil || s.Mapping.Amount != p.Amount || s.Mapping.Balance != p.Balance ||
				len(s.Result.Rows) != 2 || s.Result.Rows[0].Amount.String() != tc.firstAmount {
				t.Fatalf("expected the two cash flows in file order, got %+v, %v", s, err)
			}
		})
	}
}

func TestApplyMappingProposal_NewestFirstSplit(t *testing.T) {
	const file = "When,What,Out,In,Ledger Total\n2026-12-03,Rent,1500,,1500\n2026-12-02,Salary,,2000,3000\n2026-12-01,Coffee,5,,1000\n"
	p := MappingProposal{Date: "When", DateFormat: "YYYY-MM-DD", Description: "What", Credit: "Ledger Total"}
	s, err := ApplyMappingProposal([]byte(file), p)
	if err != nil || s.Result != nil || s.Mapping.Credit != "" || !slices.Equal(s.Missing, []string{FieldAmount}) {
		t.Fatalf("balance accepted as credit: %+v, %v", s, err)
	}
	p.Debit, p.Credit, p.Balance = "Out", "In", "Ledger Total"
	s, err = ApplyMappingProposal([]byte(file), p)
	if err != nil || s.Result == nil || s.Mapping.Balance != p.Balance || s.Result.Rows[0].Amount.String() != "-1500" {
		t.Fatalf("reconciled split rejected: %+v, %v", s, err)
	}
}

// The rows that AI and the owner see fill every column that has a value
// somewhere, and rows that repeat what is shown wait for the ones that do not.
func TestParse_SamplesShowWhatTheFileHas(t *testing.T) {
	var file strings.Builder
	file.WriteString("Traded,Settled,Event,Side,Memo\n")
	for range 20 {
		file.WriteString("-,2026-12-01,Income,,\n")
	}
	file.WriteString("2026-12-02,2026-12-03,Order,IN,First\n2026-12-04,2026-12-05,Order,OUT,\nThis list may be incomplete,,,,\n")
	_, err := Parse(strings.NewReader(file.String()), ColumnMapping{})
	var ue *UnmappableError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want UnmappableError", err)
	}
	if len(ue.Samples) != sampleRows || !slices.Equal(ue.Samples[0].Values, []string{"2026-12-02", "2026-12-03", "Order", "IN", "First"}) {
		t.Fatalf("samples = %+v, want the fullest row first", ue.Samples)
	}
	var words []string
	for _, row := range ue.Samples {
		words = append(words, row.Values...)
	}
	if !slices.Contains(words, "OUT") || !slices.Contains(words, "Income") || slices.Contains(words, "This list may be incomplete") {
		t.Errorf("samples = %+v", ue.Samples)
	}
}

// Chosen by AI or a person, a split of money alone cannot be right.
func TestParseWithActivities_SplitNeedsUnits(t *testing.T) {
	file := "Date,Activity,Symbol,Quantity,Amount,Description\n2026-12-01,Reorganisation,ABC,,21.68,Example\n2026-12-02,Reorganisation,ABC,3,,Example\n"
	res, err := ParseWithActivities(strings.NewReader(file), ColumnMapping{}, map[int]string{2: "split", 3: "split"})
	if err != nil {
		t.Fatal(err)
	}
	if money, units := res.Rows[0], res.Rows[1]; !money.ActivityUnresolved || !units.Valid() || units.Activity != ActivitySplit {
		t.Errorf("rows = %+v", res.Rows)
	}
}
