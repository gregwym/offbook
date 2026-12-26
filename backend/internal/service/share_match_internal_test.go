package service

import (
	"cmp"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// TestMatchShareTotals_EveryReport goes through each way a bank can report
// the lines of a day, with another movement and with lines on the next day
// that can be mistaken for the first ones. Shares have to count once, or wait
// for the owner. The expected shares come from what happened. When two of
// these stories leave the same records, either of their counts will do.
func TestMatchShareTotals_EveryReport(t *testing.T) {
	type move struct {
		day    int
		shares int64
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
	net := total(func(int64) bool { return true })
	in, out := total(func(n int64) bool { return n > 0 }), total(func(n int64) bool { return n < 0 })
	reports := []struct {
		name  string
		moves func(lines []int64) []int64
	}{
		{"line by line", func(lines []int64) []int64 { return lines }},
		{"net", net},
		{"arrivals", in},
		{"withheld", out},
		{"both sides", func(lines []int64) []int64 { return append(in(lines), out(lines)...) }},
	}
	sum := func(from []move) (n int64) {
		for _, m := range from {
			n += m.shares
		}
		return n
	}
	at := func(day int, shares []int64) (out []move) {
		for _, n := range shares {
			out = append(out, move{day, n})
		}
		return out
	}
	type records struct {
		lines, bank []move
		wants       map[int64]string // shares, and a story that has them
		clear       bool             // one day, and nothing else
	}
	known := map[string]*records{}
	var order []string
	tell := func(story string, lines, bank []move, want int64, clear bool) {
		bank = slices.Clone(bank)
		slices.SortFunc(bank, func(a, b move) int { return cmp.Or(a.day-b.day, cmp.Compare(a.shares, b.shares)) })
		key := fmt.Sprint(lines, bank)
		if known[key] == nil {
			known[key] = &records{lines, bank, map[int64]string{}, false}
			order = append(order, key)
		}
		known[key].clear = known[key].clear || clear
		if known[key].wants[want] == "" {
			known[key].wants[want] = story
		}
	}
	for _, day := range [][]int64{
		{40}, {40, 15}, {40, -5}, {40, 40}, {40, 15, -5}, {40, -5, -2}, {40, 40, -5}, {40, 15, 7}, {40, 15, -5, -2}, {40, 40, -5, -5}, {40, 15, 7, -5}, {40, 15, 7, 3},
	} {
		arrived := in(day)[0]
		laters := [][]int64{nil, {day[0]}, {net(day)[0]}, {arrived}, {arrived - 1, 1}, {arrived, -9}, {arrived - 1, 1, -9}}
		for _, r := range reports {
			for apart := -3; apart <= 3; apart++ {
				far := max(apart, -apart) > shareDayGap
				for l, later := range laters {
					for _, reported := range []string{"left out", "own day", "apart"} {
						if later == nil && reported != "left out" || later != nil && far || l > 1 && slices.ContainsFunc(laters[1:l], func(o []int64) bool { return slices.Equal(o, later) }) {
							continue
						}
						lines := slices.Concat(at(0, day), at(1, later))
						bank := at(apart, r.moves(day))
						want := sum(lines)
						if far {
							want += sum(bank)
						}
						switch reported {
						case "own day":
							bank = append(bank, at(1, r.moves(later))...)
						case "apart":
							bank = append(bank, at(1+apart, r.moves(later))...)
						}
						story := fmt.Sprintf("%s, %d lines, %d apart, next %d lines %s", r.name, len(day), max(apart, -apart), len(later), reported)
						tell(story, lines, bank, want, later == nil)
						for _, extra := range []move{{0, day[0]}, {0, day[len(day)-1]}, {0, 1000}, {-1, net(day)[0]}, {1, net(day)[0]}} {
							tell(story+", one more", lines, append(slices.Clone(bank), extra), want+extra.shares, false)
							// Shares that the bank leaves out, or dates too far
							// away, can be this movement.
							if extra.shares != 1000 && (far || reported == "left out" && later != nil || r.name == "arrivals" || r.name == "withheld") {
								tell(story+", one more", lines, append(slices.Clone(bank), extra), want, false)
							}
						}
					}
				}
			}
		}
	}

	asked, alike, byOrder, failed := 0, 0, 0, map[string]int{}
	for _, key := range order {
		r := known[key]
		moves := func(from []move) (out []shareMove) {
			for i, m := range from {
				out = append(out, shareMove{int64(i), time.Date(2026, 3, 10+m.day, 0, 0, 0, 0, time.UTC), decimal.NewFromInt(m.shares)})
			}
			return out
		}
		got, waits, open := sum(r.lines)+sum(r.bank), false, map[int64]bool{}
		for i := range r.lines {
			open[int64(i)] = false
		}
		found := matchShareTotals([][]shareMove{moves(r.lines)}, open, moves(r.bank))
		if s := oneOfTwo(found, moves(r.lines), moves(r.bank)); s != nil {
			if failed["two ways"]++; failed["two ways"] < 9 {
				t.Errorf("two ways: lines %v and bank %v: %s is certain, from line %d", r.lines, r.bank, s.total, s.lines[0].id)
			}
		}
		for _, s := range found {
			if s.certain {
				got -= s.total.IntPart()
			} else {
				waits = true
			}
		}
		switch {
		case waits && !r.clear:
			asked++
			continue
		case !waits && r.wants[got] != "":
			if len(r.wants) > 1 {
				alike++
			}
			continue
		}
		// By chance a movement has the shares and the date of another day's
		// lines, or two have the shares of parts of one day. The order of the
		// rule decides: the same day first, and the whole day before a part.
		chance := slices.ContainsFunc([]int{0, 1}, func(day int) bool {
			var same []int64
			for _, l := range r.lines {
				if l.day == day {
					same = append(same, l.shares)
				}
			}
			has := func(shares []int64, near int) bool {
				return slices.ContainsFunc(r.bank, func(m move) bool {
					return slices.Contains(shares, m.shares) && max(m.day-day, day-m.day) <= near
				})
			}
			parts := slices.Concat(in(same), out(same))
			return has(slices.Concat(same, net(same), parts), 0) || has(net(same), shareDayGap) && !slices.Equal(parts, net(same)) && has(parts, shareDayGap)
		})
		if chance {
			byOrder++
			continue
		}
		for want, story := range r.wants {
			if failed[story]++; failed[story] == 1 {
				t.Errorf("%s: lines %v and bank %v count %d shares, want %d, waits %t", story, r.lines, r.bank, got, want, waits)
			}
		}
	}
	// A change of the order shows here.
	if byOrder != 1593 {
		t.Errorf("the order of the rule decides %d records, want 1593", byOrder)
	}
	t.Logf("%d different records, %d wait, %d fit two stories, %d by order, %d kinds fail", len(order), asked, alike, byOrder, len(failed))
}

// oneOfTwo finds a match of another day that was not the only one. A match
// follows when its lines fit no other movement and its movement no other lines
// that are still open. That can close lines and movements of the next one.
func oneOfTwo(found []shareTotal, lines, bank []shareMove) *shareTotal {
	closed, used := map[int64]bool{}, map[int64]bool{}
	settle := func(t shareTotal) {
		addMoves(closed, t.lines)
		addMoves(used, t.bank)
	}
	var left []shareTotal
	for _, t := range found {
		if t.certain && t.bank[0].day.Equal(t.day) {
			settle(t)
		} else if t.certain {
			left = append(left, t)
		}
	}
	only := func(t shareTotal) bool {
		m := t.bank[0]
		for _, o := range otherMoves(bank, used) {
			if o.amount.Equal(t.total) && !o.day.Equal(m.day) && daysBetween(o.day, t.day) <= shareDayGap {
				return false
			}
		}
		for apart := -shareDayGap; apart <= shareDayGap; apart++ {
			day := m.day.AddDate(0, 0, apart)
			if day.Equal(t.day) {
				continue
			}
			all := slices.DeleteFunc(slices.Clone(lines), func(l shareMove) bool { return !l.day.Equal(day) })
			parts := append([]func(decimal.Decimal) bool{}, shareParts...)
			for _, l := range all {
				parts = append(parts, l.amount.Equal)
			}
			for i, part := range parts {
				set := slices.DeleteFunc(slices.Clone(all), func(l shareMove) bool { return !part(l.amount) })
				if i >= len(shareParts) {
					set = set[:1]
				}
				var sum decimal.Decimal
				for _, l := range set {
					sum = sum.Add(l.amount)
				}
				if sum.Equal(m.amount) && len(otherMoves(set, closed)) > 0 {
					return false
				}
			}
		}
		return true
	}
	for len(left) > 0 {
		i := slices.IndexFunc(left, only)
		if i < 0 {
			return &left[0]
		}
		settle(left[i])
		left = slices.Delete(left, i, i+1)
	}
	return nil
}
