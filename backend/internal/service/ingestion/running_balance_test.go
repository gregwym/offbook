package ingestion

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestCSVRunningBalance(t *testing.T) {
	for name, tc := range map[string]struct {
		csv      string
		mapping  ColumnMapping
		column   string
		closing  string // empty: the file states no balance
		at       string
		unsigned bool
	}{
		"newest first": {
			csv:    "Date,Description,Amount,Balance\n06/30/2026,Rent,-900.00,\"1,100.00\"\n06/15/2026,Pay,1500,\"2,000.00\"\n06/01/2026,Food,-20,500\n",
			column: "Balance", closing: "1100", at: "2026-06-30",
		},
		"oldest first": {
			csv:    "Date,Description,Amount,Running Balance\n06/01/2026,Food,-20,500\n06/15/2026,Pay,1500,2000\n06/30/2026,Rent,-900,1100\n",
			column: "Running Balance", closing: "1100", at: "2026-06-30",
		},
		"no header": {
			csv:    "06/30/2026,Rent,-900,1100\n06/15/2026,Pay,1500,2000\n06/01/2026,Food,-20,500\n",
			column: "Column 4", closing: "1100", at: "2026-06-30",
		},
		"no header, columns named by the owner": {
			csv:     "06/30/2026,Rent,-900,1100\n06/15/2026,Pay,1500,2000\n",
			mapping: ColumnMapping{Date: "Column 1", Description: "Column 2", Amount: "Column 3", Balance: "Column 4"},
			column:  "Column 4", closing: "1100", at: "2026-06-30",
		},
		"a heading in another language": {
			csv:    "Date,Description,Amount,Solde\n06/01/2026,Food,-20,500\n06/15/2026,Pay,1500,2000\n06/30/2026,Rent,-900,1100\n",
			column: "Solde", closing: "1100", at: "2026-06-30",
		},
		"one busy day, newest first in the file": {
			csv:    "Date,Description,Amount,Balance\n06/30/2026,C,-3,94\n06/30/2026,B,-2,97\n06/30/2026,A,-1,99\n",
			column: "Balance", closing: "94", at: "2026-06-30",
		},
		"days newest first, lines of a day oldest first": {
			csv:    "Date,Description,Amount,Balance\n06/30/2026,C,-3,92\n06/30/2026,D,-4,88\n06/01/2026,A,-1,99\n06/01/2026,B,-4,95\n",
			column: "Balance", closing: "88", at: "2026-06-30",
		},
		"equal amounts follow the dates": {
			csv:    "Date,Description,Amount,Balance\n06/01/2026,A,-5,95\n06/02/2026,B,-5,90\n",
			column: "Balance", closing: "90", at: "2026-06-02",
		},
		"one balance per day": {
			csv:    "Date,Description,Debit,Credit,Balance\n06/01/2026,A,10,,\n06/01/2026,B,,30,120\n06/02/2026,C,5,,\n06/02/2026,D,5,,110\n06/03/2026,E,1,,\n",
			column: "Balance", closing: "109", at: "2026-06-03",
		},
		"money owed counts up": {
			csv:    "Date,Description,Amount,Balance\n06/01/2026,A,-10,10\n06/02/2026,B,-20,30\n06/03/2026,Payment,25,5\n",
			column: "Balance", closing: "-5", at: "2026-06-03",
		},
		"purchases listed as positive": {
			csv:     "Date,Description,Amount,Balance\n06/01/2026,A,10,10\n06/02/2026,B,20,30\n06/03/2026,Payment,-25,5\n",
			mapping: ColumnMapping{FlipSign: true},
			column:  "Balance", closing: "-5", at: "2026-06-03",
		},
		"a single line": {
			csv:    "Date,Description,Amount,Balance\n06/01/2026,A,-10,40\n",
			column: "Balance", closing: "40", at: "2026-06-01", unsigned: true,
		},
		"a filtered export still ends at its last line": {
			csv:    "Date,Description,Amount,Balance\n06/01/2026,A,-10,90\n06/02/2026,B,-10,80\n06/20/2026,C,-5,300\n06/21/2026,D,-5,295\n",
			column: "Balance", closing: "295", at: "2026-06-21",
		},
		"numbers that are no balance": {
			csv: "Date,Description,Amount,Balance\n06/01/2026,A,-10,7\n06/02/2026,B,-20,7\n06/03/2026,C,-30,7\n",
		},
		"an unknown column needs proof": {
			csv: "Date,Description,Amount,Points\n06/01/2026,A,-10,90\n06/02/2026,B,-20,70\n",
		},
		"two currencies": {
			csv: "Date,Description,Amount,Currency,Balance\n06/01/2026,A,-10,USD,90\n06/02/2026,B,-20,EUR,70\n",
		},
		"no balance": {csv: "Date,Description,Amount\n06/01/2026,A,-10\n"},
	} {
		t.Run(name, func(t *testing.T) {
			ext, err := CSVExtractor{}.Extract(context.Background(), Document{Data: []byte(tc.csv), CSVMapping: tc.mapping})
			if err != nil {
				t.Fatal(err)
			}
			if ext.Mapping.Balance != tc.column {
				t.Errorf("column %q, want %q", ext.Mapping.Balance, tc.column)
			}
			if tc.closing == "" {
				if ext.ClosingBalance != nil {
					t.Errorf("closing %s, want none", ext.ClosingBalance)
				}
				return
			}
			if ext.ClosingBalance == nil {
				t.Fatal("no closing balance")
			}
			if got := ext.ClosingBalance.String(); got != tc.closing || ext.ClosingBalanceAt.Format(time.DateOnly) != tc.at || ext.ClosingBalanceUnsigned != tc.unsigned {
				t.Errorf("closing %s at %s unsigned %v", got, ext.ClosingBalanceAt.Format(time.DateOnly), ext.ClosingBalanceUnsigned)
			}
			// The commit names the columns that the preview found.
			again, err := CSVExtractor{}.Extract(context.Background(), Document{Data: []byte(tc.csv), CSVMapping: ext.Mapping})
			if err != nil || again.ClosingBalance == nil || !again.ClosingBalance.Equal(*ext.ClosingBalance) {
				t.Errorf("commit reads %v, %v", again, err)
			}
		})
	}
	// Without that proof the owner names the columns.
	_, err := Parse(strings.NewReader("06/30/2026,Rent,-900,1100\n06/15/2026,Pay,1500,2100\n06/01/2026,Food,-20,500\n"), ColumnMapping{})
	var unnamed *UnmappableError
	if !errors.As(err, &unnamed) {
		t.Errorf("numbers that prove nothing: %v", err)
	}
	_, err = Parse(strings.NewReader("Date,Description,Amount\n06/01/2026,A,-10\n"), ColumnMapping{Balance: "Saldo"})
	if err == nil || !strings.Contains(err.Error(), "balance") {
		t.Errorf("a missing balance column: %v", err)
	}
}
