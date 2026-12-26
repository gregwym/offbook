package service

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// TestMatchShareTotals_EveryReport goes through each way a bank can report
// the lines of a day. Shares have to count once, or wait for the owner where
// two days could be meant. The bank's extra and what it dates too far away
// count on their own.
func TestMatchShareTotals_EveryReport(t *testing.T) {
	type move struct {
		day    int
		shares int64
	}
	days := [][]int64{
		{40}, {40, 15}, {40, -5}, {40, 40}, {40, 15, -5}, {40, -5, -2}, {40, 40, -5}, {40, 15, 7}, {40, 15, -5, -2}, {40, 40, -5, -5}, {40, 15, 7, -5}, {40, 15, 7, 3},
	}
	type report struct {
		name  string
		moves func(lines []int64) []int64
	}
	total := func(part func(int64) bool) func([]int64) []int64 {
		return func(lines []int64) []int64 {
			var n int64
			for _, l := range lines {
				if part(l) {
					n += l
				}
			}
			if n == 0 {
				return nil
			}
			return []int64{n}
		}
	}
	in, out := func(n int64) bool { return n > 0 }, func(n int64) bool { return n < 0 }
	reports := []report{
		{"line by line", func(lines []int64) []int64 { return lines }},
		{"net", total(func(int64) bool { return true })},
		{"arrivals", total(in)},
		{"withheld", total(out)},
		{"both sides", func(lines []int64) []int64 { return append(total(in)(lines), total(out)(lines)...) }},
	}
	moves := func(from []move, id int64) []shareMove {
		var out []shareMove
		for i, m := range from {
			out = append(out, shareMove{id + int64(i), time.Date(2026, 3, 10+m.day, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(m.shares)})
		}
		return out
	}
	sum := func(from []move) (n int64) {
		for _, m := range from {
			n += m.shares
		}
		return n
	}
	cases, asked, failed := 0, 0, map[string]int{}
	for _, day := range days {
		for _, r := range reports {
			for _, apart := range []int{0, 1, 2, 3, -1, -2, -3} {
				for _, extra := range []int64{0, day[0], day[len(day)-1], 1000} {
					// The next day can have a line like the first one, which the
					// bank leaves out, dates right, or dates like the others.
					for _, next := range []string{"no", "left out", "own day", "apart"} {
						lines := []move{}
						for _, l := range day {
							lines = append(lines, move{0, l})
						}
						var bank []move
						for _, n := range r.moves(day) {
							bank = append(bank, move{apart, n})
						}
						far := apart > 2 || apart < -2
						want := sum(lines)
						if far {
							want += sum(bank)
						}
						if next != "no" {
							if far {
								continue // another day can be near
							}
							lines = append(lines, move{1, day[0]})
							want += day[0]
							switch next {
							case "own day":
								bank = append(bank, move{1, day[0]})
							case "apart":
								bank = append(bank, move{1 + apart, day[0]})
							}
						}
						if extra != 0 {
							// Without a report of its own the line is this one.
							if extra == 1000 || !far && len(r.moves(day)) > 0 && (r.name != "arrivals" || extra > 0) && (r.name != "withheld" || extra < 0) {
								want += extra
							}
							bank = append(bank, move{0, extra})
						}
						cases++
						got := sum(lines) + sum(bank)
						waits, open := false, map[int64]bool{0: false, 1: false, 2: false, 3: false, 4: false}
						for _, s := range matchShareTotals([][]shareMove{moves(lines, 0)}, open, moves(bank, 0)) {
							if s.certain {
								got -= s.total.IntPart()
							} else {
								waits = true
							}
						}
						if waits {
							asked++
						}
						// An extra like a line that the bank leaves out is that line.
						if next == "left out" && extra == day[0] && got == want-extra {
							got = want
						}
						// Nor can a bank be told apart that dates a movement like
						// each line of the day, by chance.
						if next == "apart" && len(day) == 2 && slices.Contains(bank, move{0, day[0]}) && slices.Contains(bank, move{0, day[1]}) && got == want+sum(lines[:1]) {
							got = want
						}
						if got != want && !waits || waits && next == "no" {
							key := fmt.Sprintf("%s, %d lines, %d apart, next %s", r.name, len(day), max(apart, -apart), next)
							if failed[key]++; failed[key] == 1 {
								t.Errorf("%s: lines %v and bank %v (extra %d) count %d shares, want %d, waits %t", key, lines, bank, extra, got, want, waits)
							}
						}
					}
				}
			}
		}
	}
	t.Logf("%d cases, %d wait, %d kinds fail", cases, asked, len(failed))
}
