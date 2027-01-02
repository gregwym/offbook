package ingestion

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"golang.org/x/text/currency"
)

// A CSV does not say which character separates its cells, which one is the
// decimal mark or how its dates run. The whole file does: one choice fits all
// of its lines. Nothing here knows an institution or a heading.

// tableReader hands out the lines of a CSV with a decimal point in each number.
type tableReader struct {
	records []csvRecord
	next    int
}

func newTableReader(data []byte) *tableReader {
	data = bytes.TrimPrefix(data, []byte("\uFEFF"))
	var records []csvRecord
	var separator rune
	most, width := -1, 0
	for _, c := range []rune{',', ';', '\t'} {
		read := splitLines(data, c)
		if n, w := evenLines(read); n > most || n == most && w > width {
			records, separator, most, width = read, c, n, w
		}
	}
	if decimalComma(records, separator) {
		for _, r := range records {
			for i, cell := range r.fields {
				r.fields[i] = pointDecimal(cell)
			}
		}
	}
	return &tableReader{records: records}
}

// Read returns the next line, as csv.Reader does.
func (t *tableReader) Read() ([]string, error) {
	if t.next == len(t.records) {
		return nil, io.EOF
	}
	t.next++
	r := t.records[t.next-1]
	return r.fields, r.err
}

// Line is the line number of what Read returned last.
func (t *tableReader) Line() int { return t.records[t.next-1].line }

func splitLines(data []byte, separator rune) []csvRecord {
	cr := csv.NewReader(bytes.NewReader(data))
	cr.Comma = separator
	cr.FieldsPerRecord = -1 // tolerate ragged rows; we validate per-row
	cr.TrimLeadingSpace = true
	var out []csvRecord
	for {
		fields, err := cr.Read()
		var malformed *csv.ParseError
		switch {
		case err == nil:
			line, _ := cr.FieldPos(0)
			out = append(out, csvRecord{line: line, fields: fields})
		case errors.As(err, &malformed):
			out = append(out, csvRecord{line: malformed.StartLine, err: err})
		default:
			return out
		}
	}
}

// evenLines counts the lines that have the most common number of cells. The
// right separator cuts a table evenly, and another one only cuts some text.
func evenLines(records []csvRecord) (lines, width int) {
	count := map[int]int{}
	for _, r := range records {
		if n := len(r.fields); n > 1 {
			count[n]++
			if count[n] > lines || count[n] == lines && n > width {
				lines, width = count[n], n
			}
		}
	}
	return lines, width
}

var (
	numberCell   = regexp.MustCompile(`^([-+(]{0,2}(?:[A-Z]{3}|[$€£])? ?[-+]?)(\d[\d.,]*)( ?(?:[A-Z]{3}|[$€£])?\)?)$`)
	commaNumber  = regexp.MustCompile(`^(\d+|\d{1,3}(\.\d{3})+),\d+$`)
	pointNumber  = regexp.MustCompile(`^(\d+|\d{1,3}(,\d{3})+)\.\d+$`)
	thousandMark = regexp.MustCompile(`^[1-9]\d{0,2}[.,]\d{3}$`)
	pointGroups  = regexp.MustCompile(`^[1-9]\d{0,2}(\.\d{3})+$`)
)

// decimalComma reports whether the numbers of a file have a decimal comma. Some
// of them must read in no other way and none may need a decimal point. "1,234"
// alone reads both ways: it has a decimal comma only between semicolons, which are
// there because the comma was taken.
func decimalComma(records []csvRecord, separator rune) bool {
	comma, either := false, false
	for _, r := range records {
		for _, cell := range r.fields {
			m := numberCell.FindStringSubmatch(strings.TrimSpace(cell))
			switch {
			case m == nil:
			case thousandMark.MatchString(m[2]):
				either = either || strings.Contains(m[2], ",")
			case pointNumber.MatchString(m[2]):
				return false
			case commaNumber.MatchString(m[2]):
				comma = true
			}
		}
	}
	return comma || either && separator == ';'
}

// pointDecimal writes a number with a decimal comma the way the parser reads it.
func pointDecimal(cell string) string {
	m := numberCell.FindStringSubmatch(strings.TrimSpace(cell))
	if m == nil || !commaNumber.MatchString(m[2]) && !pointGroups.MatchString(m[2]) {
		return cell
	}
	return m[1] + strings.ReplaceAll(strings.ReplaceAll(m[2], ".", ""), ",", ".") + m[3]
}

// currencyCode is the ISO code that a cell consists of, in any case.
func currencyCode(s string) string {
	code := strings.ToUpper(strings.TrimSpace(s))
	if unit, err := currency.ParseISO(code); err != nil || unit.String() != code {
		return ""
	}
	return code
}

// cutCurrency takes the ISO code off an amount such as "USD 12.50".
func cutCurrency(s string) (code, amount string) {
	s = strings.TrimSpace(s)
	if len(s) < 4 || !strings.ContainsAny(s, "0123456789") {
		return "", s
	}
	for _, cut := range [][2]string{{s[:3], s[3:]}, {s[len(s)-3:], s[:len(s)-3]}} {
		if unit, err := currency.ParseISO(cut[0]); err == nil && unit.String() == cut[0] {
			return cut[0], strings.TrimSpace(cut[1])
		}
	}
	return "", s
}

// clockTime is a time of day after a date. It does not change the day.
var clockTime = regexp.MustCompile(`(?:T|\s+)\d{1,2}:\d{2}(?::\d{2}(?:[.,]\d+)?)?\s*(?:[AaPp][Mm])?\s*(?:Z|[+-]\d{2}:?\d{2}|[A-Z]{2,4})?$`)

// joinsDates is a word or a mark between two dates, such as "as of" or "-". A
// number there, or an address, says something else.
var joinsDates = regexp.MustCompile(`^(?:\pL+|[^\pL\d@]+)$`)

// readDay reads a date with one of the layouts. A cell can also print a time of
// day, or a second date for when the entry counts. The first date is the one
// that the file lists the line by. Any other text next to a date is refused.
func readDay(s string, layouts []string) (time.Time, bool) {
	parse := func(s string) (time.Time, bool) {
		for _, layout := range layouts {
			if t, err := time.Parse(layout, s); err == nil {
				return t, true
			}
		}
		return time.Time{}, false
	}
	s = strings.TrimSpace(s)
	if t, ok := parse(s); ok {
		return t, true
	}
	if at := clockTime.FindStringIndex(s); at != nil {
		return parse(s[:at[0]])
	}
	words := strings.Fields(s)
	for i := 1; i < len(words) && len(words) <= 8; i++ {
		day, ok := parse(strings.Join(words[:i], " "))
		if !ok {
			continue
		}
		for j := i; j < len(words) && j <= i+2; j++ {
			if _, ok := parse(strings.Join(words[j:], " ")); ok {
				return day, true
			}
			if !joinsDates.MatchString(words[j]) {
				break
			}
		}
	}
	return time.Time{}, false
}

// dateOrder names the order of the dates if the usual one does not read them
// all. One file writes its dates in one way, so 24-08-2026 on one line says that
// 09-08-2026 on another is in August.
func dateOrder(records []csvRecord, date int) string {
	var cells []string
	for _, r := range records {
		if cell := field(r.fields, date); looksLikeDateValue(cell) {
			cells = append(cells, cell)
		}
	}
	reads := func(format string) bool {
		return !slices.ContainsFunc(cells, func(cell string) bool { _, err := parseDateLayout(cell, format); return err != nil })
	}
	if reads("") {
		return ""
	}
	found := ""
	for format := range dateFormatLayouts {
		if reads(format) {
			if found != "" {
				return ""
			}
			found = format
		}
	}
	return found
}

// cent is the finest money that most files print.
var cent = decimal.New(1, -2)

var digitGroups = regexp.MustCompile(`\d+`)

// contracts are the lines that trade an option or another contract on the
// security whose symbol they print. For a security, units times the price is the
// money, or differs from the money by the fee printed on the same line. A
// contract is for 100 units and priced per unit, so its money is 100 times that,
// and its text prints an expiry date and a strike price. The price is the column
// that fits the money on most lines, whatever its heading. A line whose money any
// column explains without the 100 trades the security. The second result is the
// lines whose units times that price are their money, within the printed fee.
func (f fieldIndex) contracts(records []csvRecord, width int) (contracts, atPrice map[int]bool) {
	atPrice = map[int]bool{}
	if f.units < 0 {
		return nil, atPrice
	}
	size := func(cell string) decimal.Decimal { return number(cell).Abs() }
	text := func(r csvRecord) string { return field(r.fields, f.symbol) + "\n" + field(r.fields, f.description) }
	within := func(v decimal.Decimal, low, high float64) bool {
		return v.GreaterThan(decimal.NewFromFloat(low)) && v.LessThan(decimal.NewFromFloat(high))
	}
	// The subtotal and the fee are each rounded to cents, so their sum can
	// differ from the money by two cents.
	slack := cent.Mul(decimal.NewFromInt(2))
	// explains reports whether the printed fee accounts for the gap between the
	// value of the units and the money of the line. The fee has to be smaller
	// than that value: money that only matches the fee itself is no value.
	explains := func(cost, cash, fee decimal.Decimal) bool {
		if !cost.GreaterThan(fee) {
			return false
		}
		return cash.Sub(cost).Abs().Sub(fee).Abs().LessThanOrEqual(slack)
	}
	out, names, plain := map[int]bool{}, map[string]bool{}, map[int]bool{}
	var found []csvRecord
	for column := range width {
		if f.uses(column) {
			continue
		}
		// A column whose number explains the gap on most lines where it has a
		// value can be the fee of the file. A balance that happens to match on
		// one line cannot.
		var fees []int
		for feeCol := range width {
			if feeCol == column || f.uses(feeCol) {
				continue
			}
			holds, valued := 0, 0
			for _, r := range records {
				fee, err := parseAmount(field(r.fields, feeCol))
				if err != nil {
					continue
				}
				cost, cash := size(field(r.fields, f.units)).Mul(size(field(r.fields, column))), size(f.cash(r.fields))
				if cost.IsZero() || cash.IsZero() {
					continue
				}
				valued++
				if explains(cost, cash, fee.Abs()) {
					holds++
				}
			}
			if holds > 0 && holds*2 > valued {
				fees = append(fees, feeCol)
			}
		}
		other := 0
		var fits, priced []csvRecord
		for _, r := range records {
			cost, cash := size(field(r.fields, f.units)).Mul(size(field(r.fields, column))), size(f.cash(r.fields))
			if cost.IsZero() || cash.IsZero() {
				continue
			}
			switch times := cash.Div(cost); {
			case within(times, 0.8, 1.25), cash.Sub(cost).Abs().LessThan(cent): // or the money is too small to say
				plain[r.line] = true
				fits = append(fits, r)
			case within(times, 80, 125) && len(digitGroups.FindAllString(text(r), 2)) == 2:
				priced = append(priced, r)
			default:
				explained := false
				for _, feeCol := range fees {
					if fee, err := parseAmount(field(r.fields, feeCol)); err == nil && explains(cost, cash, fee.Abs()) {
						explained = true
						break
					}
				}
				if explained {
					plain[r.line] = true
					fits = append(fits, r)
				} else {
					other++
				}
			}
		}
		if len(fits)+len(priced) > other {
			found = append(found, priced...)
			for _, r := range fits {
				atPrice[r.line] = true
			}
		}
	}
	for _, r := range found {
		if !plain[r.line] {
			out[r.line], names[text(r)] = true, true
		}
	}
	for _, r := range records { // an assignment or an expiry has no price
		if names[text(r)] && size(f.cash(r.fields)).IsZero() {
			out[r.line] = true
		}
	}
	return out, atPrice
}
