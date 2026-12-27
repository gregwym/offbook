package ai

import (
	"fmt"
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

// on reports whether a line has the wanted day.
func (l printedLine) on(day time.Time) bool {
	return slices.ContainsFunc(l.days, func(d time.Time) bool {
		return d.Month() == day.Month() && d.Day() == day.Day() && (d.Year() == 0 || d.Year() == day.Year())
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
// with the text that continues it. A line without one belongs to the day above
// it, and to the lines that head that day.
func around(lines []printedLine, i int) place {
	from, to := i, i+1
	if len(lines[i].days) > 0 {
		for to < len(lines) && len(lines[to].days) == 0 {
			to++
		}
		return lines[from:to]
	}
	for from > 0 && len(lines[from].days) == 0 {
		from--
	}
	labelled := func(label string) func(printedLine) bool {
		return func(l printedLine) bool { return l.label == label }
	}
	// The same lines come for each day of a page. Those that head a day also stand
	// above the first one, and not below the last one.
	first := slices.IndexFunc(lines, labelled(lines[from].label))
	last := len(lines) - 1
	for lines[last].label != lines[from].label {
		last--
	}
	for from > 0 && slices.ContainsFunc(lines[:first], labelled(lines[from-1].label)) && !slices.ContainsFunc(lines[last+1:], labelled(lines[from-1].label)) {
		from--
	}
	return lines[from:to]
}

// place finds a figure whose surroundings pass a test, on the page of the row
// first and then in the rest of the file.
func (s sourceText) place(r *ingestion.ParsedRow, want decimal.Decimal, unused bool, test func(place) bool) (place, *bool) {
	pages := []int{r.Page - 1}
	for p := range s {
		if p != r.Page-1 {
			pages = append(pages, p)
		}
	}
	for _, p := range pages {
		for i := range s[p] {
			if at := s[p][i].figure(want, unused); at >= 0 {
				if near := around(s[p], i); test(near) {
					return near, &s[p][i].used[at]
				}
			}
		}
	}
	return nil, nil
}

// place is what a file prints together.
type place []printedLine

func (p place) dated(day time.Time) bool {
	return slices.ContainsFunc(p, func(l printedLine) bool { return l.on(day) })
}

func (p place) prints(figure decimal.Decimal) bool {
	return slices.ContainsFunc(p, func(l printedLine) bool { return l.figure(figure, false) >= 0 })
}

func (p place) names(word string) bool {
	return slices.ContainsFunc(p, func(l printedLine) bool { return strings.Contains(l.text, word) })
}

// numbers are the references that a row gives and the file prints somewhere.
// Five characters are more than a year or the end of an account number.
func (s sourceText) numbers(r *ingestion.ParsedRow) []string {
	var out []string
	for _, word := range descriptionTokens(r.Reference+" "+r.Description, r.MemoLines) {
		if len(word) >= 5 && strings.ContainsAny(word, "0123456789") && slices.ContainsFunc(s, func(page []printedLine) bool { return place(page).names(word) }) {
			out = append(out, word)
		}
	}
	return out
}

func (p place) namesAll(words []string) bool {
	return !slices.ContainsFunc(words, func(w string) bool { return !p.names(w) })
}

// printsCash reports whether the file prints the amount of a cash row together
// with its day, a word of its description and the reference it gives. One printed
// amount is the source of one row.
func (s sourceText) printsCash(r *ingestion.ParsedRow) bool {
	words, numbers := descriptionTokens(r.Description, r.MemoLines), s.numbers(r)
	_, used := s.place(r, r.Amount, true, func(p place) bool {
		return p.dated(r.Date) && p.namesAll(numbers) && (len(words) == 0 || slices.ContainsFunc(words, p.names))
	})
	if used != nil {
		*used = true
	}
	return used != nil
}

// use marks the amount of a row on a line of its own page as its source.
func (s sourceText) use(r *ingestion.ParsedRow, line int) {
	if l := s[r.Page-1][line]; l.figure(r.Amount, true) >= 0 {
		l.used[l.figure(r.Amount, true)] = true
	}
}

// missingUnits says what the file does not print of a row with units. The units
// have to stand with the day, and the money of a trade with the units. That can
// be another place, with the day on which the row says it was posted. The
// reference belongs to the money, or to the day of a row without money.
func (s sourceText) missingUnits(r *ingestion.ParsedRow) string {
	numbers := s.numbers(r)
	find := func(want decimal.Decimal, test func(place) bool) bool {
		at, _ := s.place(r, want, false, test)
		return at != nil
	}
	complete := func(p place) bool { return p.dated(r.Date) }
	if !find(r.Amount, complete) {
		return "date and units are not printed together"
	}
	if r.Cash != nil && !r.Cash.IsZero() {
		if !find(*r.Cash, func(place) bool { return true }) {
			return "the amount is not printed in the file"
		}
		complete = func(p place) bool {
			return p.prints(*r.Cash) && p.prints(r.Amount) && (p.dated(r.Date) || !r.PostedDate.IsZero() && p.dated(r.PostedDate))
		}
		if !find(*r.Cash, complete) && !find(r.Amount, complete) {
			return "the amount is not printed with the units and the day"
		}
	}
	named := func(p place) bool { return complete(p) && p.namesAll(numbers) }
	if !find(r.Amount, named) && (r.Cash == nil || !find(*r.Cash, named)) {
		return "the reference is not printed with the units"
	}
	return ""
}

// rowNotes collects what was noticed about rows, one notice for each reason.
type rowNotes []rowNote

type rowNote struct {
	code, reason string
	lines, pages []int
}

func (n *rowNotes) add(r *ingestion.ParsedRow, code, reason string) {
	i := slices.IndexFunc(*n, func(o rowNote) bool { return o.code == code && o.reason == reason })
	if i < 0 {
		i = len(*n)
		*n = append(*n, rowNote{code: code, reason: reason})
	}
	note := &(*n)[i]
	note.lines, note.pages = append(note.lines, r.Line), append(note.pages, r.Page)
}

func (n rowNotes) issues() []ingestion.StatementIssue {
	var out []ingestion.StatementIssue
	for _, note := range n {
		slices.Sort(note.lines)
		label, page := "Line", note.pages[0]
		if len(note.lines) > 1 {
			label = "Lines"
		}
		if slices.ContainsFunc(note.pages, func(p int) bool { return p != page }) {
			page = 0
		}
		lines := strings.Trim(strings.ReplaceAll(fmt.Sprint(note.lines), " ", ", "), "[]")
		out = append(out, ingestion.StatementIssue{Code: note.code, Message: label + " " + lines + ": " + note.reason + ".", Page: page})
	}
	return out
}
