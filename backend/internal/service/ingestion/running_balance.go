package ingestion

import (
	"slices"
	"time"

	"github.com/shopspring/decimal"
)

// An export can show the balance after each line. Its last balance settles the
// account like the closing balance of a statement.

// runningBalance is one way to read a balance column.
type runningBalance struct {
	column   int
	closing  decimal.Decimal
	at       time.Time
	linked   int // lines whose balance follows from another line
	links    int // lines that could have been linked
	byDate   bool
	unsigned bool // nothing in the file proves the sign
}

func (b *runningBalance) better(than *runningBalance) bool {
	if b.linked != than.linked {
		return b.linked > than.linked
	}
	return b.byDate && !than.byDate
}

// readRunningBalance finds the closing balance of an export. named is the
// balance column, or -1 to find one among the columns in free by its numbers.
func readRunningBalance(rows []ParsedRow, named int, free []int) *runningBalance {
	var lines []ParsedRow
	currency := ""
	for _, r := range rows {
		if !r.Valid() {
			continue
		}
		// Units, stated balances and mixed currencies have no single balance.
		if r.Symbol != "" || r.Cash != nil || r.Report() || currency != "" && r.Currency != currency {
			return nil
		}
		currency = r.Currency
		lines = append(lines, r)
	}
	if len(lines) == 0 {
		return nil
	}
	if named >= 0 {
		// Gaps in the export break some links. Most of them still have to hold.
		if b := readBalanceColumn(lines, named); b != nil && b.linked*2 >= b.links {
			return b
		}
		return nil
	}
	for _, column := range free {
		if b := readBalanceColumn(lines, column); b != nil && b.links >= 2 && b.linked == b.links {
			return b
		}
	}
	return nil
}

// readBalanceColumn tries both directions of the file and both signs. Each
// line leads from the balance before it to the balance after it, so the
// closing balance is the one that no other line continues from.
func readBalanceColumn(lines []ParsedRow, column int) *runningBalance {
	var best *runningBalance
	first, last := lines[0].Date, lines[len(lines)-1].Date
	for _, sign := range []int64{1, -1} {
		for _, newestFirst := range []bool{false, true} {
			b := followBalance(lines, column, decimal.NewFromInt(sign), newestFirst)
			if b == nil {
				return nil
			}
			b.byDate = !last.Before(first)
			if newestFirst {
				b.byDate = !first.Before(last)
			}
			switch {
			case best == nil || b.better(best):
				best = b
			case sign < 0 && !best.better(b):
				best.unsigned = true
			}
		}
	}
	return best
}

func followBalance(lines []ParsedRow, column int, sign decimal.Decimal, newestFirst bool) *runningBalance {
	type step struct {
		from, to decimal.Decimal
		day      time.Time
	}
	var steps []step
	ends := map[string][]time.Time{}
	moved := decimal.Zero // since the last line that shows a balance
	latest := time.Time{}
	for i := range lines {
		line := lines[i]
		if newestFirst {
			line = lines[len(lines)-1-i]
		}
		if line.Date.After(latest) {
			latest = line.Date
		}
		moved = moved.Add(line.Amount)
		shown := field(line.Raw, column)
		if shown == "" {
			continue
		}
		balance, err := parseAmount(shown)
		if err != nil {
			return nil
		}
		balance = balance.Mul(sign)
		steps = append(steps, step{from: balance.Sub(moved), to: balance, day: line.Date})
		ends[balance.String()] = append(ends[balance.String()], line.Date)
		moved = decimal.Zero
	}
	if len(steps) == 0 {
		return nil
	}
	b := &runningBalance{column: column, links: len(steps) - 1}
	for _, s := range steps {
		// A line continues from one of its own day or before.
		days := ends[s.from.String()]
		if i := slices.IndexFunc(days, func(day time.Time) bool { return !day.After(s.day) }); i >= 0 {
			ends[s.from.String()] = slices.Delete(days, i, i+1)
			b.linked++
		}
	}
	// A file that ends where it began links every line.
	b.linked = min(b.linked, b.links)
	closing := steps[len(steps)-1]
	for _, s := range steps {
		if s.day.After(closing.day) {
			closing = s
		}
	}
	for _, s := range steps {
		if s.day.Equal(closing.day) && slices.ContainsFunc(ends[s.to.String()], s.day.Equal) {
			closing = s
		}
	}
	b.closing, b.at = closing.to.Add(moved), latest
	return b
}

// inferColumns names the columns of a file without a heading when its numbers
// prove which one is the amount and which one the balance. Otherwise the owner
// names them.
func inferColumns(header []string, records []csvRecord, requested ColumnMapping) ColumnMapping {
	date, text, longest := -1, -1, 0
	var numbers []int
	for i := range header {
		filled, dates, amounts, length := 0, 0, 0, 0
		for _, r := range records {
			value := field(r.fields, i)
			if value == "" {
				continue
			}
			filled++
			length += len(value)
			if _, err := parseDate(value); err == nil {
				dates++
			} else if _, err := parseAmount(value); err == nil {
				amounts++
			}
		}
		switch {
		case filled == 0:
		case dates == filled:
			if date < 0 {
				date = i
			}
		case amounts == filled:
			numbers = append(numbers, i)
		case length > longest:
			text, longest = i, length
		}
	}
	if date < 0 || text < 0 {
		return requested
	}
	found := requested
	for _, amount := range numbers {
		var lines []ParsedRow
		for _, r := range records {
			if row := parseRecord(r.line, r.fields, fieldIndex{date: date, amount: amount, description: text}, false); row.Valid() {
				row.Raw = r.fields
				lines = append(lines, row)
			}
		}
		b := readRunningBalance(lines, -1, slices.DeleteFunc(slices.Clone(numbers), func(i int) bool { return i == amount }))
		if b == nil {
			continue
		}
		if found.Date != "" {
			return requested // two readings
		}
		found.Date, found.Description, found.Amount, found.Balance = header[date], header[text], header[amount], header[b.column]
	}
	return found
}
