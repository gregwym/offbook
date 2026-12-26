package service

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// told is shares as one source gives them, some days after the first release.
type told struct {
	day    int
	shares int64
}

func toldSum(from []told) (n int64) {
	for _, m := range from {
		n += m.shares
	}
	return n
}

// toldParts is how a bank can report the lines of a day.
var toldParts = map[string]func(in, out []int64) [][]int64{
	"line by line": func(in, out []int64) (parts [][]int64) {
		for _, n := range slices.Concat(in, out) {
			parts = append(parts, []int64{n})
		}
		return parts
	},
	"net":           func(in, out []int64) [][]int64 { return [][]int64{slices.Concat(in, out)} },
	"arrivals only": func(in, _ []int64) [][]int64 { return [][]int64{in} },
	"both sides":    func(in, out []int64) [][]int64 { return [][]int64{in, out} },
	"nothing":       func(_, _ []int64) [][]int64 { return nil },
}

func reported(way string, day int, lines []int64) (out []told) {
	var in, left []int64
	for _, n := range lines {
		if n > 0 {
			in = append(in, n)
		} else {
			left = append(left, n)
		}
	}
	for _, part := range toldParts[way](in, left) {
		var n int64
		for _, s := range part {
			n += s
		}
		if n != 0 {
			out = append(out, told{day, n})
		}
	}
	return out
}

// likely lists the shares of everything that could have happened and leaves
// these records: each movement of the bank is another event, or is a day, a
// side of it or a line that nothing else is about. Coincidences are movements
// that only look like a line or a total, and days that the bank left out. More
// than one of them counts only if fewer cannot explain the records.
func likely(lines, bank []told) map[int64]bool {
	type reading struct {
		told
		lines int
	}
	var readings []reading
	days := map[int]int{} // the lines that arrived
	for i, l := range lines {
		readings = append(readings, reading{l, 1 << i})
		if l.shares > 0 {
			days[l.day] |= 1 << i
		}
	}
	for day := range days {
		for _, part := range []func(int64) bool{func(int64) bool { return true }, func(n int64) bool { return n > 0 }, func(n int64) bool { return n < 0 }} {
			r := reading{told: told{day: day}}
			for i, l := range lines {
				if l.day == day && part(l.shares) {
					r.shares += l.shares
					r.lines |= 1 << i
				}
			}
			readings = append(readings, r)
		}
	}
	found := map[int64]int{}
	var place func(at, taken int, shares int64, chance int)
	place = func(at, taken int, shares int64, chance int) {
		if at == len(bank) {
			for _, arrived := range days {
				if arrived&^taken != 0 {
					chance++
				}
			}
			if old, ok := found[shares]; !ok || chance < old {
				found[shares] = chance
			}
			return
		}
		m, alike := bank[at], 0
		for _, r := range readings {
			if r.shares == m.shares && max(r.day-m.day, m.day-r.day) <= 2 {
				alike = 1
				if r.lines&taken == 0 {
					place(at+1, taken|r.lines, shares, chance)
				}
			}
		}
		place(at+1, taken, shares+m.shares, chance+alike)
	}
	place(0, 0, toldSum(lines), 0)
	least := 1 << 10
	for _, n := range found {
		least = min(least, n)
	}
	out := map[int64]bool{}
	for shares, n := range found {
		out[shares] = n <= max(1, least)
	}
	return out
}

// paired is the known limit of the rule that lines and movements of the same
// day pair first (ADR 0057): a day whose lines all pair is settled, even if
// one more movement looks like it. That one can be a day near it with the
// same shares, when the bank dates both late or early.
func paired(lines, bank []told) bool {
	return slices.ContainsFunc(lines, func(l told) bool {
		var day []told
		left := slices.Clone(bank)
		for _, o := range lines {
			if o.day == l.day {
				i := slices.Index(left, o)
				if i < 0 {
					return false
				}
				day, left = append(day, o), slices.Delete(left, i, i+1)
			}
		}
		return slices.ContainsFunc(left, func(m told) bool { return likely(day, []told{m})[toldSum(day)] })
	})
}

// TestMatchShareTotals_EveryReport makes up what happened on one day, or on
// two near each other, and lets the bank report it in every way, on other
// dates and with one more movement that can look like something else. When
// nobody is asked, the shares have to be those of something likely that leaves
// the same records. One release day that the bank reports in an everyday way is
// never a question.
func TestMatchShareTotals_EveryReport(t *testing.T) {
	t.Parallel()
	type records struct {
		lines, bank []told
		everyday    int64 // the shares, if this is an everyday record
	}
	known := map[string]*records{}
	tell := func(lines, bank []told, shares int64, everyday bool) {
		bank = slices.Clone(bank)
		slices.SortFunc(bank, func(a, b told) int { return cmp.Or(a.day-b.day, cmp.Compare(a.shares, b.shares)) })
		key := fmt.Sprint(lines, bank)
		r := known[key]
		if r == nil {
			r = &records{lines: lines, bank: bank}
			known[key] = r
		}
		if everyday {
			r.everyday = shares
		}
	}
	at := func(day int, shares []int64) (out []told) {
		for _, n := range shares {
			out = append(out, told{day, n})
		}
		return out
	}
	for _, day := range [][]int64{{40}, {40, 15}, {40, -5}, {40, 40}, {40, 15, -5}, {40, 15, 7}, {40, 40, -5}} {
		whole, arrived := toldSum(at(0, day)), reported("arrivals only", 0, day)[0].shares
		for _, later := range [][]int64{nil, {day[0]}, {whole}, {arrived}, {arrived - 1, 1}} {
			for gap := 1; gap <= 3 && (later != nil || gap == 1); gap++ {
				lines := slices.Concat(at(0, day), at(gap, later))
				for way := range toldParts {
					for first := -3; first <= 3; first++ {
						for second := -1; second <= 2; second++ {
							bank := reported(way, first, day)
							want := toldSum(lines)
							// Three days apart is another event for everyone.
							if first == -3 || first == 3 {
								want += toldSum(bank)
							}
							if later != nil {
								bank = append(bank, reported(way, gap+second, later)...)
							} else if second != 0 {
								continue
							}
							usual := later == nil && way != "nothing" && max(first, -first) < 3 && (first == 0 || way != "line by line")
							tell(lines, bank, want, usual)
							for _, more := range []told{{0, day[0]}, {1, day[len(day)-1]}, {0, whole}, {2, whole}, {2, arrived}, {1, 1000}} {
								tell(lines, append(slices.Clone(bank), more), want+more.shares, false)
							}
						}
					}
				}
			}
		}
	}
	moves := func(from []told) (out []shareMove) {
		for i, m := range from {
			out = append(out, shareMove{int64(i), time.Date(2026, 3, 10+m.day, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(m.shares)})
		}
		return out
	}
	var asks, everyday int
	var wrong, limit []string
	for _, r := range known {
		statement, bank := [][]shareMove{moves(r.lines)}, moves(r.bank)
		sure, open := matchShareTotals(statement, nil, bank)
		got := toldSum(r.lines) + toldSum(r.bank)
		lines, claimed := map[int64]bool{}, map[int64]bool{}
		for _, f := range sure {
			got -= f.bank.amount.IntPart()
			addMoves(lines, f.lines)
			claimed[f.bank.id] = true
		}
		// Whoever books them pairs the rest of a day line by line.
		for _, m := range pairMoves(map[int64]bool{}, otherMoves(statement[0], lines), otherMoves(bank, claimed)) {
			got -= bank[m].amount.IntPart()
		}
		if r.everyday != 0 {
			everyday++
			if len(open) > 0 || got != r.everyday {
				t.Errorf("lines %v bank %v: %d shares, %d open, want %d and no question", r.lines, r.bank, got, len(open), r.everyday)
			}
		}
		switch {
		case len(open) > 0:
			asks++
		case !likely(r.lines, r.bank)[got]:
			say := fmt.Sprintf("lines %v bank %v: %d shares, likely %v", r.lines, r.bank, got, likely(r.lines, r.bank))
			if paired(r.lines, r.bank) {
				limit = append(limit, say)
			} else {
				wrong = append(wrong, say)
			}
		}
	}
	for _, all := range [][]string{wrong, limit} {
		slices.SortFunc(all, func(a, b string) int { return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b)) })
	}
	t.Logf("%d records, %d everyday, %d ask, %d with the known limit, such as\n%s", len(known), everyday, asks, len(limit), strings.Join(limit[:min(3, len(limit))], "\n"))
	for _, say := range wrong[:min(20, len(wrong))] {
		t.Error(say)
	}
}
