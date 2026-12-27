package ai

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

const monthNames = `(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sept?(?:ember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\.?`

// namedDateRE finds a day with the name of its month: 5 March 2026 or Mar 5, 2026.
var namedDateRE = regexp.MustCompile(`(?i)\b(?:(\d{1,2})[-\s]+` + monthNames + `|` + monthNames + `\s+(\d{1,2}))(?:(?:,\s*|[-\s]+)((?:19|20)\d{2}))?\b`)

type printedLine struct {
	text    string
	label   string // its words, without a day
	days    []time.Time
	figures []lineAmount
	used    []bool // figures that already are the source of a row
}

// sourceText is the readable text of a file, by page.
type sourceText [][]printedLine

func readSourceText(pdf *ingestion.PDFAnalysis) sourceText {
	if pdf == nil {
		return nil
	}
	out := make(sourceText, len(pdf.Pages))
	for i, page := range pdf.Pages {
		for _, text := range pageSourceLines(page) {
			line := printedLine{text: strings.ToLower(text), days: printedDays(text)}
			rest := namedDateRE.ReplaceAllString(maskDates(text), " ")
			line.figures = extractLineAmounts(rest)
			line.used = make([]bool, len(line.figures))
			line.label = strings.Join(strings.FieldsFunc(rest, func(r rune) bool { return !unicode.IsLetter(r) }), " ")
			out[i] = append(out[i], line)
		}
	}
	return out
}

// printedDays are the days on a line. One without a year has the year 0.
func printedDays(line string) []time.Time {
	var out []time.Time
	add := func(year, month, day string) {
		y, _ := strconv.Atoi(year)
		m, _ := strconv.Atoi(month)
		d, _ := strconv.Atoi(day)
		if len(year) == 2 {
			y += 2000
		}
		if m > 12 {
			m, d = d, m // 15/03 can only be the day first
		}
		out = append(out, time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC))
	}
	for _, m := range dateTokenRE.FindAllStringSubmatch(line, -1) {
		if m[1] != "" {
			add(m[1], m[2], m[3])
		} else {
			add(m[6], m[4], m[5])
		}
	}
	for _, m := range namedDateRE.FindAllStringSubmatch(line, -1) {
		if month, err := time.Parse("Jan", (m[2] + m[3])[:3]); err == nil {
			add(m[5], strconv.Itoa(int(month.Month())), m[1]+m[4])
		}
	}
	return out
}

// within reports whether a line has a day at most some days from the wanted one.
func (l printedLine) within(days int, day time.Time) bool {
	return slices.ContainsFunc(l.days, func(d time.Time) bool {
		if d.Year() == 0 {
			d = d.AddDate(day.Year(), 0, 0)
		}
		return d.Sub(day).Abs() <= time.Duration(days)*24*time.Hour
	})
}

// figure finds a printed figure that can be the wanted one. A printed sign has
// to agree.
func (l printedLine) figure(want decimal.Decimal, unused bool) int {
	for i, f := range l.figures {
		if strong, weak, _ := amountAgainstRow(f, want); (strong || weak) && (!unused || !l.used[i]) {
			return i
		}
	}
	return -1
}

// around is what is printed with line i. A line with a day stands for itself,
// with the text that continues it. A line without one belongs to the block above
// it. Above its first day, that block ends where a label comes again.
func around(lines []printedLine, i int) []printedLine {
	from, to := i, i+1
	if len(lines[i].days) > 0 {
		for to < len(lines) && len(lines[to].days) == 0 {
			to++
		}
		return lines[from:to]
	}
	dated := map[string]bool{}
	for ; from > 0; from-- {
		above := lines[from-1]
		if len(dated) > 0 && above.label == lines[i].label || dated[above.label] {
			break
		}
		if len(above.days) > 0 {
			dated[above.label] = true
		}
	}
	return lines[from:to]
}

// find looks for a figure whose surroundings pass a test, on the page of the row
// first and then in the rest of the file.
func (s sourceText) find(r *ingestion.ParsedRow, want decimal.Decimal, unused bool, test func(near []printedLine, own bool) bool) (*printedLine, int) {
	pages := []int{r.Page - 1}
	for p := range s {
		if p != r.Page-1 {
			pages = append(pages, p)
		}
	}
	for n, p := range pages {
		for i := range s[p] {
			if at := s[p][i].figure(want, unused); at >= 0 && test(around(s[p], i), n == 0) {
				return &s[p][i], at
			}
		}
	}
	return nil, -1
}

// printsCash reports whether the file prints the amount of a cash row with its
// day. On the page of the row, something of its description has to stand there
// too. One printed amount is the source of one row.
func (s sourceText) printsCash(r *ingestion.ParsedRow) bool {
	words := descriptionTokens(r.Description, r.MemoLines)
	line, at := s.find(r, r.Amount, true, func(near []printedLine, own bool) bool {
		return withDay(near, r.Date, 0) && (!own || len(words) == 0 || slices.ContainsFunc(near, func(l printedLine) bool {
			return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(l.text, w) })
		}))
	})
	if line != nil {
		line.used[at] = true
	}
	return line != nil
}

// use marks the amount of a row on a line of its own page as its source.
func (s sourceText) use(r *ingestion.ParsedRow, line int) {
	if l := s[r.Page-1][line]; l.figure(r.Amount, true) >= 0 {
		l.used[l.figure(r.Amount, true)] = true
	}
}

// printsUnits reports whether the file prints the units of a row with its day.
// The money of a trade can stand with that day, or with the units on the day it
// was settled. When it is printed nowhere, it is what a gross amount left after fees.
func (s sourceText) printsUnits(r *ingestion.ParsedRow) bool {
	day := func(near []printedLine, _ bool) bool { return withDay(near, r.Date, 0) }
	found := func(want decimal.Decimal, test func([]printedLine, bool) bool) bool {
		line, _ := s.find(r, want, false, test)
		return line != nil
	}
	if r.Cash != nil && !r.Cash.IsZero() {
		if found(*r.Cash, day) {
			return true
		}
		units := func(near []printedLine, _ bool) bool {
			return withDay(near, r.Date, 7) && slices.ContainsFunc(near, func(l printedLine) bool { return l.figure(r.Amount, false) >= 0 })
		}
		if found(*r.Cash, func([]printedLine, bool) bool { return true }) && !found(*r.Cash, units) {
			return false
		}
	}
	return found(r.Amount, day)
}

func withDay(near []printedLine, day time.Time, within int) bool {
	return slices.ContainsFunc(near, func(l printedLine) bool { return l.within(within, day) })
}
