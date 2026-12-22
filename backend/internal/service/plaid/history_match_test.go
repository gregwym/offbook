package plaid

import (
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func TestMatchHistory(t *testing.T) {
	day := func(n int) time.Time { return time.Date(2026, time.November, n, 0, 0, 0, 0, time.UTC) }
	for _, tc := range []struct {
		name          string
		entries, rows []int // days, in the order the bank sends them
		want          map[int]int
	}{
		{"every row that can pair does", []int{1, 6}, []int{5, 10}, map[int]int{0: 0, 1: 1}},
		{"in any order", []int{6, 1}, []int{10, 5}, map[int]int{0: 0, 1: 1}},
		{"the nearest of two", []int{2, 5}, []int{6}, map[int]int{0: 1}},
		{"the same day comes first", []int{1, 5}, []int{5, 6}, map[int]int{0: 1, 1: 0}},
		{"not beyond five days", []int{1}, []int{7}, map[int]int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var entries []historyEntry
			for _, d := range tc.entries {
				var e historyEntry
				e.Asset, e.Amount, e.Date = "USD", decimal.NewFromInt(-5), day(d)
				entries = append(entries, e)
			}
			var rows []historyRow
			for i, d := range tc.rows {
				rows = append(rows, historyRow{id: fmt.Sprint(i), asset: "USD", amount: decimal.NewFromInt(-5), date: day(d)})
			}
			got := matchHistory(rows, entries)
			if len(got) != len(tc.want) {
				t.Errorf("%d pairs, want %d", len(got), len(tc.want))
			}
			for row, entry := range tc.want {
				if got[fmt.Sprint(row)] != &entries[entry] {
					t.Errorf("row %d is paired with %+v", row, got[fmt.Sprint(row)])
				}
			}
		})
	}
}

// An unrelated purchase of the same amount is a new entry, not one the ledger
// already has. A deleted one that swallowed it would lose the purchase.
func TestMatchHistory_Names(t *testing.T) {
	for _, tc := range []struct {
		name, entry, row string
		later            int // days from the entry to the row
		deleted, paired  bool
	}{
		{"the bank rewords it", "Cafe", "CAFE 001", 3, false, true},
		{"another purchase days later", "Coffee", "Pharmacy", 3, false, false},
		{"another name on the same day", "Coffee", "SQ *BEANS", 0, false, true},
		{"deleted, same name", "Coffee", "COFFEE", 0, true, true},
		{"deleted, same name days later", "Coffee", "COFFEE", 2, true, true},
		{"deleted, another name on the same day", "Coffee", "Pharmacy", 0, true, false},
		{"deleted, another name days later", "Coffee", "Pharmacy", 3, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			date := time.Date(2026, time.December, 4, 0, 0, 0, 0, time.UTC)
			entries := make([]historyEntry, 1)
			e := &entries[0]
			e.Asset, e.Amount, e.Date, e.Text, e.Deleted = "USD", decimal.NewFromInt(-5), date, tc.entry, tc.deleted
			row := historyRow{id: "1", asset: "USD", amount: e.Amount, date: date.AddDate(0, 0, tc.later), text: tc.row}
			if got := matchHistory([]historyRow{row}, entries)["1"] != nil; got != tc.paired {
				t.Errorf("paired: %v", got)
			}
		})
	}
}
