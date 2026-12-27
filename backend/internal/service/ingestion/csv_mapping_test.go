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

func boolPtr(v bool) *bool { return &v }

// The manual mapping UI needs the first two data records under the headings,
// aligned by original column, without the statement preamble or a third row.
func TestParse_UnmappableProvidesTwoAlignedSampleRows(t *testing.T) {
	_, err := Parse(strings.NewReader(brokerageActivity), ColumnMapping{})
	var ue *UnmappableError
	if !errors.As(err, &ue) {
		t.Fatalf("err = %v, want UnmappableError", err)
	}
	wantHeaders := []string{"Trade Dt", "Action", "Symbol", "Quantity", "Price", "Security Description", "Net Cash"}
	if !slices.Equal(ue.Headers, wantHeaders) {
		t.Fatalf("headers = %v, want %v", ue.Headers, wantHeaders)
	}
	if len(ue.Samples) != 2 {
		t.Fatalf("samples = %+v, want 2 rows", ue.Samples)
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
	if len(ue.Samples) != 2 || ue.Samples[0].Line != 1 || ue.Samples[0].Values[0] != "2026-12-01" || ue.Samples[0].Values[2] != "Coffee" || ue.Samples[1].Values[1] != "20" {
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
		Date: "When", DateFormat: "YYYY-MM-DD", Amount: "Charged", Description: "What", FlipSign: boolPtr(true),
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

// Price is not money movement. For a buy with positive units, a positive
// price fails the existing trade sign check, so the amount is dropped and the
// person is asked only for the amount.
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
	if len(s.Samples) != 2 {
		t.Errorf("samples = %+v, want 2", s.Samples)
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

func TestApplyMappingProposal_DateFormatMustFitValues(t *testing.T) {
	s, err := ApplyMappingProposal([]byte(brokerageActivity), MappingProposal{
		Date: "Trade Dt", DateFormat: "DD/MM/YYYY", Amount: "Net Cash", Description: "Security Description",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result != nil || !slices.Contains(s.Missing, FieldDate) {
		t.Fatalf("result=%v missing=%v, want missing date", s.Result, s.Missing)
	}
	if s.Mapping.Date != "" || s.Mapping.DateFormat != "" || s.Mapping.Amount != "Net Cash" {
		t.Errorf("mapping = %+v", s.Mapping)
	}
}

func TestApplyMappingProposal_RequiresNamedDateFormat(t *testing.T) {
	s, err := ApplyMappingProposal([]byte(brokerageActivity), MappingProposal{
		Date: "Trade Dt", Amount: "Net Cash", Description: "Security Description", Activity: "Action",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result != nil || s.Mapping.Date != "" || s.Mapping.DateFormat != "" || !slices.Contains(s.Missing, FieldDate) {
		t.Fatalf("date without a clear format was accepted: result=%v mapping=%+v missing=%v", s.Result, s.Mapping, s.Missing)
	}
	if s.Mapping.Amount != "Net Cash" {
		t.Errorf("trusted amount lost: %+v", s.Mapping)
	}
}

func TestApplyMappingProposal_RejectsUnknownDateFormat(t *testing.T) {
	s, err := ApplyMappingProposal([]byte(brokerageActivity), MappingProposal{
		Date: "Trade Dt", DateFormat: "YYYY-DD-MM", Amount: "Net Cash", Description: "Security Description",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result != nil || s.Mapping.Date != "" {
		t.Fatalf("unknown format accepted: result=%v mapping=%+v", s.Result, s.Mapping)
	}
	if !slices.Contains(s.Missing, FieldDate) {
		t.Errorf("missing = %v, want date", s.Missing)
	}
}

func TestApplyMappingProposal_SplitWithEmptyBothSidesDropsSplit(t *testing.T) {
	file := "Booked,Particulars,Out,In\n25/12/2026,Coffee,6.40,\n26/12/2026,Nothing,,\n"
	s, err := ApplyMappingProposal([]byte(file), MappingProposal{
		Date: "Booked", DateFormat: "DD/MM/YYYY", Debit: "Out", Credit: "In", Description: "Particulars",
	})
	if err != nil {
		t.Fatalf("ApplyMappingProposal: %v", err)
	}
	if s.Result != nil {
		t.Fatalf("result = %+v, want manual amount", s.Result)
	}
	if s.Mapping.Debit != "" || s.Mapping.Credit != "" || !slices.Contains(s.Missing, FieldAmount) {
		t.Errorf("mapping = %+v missing = %v", s.Mapping, s.Missing)
	}
	if s.Mapping.Date != "Booked" || s.Mapping.Description != "Particulars" {
		t.Errorf("trusted fields lost: %+v", s.Mapping)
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
