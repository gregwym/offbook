package service

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// tradeMoves reads "id:units@cash", all on one day unless it ends with /day.
func tradeMoves(t *testing.T, list string) (out []tradeMove) {
	t.Helper()
	for item := range strings.FieldsSeq(list) {
		day := 8
		if at, on, ok := strings.Cut(item, "/"); ok {
			item = at
			if _, err := fmt.Sscan(on, &day); err != nil {
				t.Fatal(err)
			}
		}
		id, rest, _ := strings.Cut(item, ":")
		units, cash, _ := strings.Cut(rest, "@")
		m := tradeMove{day: time.Date(2026, 5, day, 0, 0, 0, 0, time.UTC), units: decimal.RequireFromString(units), cash: decimal.RequireFromString(cash)}
		if _, err := fmt.Sscan(id, &m.id); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func TestMatchTradeTotals(t *testing.T) {
	for _, c := range []struct{ name, lines, entries, sure, open string }{
		{"one order in two parts", "1:10.75@-430", "11:7.25@-290 12:3.5@-140", "[1]=[11 12]", ""},
		{"in three parts", "1:7.25@-290", "11:4@-160 12:2.25@-90 13:1@-40", "[1]=[11 12 13]", ""},
		{"and the other way round", "1:7.25@-290 2:3.5@-140", "11:10.75@-430", "[1 2]=[11]", ""},
		{"parts that differ on both sides", "1:6@-60 2:4@-40", "11:7@-70 12:3@-30", "[1 2]=[11 12]", ""},
		{"cash rounded on every line", "1:3@-10", "11:1@-3.334 12:1@-3.334 13:1@-3.334", "[1]=[11 12 13]", ""},
		{"a fee asks", "1:10.75@-435", "11:7.25@-290 12:3.5@-140", "", "[1]=[11 12]"},
		{"next to a trade that only the file has", "1:10.75@-430 2:2@-80", "11:7.25@-290 12:3.5@-140", "[1]=[11 12]", ""},
		{"a selection that happens to fit is not a total", "1:5@-50", "11:2@-20 12:3@-30 13:4@-40", "", ""},
		{"another day", "1:10.75@-430/9", "11:7.25@-290 12:3.5@-140", "", ""},
		{"parts on two days", "1:10.75@-430", "11:7.25@-290 12:3.5@-140/9", "", ""},
		{"a sale is no part of a purchase", "1:10@-100", "11:12@-120 12:-2@20", "", ""},
		{"two equal lines and the parts of one", "1:3@-30 2:3@-30", "11:1@-10 12:2@-20", "[1]=[11 12]", ""},
		{"single trades are not a total", "1:3@-30", "11:3@-31", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			sure, open := matchTradeTotals(tradeMoves(t, c.lines), tradeMoves(t, c.entries))
			show := func(fits []tradeFit) string {
				var out []string
				for _, f := range fits {
					out = append(out, fmt.Sprintf("%v=%v", tradeIDs(f.lines), tradeIDs(f.entries)))
				}
				return strings.Join(out, " ")
			}
			if got := show(sure); got != c.sure {
				t.Errorf("sure %q, want %q", got, c.sure)
			}
			if got := show(open); got != c.open {
				t.Errorf("open %q, want %q", got, c.open)
			}
		})
	}
}

func TestPartTrades(t *testing.T) {
	for _, c := range []struct{ name, lines, entries, want string }{
		{"one part of an order", "1:10@-100", "11:4@-40", "[1]=[11]"},
		{"two parts, with the cash of the order rounded", "1:54@-1643.71", "11:5@-152.195 12:4@-121.756", "[1]=[11 12]"},
		{"of a sale", "1:-10@100", "11:-4@40", "[1]=[11]"},
		{"another price", "1:10@-100", "11:4@-41", ""},
		{"more than the order", "1:10@-100", "11:12@-120", ""},
		{"another day", "1:10@-100", "11:4@-40/9", ""},
		{"the other direction", "1:10@-100", "11:-4@40", ""},
		{"two lines, and nothing says which", "1:10@-100 2:20@-200", "11:4@-40", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := ""
			for _, f := range partTrades(tradeMoves(t, c.lines), tradeMoves(t, c.entries)) {
				got += fmt.Sprintf("%v=%v", tradeIDs(f.lines), tradeIDs(f.entries))
			}
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestSameCash(t *testing.T) {
	for _, c := range []struct {
		a, b string
		n    int
		want bool
	}{
		{"-45", "-45.00", 2, true},
		{"-45", "-45.0099", 2, true},
		{"-45", "-45.01", 2, false},
		{"-45", "-44.99", 2, false},
		{"-45", "-45.0149", 3, true},
		{"0.004", "-0.004", 2, false},
	} {
		if got := sameCash(decimal.RequireFromString(c.a), decimal.RequireFromString(c.b), c.n); got != c.want {
			t.Errorf("%s and %s of %d: %v", c.a, c.b, c.n, got)
		}
	}
}
