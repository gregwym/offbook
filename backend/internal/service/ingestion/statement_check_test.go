package ingestion

import (
	"strings"
	"testing"
)

// A card or loan prints what is owed, so its running balance grows with every
// purchase while the rows are negative.
func TestCheckTotals_RunningBalance(t *testing.T) {
	for _, tc := range []struct {
		name, account, opening string
		after                  [3]string
		wrong                  string
	}{
		{"checking", "checking", "100", [3]string{"80", "", "85"}, ""},
		{"checking, wrong", "checking", "100", [3]string{"80", "", "86"}, "lead to 85"},
		{"card owed as positive", "credit_card", "100", [3]string{"120", "", "115"}, ""},
		{"card owed as negative", "credit_card", "-100", [3]string{"-120", "", "-115"}, ""},
		{"card, wrong", "credit_card", "100", [3]string{"120", "", "116"}, "lead to 115"},
		{"loan", "Loan", "100", [3]string{"120", "110", "115"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ext := &Extraction{Statement: &StatementMetadata{AccountType: tc.account, Summary: StatementSummary{Opening: tc.opening}}}
			for i, amount := range []string{"-20", "10", "-5"} {
				row := NewRow(i+1, "2026-05-15", amount, "Row", 1)
				row.BalanceAfter = tc.after[i]
				ext.Rows = append(ext.Rows, row)
			}
			checked, notices := CheckTotals(ext)
			if !checked || len(notices) > 0 != (tc.wrong != "") {
				t.Fatalf("checked %v, notices %+v", checked, notices)
			}
			if tc.wrong != "" && !strings.Contains(notices[0].Message, tc.wrong) {
				t.Errorf("notice %q", notices[0].Message)
			}
		})
	}
}
