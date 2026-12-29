package merchant

import "testing"

func TestCSVNameText(t *testing.T) {
	for _, tc := range []struct {
		description, category string
		debit                 bool
		want                  string
	}{
		{"Online transfer from Example Bank", "interest", false, "Online Interest from Example Bank"},
		{"DEPOSIT FROM EXAMPLE BANK", "interest", false, "INTEREST FROM EXAMPLE BANK"},
		{"Certificate of Deposit", "interest", false, "Interest from Certificate of Deposit"},
		{"Bank Deposit Sweep", "interest", false, "Interest from Bank Deposit Sweep"},
		{"Example Growth ETF", "dividends", false, "Dividend from Example Growth ETF"},
		{"Signup bonus", "rewards", false, "Signup bonus"},
		{"Transfer from Example Bank", "transfer", false, "Transfer from Example Bank"},
		{"Transfer to Example Bank", "interest", true, "Transfer to Example Bank"},
	} {
		if got := CSVNameText(tc.description, tc.category, tc.debit); got != tc.want {
			t.Errorf("CSVNameText(%q, %q, %v) = %q, want %q", tc.description, tc.category, tc.debit, got, tc.want)
		}
	}
}
