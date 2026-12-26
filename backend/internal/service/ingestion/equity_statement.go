package ingestion

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// StatementProblem says at which step the local reader stopped. It names a
// step, a section and a page, and never carries text from the statement, so it
// can be stored and shown.
type StatementProblem struct {
	Code    string
	Section int // 1-based, 0 when the step is not about one section
	Page    int // 1-based, 0 when unknown
}

// StatementProblemPrefix starts the error code of every StatementProblem.
const StatementProblemPrefix = "equity_"

const (
	eqNoActivity   = StatementProblemPrefix + "no_activity"
	eqBadColumns   = StatementProblemPrefix + "columns"
	eqBadDates     = StatementProblemPrefix + "dates"
	eqBadRow       = StatementProblemPrefix + "row"
	eqNoClosing    = StatementProblemPrefix + "closing"
	eqSharesDiffer = StatementProblemPrefix + "shares"
	eqCashDiffers  = StatementProblemPrefix + "cash"
	eqCurrencies   = StatementProblemPrefix + "currencies"
)

// Reason finishes the sentence "Offbook could not read this statement: …".
func (p StatementProblem) Reason() string {
	where := ""
	if p.Section > 0 {
		where = fmt.Sprintf("section %d of its Activity table", p.Section)
		if p.Page > 0 {
			where += fmt.Sprintf(" (page %d)", p.Page)
		}
	}
	switch p.Code {
	case eqNoActivity:
		return "it has no Activity table with opening and closing values"
	case eqBadColumns:
		return "the column headings of its Activity table are not ones Offbook knows"
	case eqBadDates:
		return "its dates can be read as either day first or month first"
	case eqBadRow:
		return "a line in " + where + " is not laid out as expected"
	case eqNoClosing:
		return where + " has no closing value to check against"
	case eqSharesDiffer:
		return "the shares in " + where + " do not add up from opening to closing"
	case eqCashDiffers:
		return "the cash in " + where + " does not add up from opening to closing"
	case eqCurrencies:
		return "it reports cash in more than one currency, and an account here holds one"
	}
	return "its layout is not one Offbook knows"
}

// ReadEquityStatement reads an Account Summary / Statement of Account equity
// plan statement (the Activity tables printed by stock plan administrators)
// from the text and coordinates poppler already extracted. It never calls a
// model. Both results are nil for a document of another kind. A problem means
// that it is such a statement, but that some step could not read it or some
// section does not add up; the owner then decides about the AI path.
//
// Each Activity section lists the opening value, every change and the closing
// value. Shares and cash must each add up exactly. The Activity table is the
// only source of ledger rows: release and withdrawal details enrich those
// rows, never add a second one. Unvested/outstanding Share Units and options
// are not holdings.
func ReadEquityStatement(pdf *PDFAnalysis) (*Extraction, *StatementProblem) {
	if pdf == nil || len(pdf.Pages) == 0 {
		return nil, nil
	}
	lines := equityLines(pdf)
	if len(lines) == 0 {
		return nil, nil
	}
	facts := equityHeaderFacts(lines)
	dayFirst, known := eqSlashOrder(lines)

	var sections []*eqSection
	var problem *StatementProblem
	// Numbers can be aligned to either edge of their column. Exact sums decide
	// which reading of the coordinates is right, so trying both proves as much.
	for _, place := range []eqPlacement{eqByStart, eqByOverlap} {
		reader := eqReader{lines: lines, place: place, dayFirst: dayFirst, slashKnown: known, currency: facts.currency}
		found, p := reader.sections()
		if p == nil {
			found, p = reconcileEquitySections(found, facts.currency)
		}
		if p == nil {
			sections, problem = found, nil
			break
		}
		if problem == nil {
			problem = p
		}
	}
	if len(sections) == 0 {
		if looksLikeEquityStatement(lines) {
			return nil, problem
		}
		return nil, nil
	}

	periodStart, periodEnd := equityPeriod(lines, sections)
	for _, s := range sections {
		if s.opening == nil {
			// Nothing was held before the first change: the changes alone
			// already add up to the closing value.
			s.opening = &eqActivityRow{date: periodStart, activity: "Opening Value"}
		}
	}
	ext, ok := buildEquityExtraction(pdf, sections, parseEquityDetails(lines), periodStart, periodEnd, facts)
	if !ok {
		return nil, &StatementProblem{Code: eqBadRow, Section: 1, Page: sections[0].page}
	}
	applyEquityUnvested(lines, periodEnd, ext)
	return ext, nil
}

// looksLikeEquityStatement keeps bank and brokerage statements, which also
// print an account summary, on the ordinary path.
func looksLikeEquityStatement(lines []eqLine) bool {
	text := strings.ToLower(strings.Join(lineTexts(lines), "\n"))
	if strings.Contains(text, "opening value") && slices.ContainsFunc(lines, func(l eqLine) bool {
		return eqStockPattern.MatchString(eqLineText(l))
	}) {
		return true
	}
	return eqContainsAny(text, "account summary", "statement of account") &&
		eqContainsAny(text, "summary period", "statement period") &&
		eqContainsAny(text, "shareworks", "solium", "stockplan connect", "restricted awards", "share units",
			"long share", "cash awaiting", "summary of stock/shares holdings")
}

type eqWord struct {
	text string
	x    float64
	xmax float64
}

type eqLine struct {
	page  int
	y     float64
	words []eqWord
}

// The columns of an Activity table.
const (
	eqEntry = iota
	eqActivity
	eqSource
	eqCash
	eqShares
	eqPrice
	eqBook
	eqMarket
	eqKinds
)

type eqColumn struct {
	kind    int
	x, xmax float64
}

// eqColumns is a printed heading, from left to right.
type eqColumns []eqColumn

func (c eqColumns) of(kind int) (eqColumn, bool) {
	for _, col := range c {
		if col.kind == kind {
			return col, true
		}
	}
	return eqColumn{}, false
}

type eqActivityRow struct {
	date     time.Time
	activity string
	cash     *decimal.Decimal
	shares   *decimal.Decimal
	price    *decimal.Decimal
	market   *decimal.Decimal
}

type eqSection struct {
	page     int
	isCash   bool
	currency string // of a cash section, when printed
	symbol   string
	name     string
	rows     []*eqActivityRow
	opening  *eqActivityRow
	closing  *eqActivityRow
	// newestFirst is set when the closing value was printed before everything
	// else, so the section only ends at its opening value.
	newestFirst bool
}

// complete reports that nothing more can belong to the section. The opening
// value can be missing when nothing was held before the first change.
func (s *eqSection) complete() bool {
	return s.closing != nil && (s.opening != nil || !s.newestFirst)
}

const (
	eqNamedDate   = `\d{1,2}[-/ ][A-Za-z]{3,9}\.?[-/ ]\d{4}|[A-Za-z]{3,9}\.? \d{1,2}, ?\d{4}|\d{4}-\d{2}-\d{2}`
	eqSlashedDate = `\d{1,2}/\d{1,2}/\d{4}`
)

var (
	eqDatePattern    = regexp.MustCompile(`^(?:` + eqNamedDate + `|` + eqSlashedDate + `)$`)
	eqSlashPattern   = regexp.MustCompile(`^(\d{1,2})/(\d{1,2})/(\d{4})$`)
	eqBrokenDate     = regexp.MustCompile(`^\d{1,2}-[A-Za-z]{3}-$`)
	eqYear           = regexp.MustCompile(`^\d{4}$`)
	eqPeriodPattern  = regexp.MustCompile(`(?i)(?:summary|statement) period\s*:?\s*(` + eqNamedDate + `)\s*(?:to|through|-|\x{2013}|\x{2014})\s*(` + eqNamedDate + `)`)
	eqAccountPattern = regexp.MustCompile(`(?i)account number\s*:\s*([A-Za-z0-9-]+)`)
	eqCompanyPattern = regexp.MustCompile(`(?i)company\s*:\s*(.+)$`)
	eqStockPattern   = regexp.MustCompile(`(?i)^(?:stock|fund|security|investment)\s*:\s*(.*)$`)
	eqContinued      = regexp.MustCompile(`(?i)\s*[-(]?\s*(?:continued|cont\x{27}?d|cont\.)\s*\)?\s*$`)
)

func cleanEqText(s string) string {
	s = strings.ReplaceAll(s, "\u200b", "")
	s = strings.ReplaceAll(s, "\ufeff", "")
	s = strings.ReplaceAll(s, "\u200c", "")
	s = strings.ReplaceAll(s, "\u200d", "")
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.TrimSpace(s)
}

func equityLines(pdf *PDFAnalysis) []eqLine {
	var out []eqLine
	for pi, page := range pdf.Pages {
		pageNo := page.Number
		if pageNo <= 0 {
			pageNo = pi + 1
		}
		for _, l := range page.Lines {
			var words []eqWord
			for _, w := range l.Words {
				t := cleanEqText(w.Text)
				if t == "" {
					continue
				}
				words = append(words, eqWord{text: t, x: w.XMin, xmax: w.XMax})
			}
			if len(words) == 0 {
				// Some callers build PDFAnalysis from plain lines without words.
				for _, f := range strings.Fields(cleanEqText(l.Text)) {
					words = append(words, eqWord{text: f, x: l.X, xmax: l.X})
				}
			}
			if len(words) == 0 {
				continue
			}
			sort.SliceStable(words, func(i, j int) bool { return words[i].x < words[j].x })
			out = append(out, eqLine{page: pageNo, y: l.Y, words: words})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].page != out[j].page {
			return out[i].page < out[j].page
		}
		return out[i].y < out[j].y
	})
	return out
}

func eqLineText(l eqLine) string {
	parts := make([]string, 0, len(l.words))
	for _, w := range l.words {
		parts = append(parts, w.text)
	}
	return strings.Join(parts, " ")
}

func lineTexts(lines []eqLine) []string {
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		out = append(out, eqLineText(l))
	}
	return out
}

// eqParseDate reads the date forms these statements print. Dates written only
// with numbers depend on the order that the whole statement proves.
func eqParseDate(s string, dayFirst bool) (time.Time, bool) {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, ".", "")), " ")
	if m := eqSlashPattern.FindStringSubmatch(s); m != nil {
		layout := "1/2/2006"
		if dayFirst {
			layout = "2/1/2006"
		}
		t, err := time.Parse(layout, s)
		return t, err == nil
	}
	for _, layout := range []string{"2-Jan-2006", "2-January-2006", "2 Jan 2006", "2 January 2006", "2/Jan/2006", "Jan 2, 2006", "January 2, 2006", time.DateOnly} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// eqSlashOrder finds out whether 03/04/2025 is in March or April from any date
// in the statement that can be only one of them.
func eqSlashOrder(lines []eqLine) (dayFirst, known bool) {
	first, second := false, false
	for _, l := range lines {
		for _, w := range l.words {
			if m := eqSlashPattern.FindStringSubmatch(w.text); m != nil {
				first = first || len(m[1]) == 2 && m[1] > "12"
				second = second || len(m[2]) == 2 && m[2] > "12"
			}
		}
	}
	return first, first != second
}

// equityPeriod reads the printed period. Without one, the opening and closing
// values carry the same two dates.
func equityPeriod(lines []eqLine, sections []*eqSection) (start, end time.Time) {
	for i, l := range lines {
		text := eqLineText(l)
		if i+1 < len(lines) && lines[i+1].page == l.page {
			text += " " + eqLineText(lines[i+1])
		}
		if m := eqPeriodPattern.FindStringSubmatch(text); m != nil {
			from, ok1 := eqParseDate(m[1], false)
			to, ok2 := eqParseDate(m[2], false)
			if ok1 && ok2 && !from.After(to) {
				return from, to
			}
		}
	}
	for _, s := range sections {
		rows := append([]*eqActivityRow{s.closing}, s.rows...)
		if s.opening != nil {
			rows = append(rows, s.opening)
		}
		for _, r := range rows {
			if start.IsZero() || r.date.Before(start) {
				start = r.date
			}
		}
		if s.closing.date.After(end) {
			end = s.closing.date
		}
	}
	return start, end
}

type eqFacts struct{ company, lastFour, currency string }

var eqCurrencyNames = []struct{ code, names string }{
	{"USD", "us dollar|u.s. dollar|united states dollar"}, {"CAD", "canadian dollar"}, {"AUD", "australian dollar"},
	{"SGD", "singapore dollar"}, {"HKD", "hong kong dollar"}, {"EUR", "euro"}, {"GBP", "british pound|pounds sterling|pound sterling"},
	{"CHF", "swiss franc"}, {"JPY", "japanese yen"}, {"INR", "indian rupee"}, {"SEK", "swedish kron"}, {"DKK", "danish kron"}, {"NOK", "norwegian kron"},
}

func eqStatedCurrency(low string) string {
	for _, c := range eqCurrencyNames {
		if eqContainsAny(low, strings.Split(c.names, "|")...) || slices.Contains(eqTokens(low), strings.ToLower(c.code)) {
			return c.code
		}
	}
	return ""
}

func equityHeaderFacts(lines []eqLine) eqFacts {
	facts := eqFacts{currency: "USD"}
	for _, l := range lines {
		text := eqLineText(l)
		if m := eqCompanyPattern.FindStringSubmatch(text); m != nil && facts.company == "" {
			facts.company = strings.TrimSpace(m[1])
		}
		if m := eqAccountPattern.FindStringSubmatch(text); m != nil && facts.lastFour == "" {
			var digits []rune
			for _, r := range m[1] {
				if r >= '0' && r <= '9' {
					digits = append(digits, r)
				}
			}
			if len(digits) > 4 {
				digits = digits[len(digits)-4:]
			}
			facts.lastFour = string(digits)
		}
		if low := strings.ToLower(text); strings.Contains(low, "all currencies are in") {
			facts.currency = eqStatedCurrency(low)
		}
	}
	return facts
}

var eqHeadingWords = map[string]bool{
	"entry": true, "date": true, "activity": true, "source": true, "cash": true, "number": true, "of": true,
	"shares": true, "share": true, "unit": true, "units": true, "quantity": true, "price": true, "per": true,
	"book": true, "cost": true, "value": true, "market": true, "amount": true, "type": true, "the": true, "usd": true, "$": true,
}

func eqHeadingWord(w eqWord) string { return strings.ToLower(strings.Trim(w.text, ":*()")) }

// eqHeadingLine reports a line made only of words that column headings use.
func eqHeadingLine(l eqLine) bool {
	for _, w := range l.words {
		if !eqHeadingWords[eqHeadingWord(w)] {
			return false
		}
	}
	return len(l.words) > 0
}

// headerColumns reads the column headings of an Activity table at line i. A
// heading of two words can wrap below the main line, or around it when the
// cells are centered. Source, price, book and market value can be absent.
func headerColumns(lines []eqLine, i int) (eqColumns, bool) {
	if !eqHeadingLine(lines[i]) {
		return nil, false
	}
	words := slices.Clone(lines[i].words)
	has := func(name string) bool {
		return slices.ContainsFunc(lines[i].words, func(w eqWord) bool { return eqHeadingWord(w) == name })
	}
	if !has("activity") || !has("cash") {
		return nil, false
	}
	for j := i + 1; j < len(lines) && j <= i+2 && lines[j].page == lines[i].page && eqHeadingLine(lines[j]); j++ {
		words = append(words, lines[j].words...)
	}
	if i > 0 && lines[i-1].page == lines[i].page && eqHeadingLine(lines[i-1]) {
		words = append(words, lines[i-1].words...)
	}
	// The first name that is printed wins. A name on the main line comes first.
	find := func(names ...string) (eqWord, bool) {
		for _, name := range names {
			for _, w := range words {
				if eqHeadingWord(w) == name {
					return w, true
				}
			}
		}
		return eqWord{}, false
	}
	var cols eqColumns
	for kind, names := range [eqKinds][]string{
		eqEntry: {"entry", "date"}, eqActivity: {"activity"}, eqSource: {"source"}, eqCash: {"cash"},
		eqShares: {"number", "shares", "units", "quantity"}, eqPrice: {"share", "unit", "price"},
		eqBook: {"book", "cost"}, eqMarket: {"market"},
	} {
		if w, ok := find(names...); ok {
			cols = append(cols, eqColumn{kind: kind, x: w.x, xmax: w.xmax})
		}
	}
	for _, kind := range []int{eqEntry, eqShares} {
		if _, ok := cols.of(kind); !ok {
			return nil, false
		}
	}
	if len(cols) < 5 {
		return nil, false
	}
	sort.SliceStable(cols, func(a, b int) bool { return cols[a].x < cols[b].x })
	for k := 1; k < len(cols); k++ {
		if cols[k].x <= cols[k-1].x+2 {
			return nil, false
		}
	}
	// The rest of a heading, such as "Price" after "Share", widens its column.
	for _, w := range words {
		for k := range cols {
			if w.x >= cols[k].x-2 && (k == len(cols)-1 || w.x < cols[k+1].x-2) {
				cols[k].xmax = max(cols[k].xmax, w.xmax)
			}
		}
	}
	return cols, true
}

// eqPlacement finds the column a printed word belongs to.
type eqPlacement func(w eqWord, cols eqColumns) int

// eqByStart places a word in the column whose heading starts at or before it.
// Right-aligned numbers start inside their column; a value wider than its
// column can start slightly left of the heading, in which case the heading
// lies inside the word's own width.
func eqByStart(w eqWord, cols eqColumns) int {
	// A word that starts at its column's heading is left aligned there.
	for _, c := range cols {
		if math.Abs(w.x-c.x) <= 2 {
			return c.kind
		}
	}
	for _, c := range cols {
		if w.x < c.x-2 && c.x <= w.xmax {
			return c.kind
		}
	}
	at := cols[0]
	for _, c := range cols {
		if w.x+2 >= c.x {
			at = c
		}
	}
	return at.kind
}

// eqByOverlap places a number under the heading that it overlaps most, or else
// under the nearest one. Text still flows to the right from its heading.
func eqByOverlap(w eqWord, cols eqColumns) int {
	if !strings.ContainsAny(w.text, "0123456789") || eqDatePattern.MatchString(w.text) {
		return eqByStart(w, cols)
	}
	best, gap := cols[0].kind, math.Inf(1)
	for _, c := range cols {
		if d := max(c.x, w.x) - min(c.xmax, w.xmax); d < gap {
			best, gap = c.kind, d
		}
	}
	return best
}

var eqCurrencyMark = regexp.MustCompile(`^(US|C|CA|CAD|A|AU|S|HK)?\$|^([A-Z]{3})\b|\b([A-Z]{3})$|[€£¥₹]`)

// eqCell reads one amount and the currency printed next to it. An empty cell
// is nil. A bare dollar sign names no currency.
func eqCell(s string) (amount *decimal.Decimal, currency string, ok bool) {
	s = strings.TrimSpace(strings.Trim(strings.TrimSpace(s), "*"))
	s = strings.NewReplacer("\u2212", "-", "\u2013", "-", "\u2014", "-").Replace(s)
	if s == "" || strings.Trim(s, "- $") == "" {
		return nil, "", true
	}
	switch mark := eqCurrencyMark.FindString(s); mark {
	case "", "$":
	case "US$":
		currency = "USD"
	case "C$", "CA$", "CAD$":
		currency = "CAD"
	case "A$", "AU$":
		currency = "AUD"
	case "S$":
		currency = "SGD"
	case "HK$":
		currency = "HKD"
	case "€":
		currency = "EUR"
	case "£":
		currency = "GBP"
	case "¥":
		currency = "JPY"
	case "₹":
		currency = "INR"
	default:
		currency = mark
	}
	s = strings.TrimSpace(eqCurrencyMark.ReplaceAllString(s, ""))
	s = strings.TrimSpace(eqCurrencyMark.ReplaceAllString(s, ""))
	s = strings.NewReplacer("$", "", " ", "").Replace(s)
	if n := len(s); n > 1 && s[n-1] == '-' {
		s = "-" + s[:n-1]
	}
	d, err := parseAmount(s)
	if err != nil {
		return nil, "", false
	}
	return &d, currency, true
}

type eqReader struct {
	lines      []eqLine
	place      eqPlacement
	dayFirst   bool
	slashKnown bool
	currency   string
	cols       eqColumns
}

// entryDate is the text of the Entry Date cell when it is a date.
func (r *eqReader) entryDate(i int) string {
	var parts []string
	for _, w := range r.lines[i].words {
		if r.place(w, r.cols) == eqEntry {
			parts = append(parts, w.text)
		}
	}
	text := strings.Join(parts, " ")
	// A narrow column breaks "01-Jan-2025" after its hyphen.
	if eqBrokenDate.MatchString(text) && i+1 < len(r.lines) && r.lines[i+1].page == r.lines[i].page {
		if next := r.lines[i+1].words[0]; eqYear.MatchString(next.text) && r.place(next, r.cols) == eqEntry {
			text += next.text
		}
	}
	if eqDatePattern.MatchString(text) {
		return text
	}
	return ""
}

func (r *eqReader) row(i int, dateText string) (*eqActivityRow, string) {
	if eqSlashPattern.MatchString(dateText) && !r.slashKnown {
		return nil, eqBadDates
	}
	date, ok := eqParseDate(dateText, r.dayFirst)
	if !ok {
		return nil, eqBadRow
	}
	var cells [eqKinds]string
	for _, w := range r.lines[i].words {
		k := r.place(w, r.cols)
		cells[k] = strings.TrimSpace(cells[k] + " " + w.text)
	}
	row := &eqActivityRow{date: date, activity: cells[eqActivity]}
	var currency [eqKinds]string
	for kind, to := range map[int]**decimal.Decimal{eqCash: &row.cash, eqShares: &row.shares, eqPrice: &row.price, eqMarket: &row.market} {
		if *to, currency[kind], ok = eqCell(cells[kind]); !ok {
			return nil, eqBadRow
		}
	}
	if strings.ContainsAny(cells[eqShares], "$€£¥₹") {
		return nil, eqBadRow
	}
	foreign := func(kind int) bool {
		return currency[kind] != "" && r.currency != "" && currency[kind] != r.currency
	}
	if foreign(eqCash) && !eqAmount(row.cash).IsZero() {
		return nil, eqCurrencies
	}
	if foreign(eqPrice) || foreign(eqMarket) {
		// Prices are only shown; one in another currency would mislead.
		row.price, row.market = nil, nil
	}
	return row, ""
}

// sections reads every Activity section in printed order.
func (r *eqReader) sections() ([]*eqSection, *StatementProblem) {
	var sections []*eqSection
	var current *eqSection
	var last *eqActivityRow // whose activity name can go on in the next line
	var lastLine eqLine
	above := "" // the start of an activity name printed above its own row
	sawLabel := false
	fail := func(code string) ([]*eqSection, *StatementProblem) {
		return nil, &StatementProblem{Code: code, Section: len(sections), Page: current.page}
	}
	done := func() bool { return current == nil || current.complete() }

	for i, line := range r.lines {
		text := eqLineText(line)
		if cols, ok := headerColumns(r.lines, i); ok {
			r.cols, last, above = cols, nil, ""
			if done() {
				current = nil
			}
			continue
		}
		if m := eqStockPattern.FindStringSubmatch(text); m != nil {
			sawLabel = true
			if r.cols == nil {
				continue
			}
			sec, ok := newEqSection(eqContinued.ReplaceAllString(m[1], ""))
			if !ok {
				continue
			}
			last, above = nil, ""
			if !done() {
				// A page break can repeat the label of the open section.
				if current.isCash == sec.isCash && current.symbol == sec.symbol && current.currency == sec.currency {
					continue
				}
				return fail(eqNoClosing)
			}
			sec.page = line.page
			sections = append(sections, sec)
			current = sec
			continue
		}
		if done() || r.cols == nil {
			continue
		}
		if dateText := r.entryDate(i); dateText != "" {
			row, code := r.row(i, dateText)
			if code != "" {
				return fail(code)
			}
			row.activity = strings.TrimSpace(above + " " + row.activity)
			above = ""
			switch act := eqActivityKey(row.activity); {
			case eqHasPrefix(act, "opening", "beginning"):
				if current.opening != nil {
					return fail(eqNoClosing)
				}
				current.opening, last = row, nil
			case eqHasPrefix(act, "closing", "ending"):
				if current.closing != nil {
					return fail(eqBadRow)
				}
				current.newestFirst = current.opening == nil && len(current.rows) == 0
				current.closing, last = row, nil
			default:
				current.rows = append(current.rows, row)
				last, lastLine = row, line
			}
			continue
		}
		if r.hasAmount(line) {
			// Skipping a line with an amount could hide two changes that
			// cancel out, and the section would still add up.
			return fail(eqBadRow)
		}
		if !r.continues(line, text) {
			continue
		}
		// A name can wrap below its row, or around it when cells are centered.
		if i+1 < len(r.lines) && r.lines[i+1].page == line.page && r.entryDate(i+1) != "" &&
			(last == nil || lastLine.page != line.page || r.lines[i+1].y-line.y < (line.y-lastLine.y)*0.75) {
			above = text
		} else if last != nil && lastLine.page == line.page && line.y-lastLine.y <= 24 {
			last.activity = strings.TrimSpace(last.activity + " " + text)
			lastLine = line
		}
	}
	if len(sections) == 0 {
		if sawLabel && slices.ContainsFunc(r.lines, func(l eqLine) bool {
			return strings.Contains(strings.ToLower(eqLineText(l)), "opening value")
		}) {
			return nil, &StatementProblem{Code: eqBadColumns}
		}
		return nil, &StatementProblem{Code: eqNoActivity}
	}
	for k, s := range sections {
		if s.closing == nil {
			return nil, &StatementProblem{Code: eqNoClosing, Section: k + 1, Page: s.page}
		}
	}
	return sections, nil
}

func eqHasPrefix(s string, prefixes ...string) bool {
	return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(s, p) })
}

var eqTickerInParens = regexp.MustCompile(`\(([A-Za-z0-9.\-]{1,32})\)\s*$`)

// EquityStatementMethod marks an extraction that ReadEquityStatement made.
const EquityStatementMethod = "equity_statement"

// SymbolFromName stands in for the ticker that a statement does not print. It
// keeps every word, so it cannot pass for the ticker of another company. A
// one-word label stays as printed, because it can be a ticker.
func SymbolFromName(name string) string {
	var words []string
	for _, w := range strings.Fields(strings.ReplaceAll(name, "|", " ")) {
		if w = strings.Trim(w, ",.;:()[]"); w != "" {
			words = append(words, w)
		}
	}
	sym := ""
	for _, r := range strings.ToUpper(strings.Join(words, "-")) {
		if len(sym)+len(string(r)) > 32 {
			break
		}
		sym += string(r)
	}
	return sym
}

var eqCashLabel = regexp.MustCompile(`(?i)^cash(?:\s*-?\s*\(?([a-z]{3})\)?)?$`)

// newEqSection reads a printed "Stock: <name or ticker> - <exchange>" label. A
// ticker in parentheses is the symbol; any other label is kept as the name.
func newEqSection(label string) (*eqSection, bool) {
	rest := strings.TrimSpace(label)
	if rest == "" {
		return nil, false
	}
	head := rest
	if idx := strings.Index(rest, " - "); idx >= 0 {
		head = strings.TrimSpace(rest[:idx])
	}
	if head == "" {
		return nil, false
	}
	sec := &eqSection{}
	if m := eqCashLabel.FindStringSubmatch(rest); m != nil {
		sec.isCash, sec.currency = true, strings.ToUpper(m[1])
		return sec, true
	}
	name := strings.TrimSpace(head)
	sym := ""
	if m := eqTickerInParens.FindStringSubmatch(name); m != nil {
		sym = strings.TrimSpace(m[1])
		name = strings.TrimSpace(name[:len(name)-len(m[0])])
	}
	if name == "" {
		name = head
	}
	if sym == "" {
		sym = SymbolFromName(name)
	}
	if sym == "" {
		return nil, false
	}
	sec.symbol = strings.ToUpper(sym)
	sec.name = name
	return sec, true
}

func eqActivityKey(activity string) string {
	s := strings.ToLower(cleanEqText(activity))
	s = strings.Join(strings.Fields(s), " ")
	return s
}

var eqPrintedAmount = regexp.MustCompile(`^[-($]*[0-9][0-9,]*\.[0-9]{2,}\)?$`)

// hasAmount reports an amount in the Cash or Number of Shares column.
func (r *eqReader) hasAmount(line eqLine) bool {
	return slices.ContainsFunc(line.words, func(w eqWord) bool {
		k := r.place(w, r.cols)
		return (k == eqCash || k == eqShares) && eqPrintedAmount.MatchString(w.text)
	})
}

// continues reports a line that can only be the rest of an activity name.
func (r *eqReader) continues(line eqLine, text string) bool {
	low := strings.ToLower(strings.TrimSpace(text))
	if low == "" || len(line.words) > 6 || strings.ContainsAny(low, "0123456789$") {
		return false
	}
	for _, w := range line.words {
		if k := r.place(w, r.cols); k != eqActivity && k != eqSource {
			return false
		}
	}
	return !eqHasPrefix(low, "all currencies", "page ", "withdrawal on", "proceeds", "gross ", "net proceeds",
		"description", "value", "this ", "activity", "entry date", "summary", "plan ", "share units", "grant ",
		"number of", "market price", "quantity", "tax information", "total ", "wire ", "*", "savings plan",
		"source of money", "settlement date", "delivery method", "reference number", "transaction type",
		"cash -", "market value")
}

func eqAmount(p *decimal.Decimal) decimal.Decimal {
	if p == nil {
		return decimal.Zero
	}
	return *p
}

// eqValueAgrees checks a balance against its own market value. A section
// without changes adds up even when its numbers were read from the wrong
// columns, so there the printed value has to confirm them.
func eqValueAgrees(r *eqActivityRow) bool {
	if r.market == nil {
		return true
	}
	shares, cash := eqAmount(r.shares), eqAmount(r.cash)
	if shares.IsZero() || r.price == nil {
		return r.market.IsZero() || !shares.IsZero() || !cash.IsZero()
	}
	// The price is printed rounded to cents.
	value := shares.Mul(*r.price)
	slack := shares.Mul(decimal.RequireFromString("0.01")).Add(decimal.NewFromInt(1))
	return r.market.Sub(value).Abs().LessThanOrEqual(slack) || r.market.Sub(value).Sub(cash).Abs().LessThanOrEqual(slack)
}

// reconcileEquitySections checks that the shares and the cash of every section
// add up exactly from the opening to the closing value. An empty cash section
// in another currency says nothing and is left out.
func reconcileEquitySections(sections []*eqSection, currency string) ([]*eqSection, *StatementProblem) {
	var kept []*eqSection
	for k, s := range sections {
		shares, cash := decimal.Zero, decimal.Zero
		moved := false
		if s.opening != nil {
			shares, cash = eqAmount(s.opening.shares), eqAmount(s.opening.cash)
		}
		if shares.IsNegative() || eqAmount(s.closing.shares).IsNegative() {
			return nil, &StatementProblem{Code: eqSharesDiffer, Section: k + 1, Page: s.page}
		}
		empty := cash.IsZero() && eqAmount(s.closing.cash).IsZero()
		for _, r := range s.rows {
			shares = shares.Add(eqAmount(r.shares))
			cash = cash.Add(eqAmount(r.cash))
			moved = moved || !eqAmount(r.shares).IsZero() || !eqAmount(r.cash).IsZero()
		}
		if !shares.Equal(eqAmount(s.closing.shares)) || s.isCash && !eqAmount(s.closing.shares).IsZero() {
			return nil, &StatementProblem{Code: eqSharesDiffer, Section: k + 1, Page: s.page}
		}
		if !cash.Equal(eqAmount(s.closing.cash)) {
			return nil, &StatementProblem{Code: eqCashDiffers, Section: k + 1, Page: s.page}
		}
		if s.opening == nil && !moved {
			return nil, &StatementProblem{Code: eqBadRow, Section: k + 1, Page: s.page}
		}
		if !moved && (!eqValueAgrees(s.opening) || !eqValueAgrees(s.closing)) {
			return nil, &StatementProblem{Code: eqBadColumns}
		}
		if s.isCash && s.currency != "" && currency != "" && s.currency != currency {
			if moved || !empty {
				return nil, &StatementProblem{Code: eqCurrencies, Section: k + 1, Page: s.page}
			}
			continue
		}
		kept = append(kept, s)
	}
	if len(kept) == 0 {
		return nil, &StatementProblem{Code: eqNoActivity}
	}
	return kept, nil
}

// detailByRef is what a Release detail block says about the matching
// Activity row. It never changes a quantity or makes a second ledger row.
type eqDetail struct {
	text string
}

func parseEquityDetails(lines []eqLine) map[string]eqDetail {
	out := map[string]eqDetail{}
	for i := 0; i < len(lines); i++ {
		text := eqLineText(lines[i])
		low := strings.ToLower(text)
		// Release block heading: "Share Units - Release (RB12345678)".
		if idx := strings.Index(low, "release ("); idx >= 0 && strings.Contains(low, "share unit") || strings.HasPrefix(low, "release (") {
			open := strings.Index(text, "(")
			closeIdx := strings.Index(text, ")")
			if open >= 0 && closeIdx > open {
				ref := strings.TrimSpace(text[open+1 : closeIdx])
				detail := collectReleaseDetail(lines, i+1)
				if ref != "" && detail != "" {
					out["release:"+strings.ToUpper(ref)] = eqDetail{text: detail}
				}
			}
		}
	}
	return out
}

func collectReleaseDetail(lines []eqLine, start int) string {
	type wanted struct {
		label string
		value string
	}
	var fields []wanted
	add := func(label, value string) {
		value = strings.TrimSpace(value)
		if value != "" {
			fields = append(fields, wanted{label, value})
		}
	}
	for j := start; j < len(lines) && j < start+80; j++ {
		text := eqLineText(lines[j])
		low := strings.ToLower(text)
		if strings.HasPrefix(low, "withdrawal on") || strings.HasPrefix(low, "summary of") || strings.HasPrefix(low, "activity") || strings.HasPrefix(low, "all currencies") || strings.HasPrefix(low, "stock:") {
			break
		}
		joined := text
		lowJoined := strings.ToLower(joined)
		extract := func(re string, forLabel string) {
			m := regexp.MustCompile(re).FindStringSubmatch(joined)
			if len(m) > 1 {
				add(forLabel, strings.TrimSpace(m[1]))
			}
		}
		if strings.Contains(lowJoined, "release price") {
			extract(`(?i)release price\s*:?\s*\$?([\d,]+(?:\.\d+)?)`, "price")
		}
		if strings.Contains(lowJoined, "number of restricted awards released") || strings.Contains(lowJoined, "quantity released") {
			extract(`(?i)(?:number of restricted awards released|quantity released)\s*:?\s*([\d,]+(?:\.\d+)?)`, "released")
		}
		if strings.Contains(lowJoined, "number of restricted awards withheld") || strings.Contains(lowJoined, "quantity withheld") {
			extract(`(?i)(?:number of restricted awards withheld|quantity withheld)\s*:?\s*\(?([\d,]+(?:\.\d+)?)\)?`, "withheld")
		}
		if strings.Contains(lowJoined, "number of restricted awards issued") {
			extract(`(?i)number of restricted awards issued\s*:?\s*([\d,]+(?:\.\d+)?)`, "issued")
		}
	}
	if len(fields) == 0 {
		return ""
	}
	parts := make([]string, 0, len(fields))
	for _, f := range fields {
		parts = append(parts, f.label+" "+f.value)
	}
	return strings.Join(parts, ", ")
}

func equitySymbolDetail(lines []eqLine) map[string]eqDetail {
	// Withdrawal blocks: match by printed gross proceeds and settlement date.
	out := map[string]eqDetail{}
	for i := 0; i < len(lines); i++ {
		text := eqLineText(lines[i])
		if !strings.HasPrefix(strings.ToLower(text), "withdrawal on ") {
			continue
		}
		var gross, net, settlement string
		var fees []string
		for j := i + 1; j < len(lines) && j < i+60; j++ {
			t := eqLineText(lines[j])
			low := strings.ToLower(t)
			if strings.HasPrefix(low, "withdrawal on ") && j > i {
				break
			}
			if m := regexp.MustCompile(`(?i)settlement date\s*:?\s*(\d{1,2}-[A-Za-z]{3}-\d{4})`).FindStringSubmatch(t); len(m) > 1 {
				settlement = m[1]
			}
			if m := regexp.MustCompile(`(?i)gross proceeds\s*:?\s*\$([\d,]+(?:\.\d+)?)`).FindStringSubmatch(t); len(m) > 1 {
				gross = m[1]
			}
			if m := regexp.MustCompile(`(?i)net proceeds\s*:?\s*\$([\d,]+(?:\.\d+)?)`).FindStringSubmatch(t); len(m) > 1 {
				net = m[1]
			}
			if low != "" && !strings.Contains(low, "gross proceeds") && !strings.Contains(low, "net proceeds") && (strings.Contains(low, "fee") || strings.Contains(low, "wire") || strings.Contains(low, "tax")) {
				if m := regexp.MustCompile(`(?i)^([a-z][a-z /()-]*?)\s*\$([\d,]+(?:\.\d+)?)`).FindStringSubmatch(t); len(m) > 2 {
					fees = append(fees, strings.TrimSpace(m[1])+" $"+m[2])
				}
			}
		}
		if gross == "" {
			continue
		}
		var parts []string
		if settlement != "" {
			parts = append(parts, "settlement "+settlement)
		}
		parts = append(parts, "gross $"+gross)
		if net != "" {
			parts = append(parts, "net $"+net)
		}
		parts = append(parts, fees...)
		keyAmount := gross
		if d, err := parseAmount(gross); err == nil {
			keyAmount = d.String()
		}
		out["withdraw:"+keyAmount] = eqDetail{text: strings.Join(parts, ", ")}
	}
	return out
}

func eqDetailText(details map[string]eqDetail, key string) string {
	if d, ok := details[key]; ok {
		return d.text
	}
	return ""
}

func eqAppendDetail(desc, detail string) string {
	if strings.TrimSpace(detail) == "" {
		return desc
	}
	return strings.TrimSpace(desc) + " - " + detail
}

func eqIsInternalPair(stockRow, cashRow *eqActivityRow) bool {
	return !eqAmount(stockRow.cash).IsZero() &&
		eqAmount(stockRow.cash).IsNegative() && eqAmount(cashRow.cash).IsPositive() &&
		stockRow.date.Equal(cashRow.date) &&
		eqAmount(stockRow.cash).Abs().Equal(eqAmount(cashRow.cash))
}

func eqContainsAny(s string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func eqActivityName(act string) string {
	switch {
	case eqContainsAny(act, "dividend"):
		return "dividend"
	case eqContainsAny(act, "withholding", "withheld", "tax"):
		return "withholding"
	case eqContainsAny(act, "interest"):
		return "interest"
	case eqContainsAny(act, "fee"):
		return "fee"
	}
	return ""
}

func eqTokens(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	})
}

// eqBuildShareRow books a change in shares. Its signs say what it was: shares
// in for cash out is a purchase, shares out for cash in is a sale. Everything
// else moves shares in or out without a price, whatever the employer calls it.
func eqBuildShareRow(line int, sec *eqSection, row *eqActivityRow, desc string) (ParsedRow, bool) {
	shares, cash := eqAmount(row.shares), eqAmount(row.cash)
	kind, amount, cashText := "transfer", shares, ""
	if shares.Sign()*cash.Sign() < 0 {
		kind, amount, cashText = "buy", cash, cash.String()
		if shares.IsNegative() {
			kind = "sell"
		}
	}
	name := sec.name
	if name == "" {
		name = sec.symbol
	}
	desc = describeWithAsset(desc, name)
	r := NewRow(line, row.date.Format(time.DateOnly), amount.String(), desc, 1.0)
	r = WithActivity(r, kind, sec.symbol, "equity", shares.String(), cashText, desc)
	return r, r.Valid()
}

func eqBuildCashRow(line int, sec *eqSection, row *eqActivityRow, desc string) (ParsedRow, bool) {
	cash := eqAmount(row.cash)
	if cash.IsZero() {
		return ParsedRow{}, false
	}
	act := eqActivityKey(row.activity)
	name := eqActivityName(act)
	if name == "" {
		if strings.Contains(act, "transfer") || strings.Contains(act, "withdraw") || strings.Contains(act, "disburse") {
			if cash.IsNegative() {
				name = "withdrawal"
			} else {
				name = "deposit"
			}
		} else if cash.IsNegative() {
			name = "withdrawal"
		} else {
			name = "deposit"
		}
	}
	symbol := ""
	if !sec.isCash {
		symbol = sec.symbol
		name := sec.name
		if name == "" {
			name = symbol
		}
		desc = describeWithAsset(desc, name)
	}
	r := NewRow(line, row.date.Format(time.DateOnly), cash.String(), desc, 1.0)
	r = WithActivity(r, name, symbol, "equity", "", cash.String(), desc)
	return r, r.Valid()
}

var eqPlainNumber = regexp.MustCompile(`^-?[0-9][0-9,]*(?:\.[0-9]+)?$`)

func eqNumberToken(tok string) (decimal.Decimal, bool) {
	t := strings.TrimSpace(strings.Trim(tok, "|*"))
	if t == "" {
		return decimal.Zero, false
	}
	if strings.ContainsAny(t, "$€£") || (len(t) > 1 && (t[0] == 'S' || t[0] == 's') && t[1] >= '0' && t[1] <= '9') {
		t = strings.NewReplacer("$", "", "€", "", "£", "", "S", "", "s", "").Replace(t)
	}
	if strings.HasPrefix(t, "(") && strings.HasSuffix(t, ")") {
		t = "-" + t[1:len(t)-1]
	}
	if !eqPlainNumber.MatchString(t) {
		return decimal.Zero, false
	}
	d, err := parseAmount(t)
	if err != nil {
		return decimal.Zero, false
	}
	return d, true
}

// eqGrantOutstanding reads the rightmost numeric cell of one grant row in a
// Share Units (RSU) table. Total rows have no grant name and begin with a
// number, so they are skipped instead of counted a second time.
func eqGrantOutstanding(text string) (decimal.Decimal, bool) {
	fields := strings.Fields(strings.ReplaceAll(text, "|", " "))
	if len(fields) < 2 {
		return decimal.Zero, false
	}
	first := strings.Trim(fields[0], ":.,()[]")
	if first == "" || eqPlainNumber.MatchString(first) || strings.HasPrefix(strings.ToLower(first), "total") {
		return decimal.Zero, false
	}
	var nums []decimal.Decimal
	for _, tok := range fields[1:] {
		if d, ok := eqNumberToken(tok); ok {
			nums = append(nums, d)
		}
	}
	if len(nums) == 0 {
		return decimal.Zero, false
	}
	return nums[len(nums)-1], true
}

// parseEquityUnvested sums the Share Units Outstanding column across every
// grant row of a printed Summary of Share Units (RSU) table. A printed zero is
// a known zero; an absent table is not. It also notes whether an options table
// was printed so the preview can say options were left out.
func parseEquityUnvested(lines []eqLine) (present bool, outstanding decimal.Decimal, options bool) {
	inTable, sawHeader, rowFound := false, false, false
	for _, l := range lines {
		text := cleanEqText(eqLineText(l))
		low := strings.ToLower(text)
		if strings.Contains(low, "options outstanding") ||
			strings.Contains(low, "summary of non-qualified") ||
			strings.Contains(low, "summary of stock option") ||
			strings.Contains(low, "summary of incentive") ||
			strings.Contains(low, "summary of options") ||
			((strings.Contains(low, "stock option") || strings.Contains(low, "non-qualified option")) && strings.Contains(low, "grant price")) {
			options = true
		}
		if strings.Contains(low, "summary of") && strings.Contains(low, "share unit") {
			inTable, sawHeader = true, false
			continue
		}
		if !inTable {
			continue
		}
		if strings.Contains(low, "share units outstanding") {
			sawHeader = true
			continue
		}
		if strings.HasPrefix(low, "summary of") || strings.HasPrefix(low, "withdrawal on") ||
			strings.HasPrefix(low, "activity") || strings.HasPrefix(low, "stock:") ||
			strings.HasPrefix(low, "all currencies") || strings.HasPrefix(low, "account summary") ||
			strings.HasPrefix(low, "page ") || strings.HasPrefix(low, "issued through") {
			inTable = false
			continue
		}
		if d, ok := eqGrantOutstanding(text); ok {
			outstanding = outstanding.Add(d)
			rowFound = true
		}
	}
	present = rowFound || sawHeader
	return present, outstanding, options
}

func applyEquityUnvested(lines []eqLine, periodEnd time.Time, ext *Extraction) {
	present, outstanding, options := parseEquityUnvested(lines)
	if options && ext.Statement != nil {
		ext.Statement.Issues = append(ext.Statement.Issues, StatementIssue{
			Code:    "options_excluded",
			Message: "Options on this statement are not included in holdings or unvested share units.",
		})
	}
	if !present || len(ext.Positions) != 1 {
		return
	}
	p := ext.Positions[0]
	if !p.Valid() {
		return
	}
	ext.Vesting = []ParsedVesting{{
		Symbol: p.Symbol, Name: p.Name, VestedQuantity: p.Quantity,
		UnvestedQuantity: outstanding, AsOf: periodEnd,
	}}
}

func buildEquityExtraction(
	pdf *PDFAnalysis, sections []*eqSection, details map[string]eqDetail,
	periodStart, periodEnd time.Time, facts eqFacts,
) (*Extraction, bool) {
	withdrawDetails := map[string]eqDetail{}
	allLines := equityLines(pdf)
	for k, v := range equitySymbolDetail(allLines) {
		withdrawDetails[k] = v
	}

	// Aggregate opening/closing holdings and cash across plans. Cash in a
	// stock section is part of the same account cash balance as the cash
	// section, so every section's opening and closing cash joins one total
	// and one opening/closing evidence pair.
	type totals struct {
		openShares, closeShares decimal.Decimal
		openDate, closeDate     time.Time
		price, value            *decimal.Decimal
		name                    string
		seenOpen, seenClose     bool
	}
	bySymbol := map[string]*totals{}
	order := []string{}
	hasCash := false
	cashOpen, cashClose := decimal.Zero, decimal.Zero
	cashOpenDate, cashCloseDate := time.Time{}, time.Time{}
	seenCashOpen, seenCashClose := false, false
	for _, s := range sections {
		if s.isCash || s.opening.cash != nil || s.closing.cash != nil {
			hasCash = true
		}
		cashOpen = cashOpen.Add(eqAmount(s.opening.cash))
		cashClose = cashClose.Add(eqAmount(s.closing.cash))
		if s.opening.cash != nil || s.closing.cash != nil {
			if !seenCashOpen || s.opening.date.Before(cashOpenDate) {
				cashOpenDate = s.opening.date
			}
			if !seenCashClose || s.closing.date.After(cashCloseDate) {
				cashCloseDate = s.closing.date
			}
			seenCashOpen, seenCashClose = true, true
		}
		key := ""
		if !s.isCash {
			key = s.symbol
		}
		if key != "" {
			t := bySymbol[key]
			if t == nil {
				t = &totals{}
				bySymbol[key] = t
				order = append(order, key)
			}
			if t.name == "" && s.name != "" {
				t.name = s.name
			}
			os := eqAmount(s.opening.shares)
			cs := eqAmount(s.closing.shares)
			t.openShares = t.openShares.Add(os)
			t.closeShares = t.closeShares.Add(cs)
			if s.closing.price != nil {
				t.price = s.closing.price
			}
			if s.closing.market != nil {
				if t.value == nil {
					v := decimal.Zero
					t.value = &v
				}
				*t.value = t.value.Add(*s.closing.market)
			}
			if !t.seenOpen || s.opening.date.Before(t.openDate) {
				t.openDate = s.opening.date
			}
			if !t.seenClose || s.closing.date.After(t.closeDate) {
				t.closeDate = s.closing.date
			}
			t.seenOpen, t.seenClose = true, true
		}
	}
	if cashOpenDate.IsZero() {
		cashOpenDate = periodStart
	}
	if cashCloseDate.IsZero() {
		cashCloseDate = periodEnd
	}
	for _, t := range bySymbol {
		if t.openDate.IsZero() {
			t.openDate = periodStart
		}
		if t.closeDate.IsZero() {
			t.closeDate = periodEnd
		}
	}

	// Pair internal cash moves between a stock section and the cash section.
	var stockOuts []*eqActivityRow
	var cashIns []*eqActivityRow
	for _, s := range sections {
		for _, r := range s.rows {
			act := eqActivityKey(r.activity)
			if !s.isCash && strings.Contains(act, "cash transfer out") && eqAmount(r.cash).IsNegative() {
				stockOuts = append(stockOuts, r)
			}
			if s.isCash && strings.Contains(act, "cash transfer in") && eqAmount(r.cash).IsPositive() {
				cashIns = append(cashIns, r)
			}
		}
	}
	paired := map[*eqActivityRow]bool{}
	usedCash := map[*eqActivityRow]bool{}
	for _, so := range stockOuts {
		for _, ci := range cashIns {
			if usedCash[ci] {
				continue
			}
			if eqIsInternalPair(so, ci) {
				paired[so], paired[ci] = true, true
				usedCash[ci] = true
				break
			}
		}
	}
	// Decide where each section's opening and closing rows fall in output.
	firstSectionOfSymbol := map[string]int{}
	lastSectionOfSymbol := map[string]int{}
	firstSection := 0
	lastSection := len(sections) - 1
	for i, s := range sections {
		if s.isCash {
			continue
		}
		if _, ok := firstSectionOfSymbol[s.symbol]; !ok {
			firstSectionOfSymbol[s.symbol] = i
		}
		lastSectionOfSymbol[s.symbol] = i
	}

	var rows []ParsedRow
	openingEmitted := map[string]bool{}
	closingEmitted := map[string]bool{}
	activityLine := 0
	nextLine := func() int { activityLine++; return activityLine }

	for si, s := range sections {
		if si == firstSection && hasCash {
			cashDesc := "Opening Value"
			rows = append(rows, ParsedRow{
				Line: nextLine(), Activity: "opening", Date: cashOpenDate,
				Amount: cashOpen, Description: cashDesc, Confidence: 1,
			})
		}
		if !s.isCash && firstSectionOfSymbol[s.symbol] == si && !openingEmitted[s.symbol] {
			openingEmitted[s.symbol] = true
			t := bySymbol[s.symbol]
			rows = append(rows, ParsedRow{
				Line: nextLine(), Activity: "opening", Symbol: s.symbol, AssetKind: "equity",
				Date: t.openDate, Amount: t.openShares, Description: "Opening Value " + s.symbol, Confidence: 1,
			})
		}
		for _, r := range s.rows {
			act := eqActivityKey(r.activity)
			detail := ""
			if strings.HasPrefix(act, "release") {
				if open := strings.Index(r.activity, "("); open >= 0 {
					if closeIdx := strings.Index(r.activity[open:], ")"); closeIdx > 0 {
						ref := strings.ToUpper(strings.TrimSpace(r.activity[open+1 : open+closeIdx]))
						detail = eqDetailText(details, "release:"+ref)
					}
				}
			}
			if strings.Contains(act, "transfer out") || strings.Contains(act, "withdraw") {
				if strings.Contains(act, "cash transfer out") || s.isCash {
					detail = eqDetailText(withdrawDetails, "withdraw:"+eqAmount(r.cash).Abs().String())
				}
			}
			desc := eqAppendDetail(r.activity, detail)
			shares := eqAmount(r.shares)
			cash := eqAmount(r.cash)
			if shares.IsZero() && cash.IsZero() {
				continue
			}
			if !shares.IsZero() {
				row, ok := eqBuildShareRow(nextLine(), s, r, desc)
				if !ok {
					return nil, false
				}
				rows = append(rows, row)
				if shares.Sign()*cash.Sign() <= 0 {
					continue
				}
				// Shares and cash that both came in, or both went out, are two
				// movements printed on one line.
			}
			if cash.IsZero() || paired[r] {
				continue
			}
			row, ok := eqBuildCashRow(nextLine(), s, r, desc)
			if !ok {
				return nil, false
			}
			rows = append(rows, row)
		}
		if si == lastSection && hasCash {
			rows = append(rows, ParsedRow{
				Line: nextLine(), Activity: "closing", Date: cashCloseDate,
				Amount: cashClose, Description: "Closing Value", Confidence: 1,
			})
		}
		if !s.isCash && lastSectionOfSymbol[s.symbol] == si && !closingEmitted[s.symbol] {
			closingEmitted[s.symbol] = true
			t := bySymbol[s.symbol]
			rows = append(rows, ParsedRow{
				Line: nextLine(), Activity: "closing", Symbol: s.symbol, AssetKind: "equity",
				Date: t.closeDate, Amount: t.closeShares, Description: "Closing Value " + s.symbol, Confidence: 1,
			})
		}
	}

	// Positions: one line per symbol, summing every plan and lot that names it.
	var positions []ParsedPosition
	posLine := 0
	for _, sym := range order {
		t := bySymbol[sym]
		posLine++
		asOf := t.closeDate
		if asOf.IsZero() {
			asOf = periodEnd
		}
		priceStr, valueStr := "", ""
		if t.price != nil {
			priceStr = t.price.String()
		}
		if t.value != nil {
			valueStr = t.value.String()
		}
		name := t.name
		if name == "" {
			name = sym
		}
		positions = append(positions, NewPosition(posLine, sym, name, "equity", t.closeShares.String(), priceStr, valueStr, asOf.Format(time.DateOnly), time.Time{}, 1.0))
	}

	start, end := periodStart, periodEnd
	if start.IsZero() {
		start = cashOpenDate
	}
	if end.IsZero() {
		end = cashCloseDate
	}
	meta := &StatementMetadata{
		Institution:      facts.company,
		AccountType:      "brokerage",
		AccountLastFour:  facts.lastFour,
		Currency:         facts.currency,
		PeriodStart:      start.Format(time.DateOnly),
		PeriodEnd:        end.Format(time.DateOnly),
		ClosingDate:      end.Format(time.DateOnly),
		PageCount:        len(pdf.Pages),
		ProcessedPages:   len(pdf.Pages),
		ExtractionMethod: EquityStatementMethod,
		TargetHost:       "local",
	}
	for pi, pg := range pdf.Pages {
		meta.Pages = append(meta.Pages, StatementPage{
			Page: pi + 1, Kind: "summary", Complete: true,
			TextAvailable: strings.TrimSpace(cleanEqText(pg.Text)) != "",
			Width:         pg.Width, Height: pg.Height,
		})
	}
	return &Extraction{
		Source:    "pdf",
		Rows:      rows,
		Positions: positions,
		Statement: meta,
	}, true
}
