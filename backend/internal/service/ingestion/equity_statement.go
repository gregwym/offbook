package ingestion

import (
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"
)

// ReadEquityStatement reads an Account Summary / Statement of Account equity
// plan statement (the Activity tables printed by stock plan administrators)
// from the text and coordinates poppler already extracted. It never calls a
// model. ok is false when the document is another layout or any section's
// opening does not reconcile with its activity and closing; callers then fall
// back to the existing AI statement path.
//
// Each Activity section opens with an Opening Value row and ends with a
// Closing Value row. Shares and cash must each add up exactly. The Activity
// table is the only source of ledger rows: release and withdrawal details
// enrich those rows, never add a second one. Unvested/outstanding Share Units
// and options are not holdings.
func ReadEquityStatement(pdf *PDFAnalysis) (*Extraction, bool) {
	if pdf == nil || len(pdf.Pages) == 0 {
		return nil, false
	}
	lines := equityLines(pdf)
	if len(lines) == 0 {
		return nil, false
	}
	allText := strings.ToLower(strings.Join(lineTexts(lines), "\n"))
	if !strings.Contains(allText, "account summary") && !strings.Contains(allText, "statement of account") {
		return nil, false
	}
	if !strings.Contains(allText, "summary period") && !strings.Contains(allText, "statement period") {
		return nil, false
	}
	if !strings.Contains(allText, "account number") {
		return nil, false
	}

	sections, ok := parseEquitySections(lines)
	if !ok || len(sections) == 0 {
		return nil, false
	}
	if !reconcileEquitySections(sections) {
		return nil, false
	}

	periodStart, periodEnd, ok := equityPeriod(lines)
	if !ok {
		return nil, false
	}
	company, lastFour, currency := equityHeaderFacts(lines)
	details := parseEquityDetails(lines)

	ext, ok := buildEquityExtraction(pdf, sections, details, periodStart, periodEnd, company, lastFour, currency)
	if !ok {
		return nil, false
	}
	applyEquityUnvested(lines, periodEnd, ext)
	return ext, true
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

type eqColumns struct {
	anchors [8]float64 // entry date, activity, source, cash, shares, price, book, market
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
	isCash  bool
	symbol  string
	name    string
	rows    []*eqActivityRow
	opening *eqActivityRow
	closing *eqActivityRow
}

var eqDateWord = regexp.MustCompile(`^\d{1,2}-[A-Za-z]{3}-\d{4}$`)
var eqPeriodPattern = regexp.MustCompile(`(?i)(?:summary|statement) period\s*:\s*(\d{1,2}-[A-Za-z]{3}-\d{4})\s+to\s+(\d{1,2}-[A-Za-z]{3}-\d{4})`)
var eqAccountPattern = regexp.MustCompile(`(?i)account number\s*:\s*([A-Za-z0-9-]+)`)
var eqCompanyPattern = regexp.MustCompile(`(?i)company\s*:\s*(.+)$`)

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

func equityPeriod(lines []eqLine) (time.Time, time.Time, bool) {
	for _, l := range lines {
		if m := eqPeriodPattern.FindStringSubmatch(eqLineText(l)); m != nil {
			start, err1 := parseDate(m[1])
			end, err2 := parseDate(m[2])
			if err1 != nil || err2 != nil || start.After(end) {
				return time.Time{}, time.Time{}, false
			}
			return start, end, true
		}
	}
	return time.Time{}, time.Time{}, false
}

func equityHeaderFacts(lines []eqLine) (company, lastFour, currency string) {
	currency = "USD"
	for _, l := range lines {
		text := eqLineText(l)
		if m := eqCompanyPattern.FindStringSubmatch(text); m != nil && company == "" {
			company = strings.TrimSpace(m[1])
		}
		if m := eqAccountPattern.FindStringSubmatch(text); m != nil && lastFour == "" {
			var digits []rune
			for _, r := range m[1] {
				if r >= '0' && r <= '9' {
					digits = append(digits, r)
				}
			}
			if len(digits) > 4 {
				digits = digits[len(digits)-4:]
			}
			lastFour = string(digits)
		}
		low := strings.ToLower(text)
		if strings.Contains(low, "all currencies are in") {
			switch {
			case strings.Contains(low, "us dollars"), strings.Contains(low, "usd"):
				currency = "USD"
			case strings.Contains(low, "canadian dollars"), strings.Contains(low, "cad"):
				currency = "CAD"
			case strings.Contains(low, "euros"), strings.Contains(low, "eur"):
				currency = "EUR"
			case strings.Contains(low, "gbp"), strings.Contains(low, "british pounds"):
				currency = "GBP"
			}
		}
	}
	return company, lastFour, currency
}

func headerColumns(lines []eqLine, i int) (eqColumns, bool) {
	var c eqColumns
	words := slices.Clone(lines[i].words)
	low := strings.ToLower(eqLineText(lines[i]))
	if !strings.Contains(low, "entry") || !strings.Contains(low, "activity") || !strings.Contains(low, "source") || !strings.Contains(low, "cash") {
		return c, false
	}
	// A wrapped header can put "Shares"/"Value" on the next visual line.
	for j := i + 1; j < len(lines) && j <= i+2; j++ {
		next := lines[j]
		if next.page != lines[i].page {
			break
		}
		if len(next.words) == 0 {
			continue
		}
		if eqDateWord.MatchString(next.words[0].text) {
			break
		}
		text := strings.ToLower(eqLineText(next))
		if strings.HasPrefix(text, "stock:") || strings.HasPrefix(text, "all currencies") || strings.Contains(text, "opening value") || strings.Contains(text, "closing value") {
			break
		}
		joined := strings.ToLower(eqLineText(next))
		if strings.ContainsAny(joined, "0123456789$") || strings.HasPrefix(joined, "page ") {
			break
		}
		words = append(words, next.words...)
	}
	find := func(names ...string) float64 {
		for _, name := range names {
			for _, w := range words {
				if strings.ToLower(strings.Trim(w.text, ":")) == name {
					return w.x
				}
			}
		}
		return math.NaN()
	}
	entry := find("entry", "entry date", "date")
	activity := find("activity")
	source := find("source")
	cash := find("cash")
	shares := find("number")
	if math.IsNaN(shares) {
		shares = find("shares")
	}
	price := find("share")
	if math.IsNaN(price) {
		price = find("price")
	}
	book := find("book")
	market := find("market")
	anchors := []float64{entry, activity, source, cash, shares, price, book, market}
	for k, v := range anchors {
		if math.IsNaN(v) {
			return c, false
		}
		if k > 0 && v <= anchors[k-1] {
			return c, false
		}
		c.anchors[k] = v
	}
	return c, true
}

// eqColumnOf places a word in the column whose header starts at or before it.
// Right-aligned numbers start inside their column; a value wider than its
// column can start slightly left of the header, in which case the header lies
// inside the word's own width.
func eqColumnOf(w eqWord, anchors [8]float64) int {
	// A word that starts at its column's header is left aligned there.
	for k, a := range anchors {
		if math.Abs(w.x-a) <= 2 {
			return k
		}
	}
	// A cell wider than its column can start left of its header; the header
	// then lies inside the word.
	for k, a := range anchors {
		if w.x < a-2 && a <= w.xmax {
			return k
		}
	}
	if w.x < anchors[0]-2 {
		nearest, best := 0, math.Abs(w.x-anchors[0])
		for k := 1; k < len(anchors); k++ {
			if d := math.Abs(w.x - anchors[k]); d < best {
				nearest, best = k, d
			}
		}
		return nearest
	}
	col := 0
	for k, a := range anchors {
		if w.x+2 >= a {
			col = k
		} else {
			break
		}
	}
	return col
}

func parseOptEqAmount(s string) (*decimal.Decimal, bool) {
	s = strings.TrimSpace(s)
	if s == "" || s == "-" || s == "--" || s == "—" {
		return nil, true
	}
	upper := strings.ToUpper(s)
	if strings.HasSuffix(upper, " USD") {
		s = strings.TrimSpace(s[:len(s)-4])
	}
	d, err := parseAmount(s)
	if err != nil {
		return nil, false
	}
	return &d, true
}

func parseEquitySections(lines []eqLine) ([]*eqSection, bool) {
	var sections []*eqSection
	var cols eqColumns
	haveCols := false
	var current *eqSection
	var prev *eqActivityRow
	currentClosed := false

	for i := 0; i < len(lines); i++ {
		line := lines[i]
		text := eqLineText(line)
		low := strings.ToLower(text)
		if c, ok := headerColumns(lines, i); ok {
			cols, haveCols = c, true
			prev = nil
			if currentClosed {
				current, currentClosed = nil, false
			}
			continue
		}
		if strings.HasPrefix(low, "stock:") {
			if !haveCols {
				continue
			}
			rest := strings.TrimSpace(text[len("stock:"):])
			sec, ok := newEqSection(rest)
			if !ok {
				return nil, false
			}
			if current != nil && !currentClosed {
				// A page break can repeat the Stock line of the open section.
				if current.isCash == sec.isCash && current.symbol == sec.symbol {
					prev = nil
					continue
				}
				return nil, false
			}
			sections = append(sections, sec)
			current, currentClosed, prev = sec, false, nil
			continue
		}
		if current == nil || currentClosed || !haveCols {
			continue
		}
		if eqDateWord.MatchString(line.words[0].text) {
			row, ok := parseEqActivityRow(line, cols)
			if !ok {
				return nil, false
			}
			act := eqActivityKey(row.activity)
			switch act {
			case "opening value":
				if current.opening != nil || len(current.rows) != 0 {
					return nil, false
				}
				current.opening = row
				prev = nil
			case "closing value":
				if current.closing != nil || current.opening == nil {
					return nil, false
				}
				current.closing = row
				currentClosed = true
				prev = nil
			default:
				if current.opening == nil {
					return nil, false
				}
				current.rows = append(current.rows, row)
				prev = row
			}
			continue
		}
		// A wrapped activity name (e.g. "IRS Nonresident Alien" then
		// "Withholding") belongs to the previous row, never a new row.
		if prev != nil && isEqContinuation(line, cols, text) {
			prev.activity = strings.TrimSpace(prev.activity + " " + text)
		}
	}
	for _, s := range sections {
		if s.opening == nil || s.closing == nil {
			return nil, false
		}
	}
	return sections, true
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
	if strings.HasPrefix(strings.ToLower(rest), "cash") {
		sec.isCash = true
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

func parseEqActivityRow(line eqLine, cols eqColumns) (*eqActivityRow, bool) {
	cells := make([][]string, 8)
	for _, w := range line.words {
		k := eqColumnOf(w, cols.anchors)
		cells[k] = append(cells[k], w.text)
	}
	dateText := strings.TrimSpace(strings.Join(cells[0], " "))
	if !eqDateWord.MatchString(dateText) {
		// Try the first date-shaped word in the entry column.
		found := ""
		for _, w := range line.words {
			if eqColumnOf(w, cols.anchors) == 0 && eqDateWord.MatchString(w.text) {
				found = w.text
				break
			}
		}
		if found == "" {
			return nil, false
		}
		dateText = found
	}
	date, err := parseDate(dateText)
	if err != nil {
		return nil, false
	}
	activity := strings.TrimSpace(strings.Join(cells[1], " "))
	if activity == "" {
		return nil, false
	}
	cash, ok := parseOptEqAmount(strings.Join(cells[3], " "))
	if !ok {
		return nil, false
	}
	shares, ok := parseOptEqAmount(strings.Join(cells[4], " "))
	if !ok {
		return nil, false
	}
	price, ok := parseOptEqAmount(strings.Join(cells[5], " "))
	if !ok {
		return nil, false
	}
	market, ok := parseOptEqAmount(strings.Join(cells[7], " "))
	if !ok {
		return nil, false
	}
	return &eqActivityRow{
		date: date, activity: activity, cash: cash, shares: shares,
		price: price, market: market,
	}, true
}

func isEqContinuation(line eqLine, cols eqColumns, text string) bool {
	low := strings.ToLower(strings.TrimSpace(text))
	if low == "" || len(line.words) > 6 {
		return false
	}
	for _, r := range low {
		if unicode.IsDigit(r) || r == '$' {
			return false
		}
	}
	if line.words[0].x >= cols.anchors[2]-2 {
		return false
	}
	for _, prefix := range []string{
		"all currencies", "page ", "withdrawal on", "proceeds", "gross ", "net proceeds",
		"description", "value", "this ", "stock:", "activity", "entry date", "summary",
		"plan ", "share units", "release", "grant ", "number of", "market price", "quantity",
		"tax information", "total ", "federal tax", "foreign tax", "wire ", "fee ", "state tax",
		"*", "savings plan", "source of money", "settlement date", "delivery method", "reference number",
		"transaction type", "stock", "cash -", "market value",
	} {
		if strings.HasPrefix(low, prefix) {
			return false
		}
	}
	return true
}

func eqAmount(p *decimal.Decimal) decimal.Decimal {
	if p == nil {
		return decimal.Zero
	}
	return *p
}

func reconcileEquitySections(sections []*eqSection) bool {
	transactions := 0
	for _, s := range sections {
		if s.opening == nil || s.closing == nil {
			return false
		}
		openShares, closeShares := eqAmount(s.opening.shares), eqAmount(s.closing.shares)
		openCash, closeCash := eqAmount(s.opening.cash), eqAmount(s.closing.cash)
		if openShares.IsNegative() || closeShares.IsNegative() {
			return false
		}
		sumShares, sumCash := decimal.Zero, decimal.Zero
		for _, r := range s.rows {
			sumShares = sumShares.Add(eqAmount(r.shares))
			sumCash = sumCash.Add(eqAmount(r.cash))
			if !eqAmount(r.shares).IsZero() || !eqAmount(r.cash).IsZero() {
				transactions++
			}
		}
		if !openShares.Add(sumShares).Equal(closeShares) {
			return false
		}
		if !openCash.Add(sumCash).Equal(closeCash) {
			return false
		}
		if s.isCash && (!openShares.IsZero() || !closeShares.IsZero()) {
			return false
		}
		if !s.isCash && closeShares.IsNegative() {
			return false
		}
	}
	return transactions > 0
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

func eqHasTokenPrefix(s string, prefixes ...string) bool {
	for _, tok := range eqTokens(s) {
		for _, p := range prefixes {
			if strings.HasPrefix(tok, p) {
				return true
			}
		}
	}
	return false
}

func eqBuildShareRow(line int, sec *eqSection, row *eqActivityRow, desc string) (ParsedRow, bool) {
	act := eqActivityKey(row.activity)
	shares := eqAmount(row.shares)
	cash := eqAmount(row.cash)
	kind := ""
	switch {
	case eqHasTokenPrefix(act, "reinvest", "buy", "bought", "purchase"):
		if !cash.IsZero() {
			if cash.IsNegative() && shares.IsPositive() {
				kind = "buy"
			} else {
				return ParsedRow{}, false
			}
		} else if shares.IsPositive() {
			// An ESPP or payroll purchase has no account cash movement.
			kind = "transfer"
		} else {
			return ParsedRow{}, false
		}
	case eqHasTokenPrefix(act, "sale", "sold", "sell"):
		if cash.IsPositive() && shares.IsNegative() {
			kind = "sell"
		} else {
			return ParsedRow{}, false
		}
	case eqHasTokenPrefix(act, "release", "vest", "transfer", "deposit", "withdrawal", "issued", "award") ||
		strings.Contains(act, "distribution of shares"):
		kind = "transfer"
	default:
		return ParsedRow{}, false
	}
	symbol := sec.symbol
	name := sec.name
	if name == "" {
		name = symbol
	}
	desc = describeWithAsset(desc, name)
	var r ParsedRow
	switch kind {
	case "buy":
		r = NewRow(line, row.date.Format(time.DateOnly), cash.String(), desc, 1.0)
		r = WithActivity(r, "buy", symbol, "equity", shares.String(), cash.String(), desc)
	case "sell":
		r = NewRow(line, row.date.Format(time.DateOnly), cash.String(), desc, 1.0)
		r = WithActivity(r, "sell", symbol, "equity", shares.String(), cash.String(), desc)
	default:
		r = NewRow(line, row.date.Format(time.DateOnly), shares.String(), desc, 1.0)
		r = WithActivity(r, "transfer", symbol, "equity", shares.String(), "", desc)
	}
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
	periodStart, periodEnd time.Time, company, lastFour, currency string,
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
				continue
			}
			if paired[r] {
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
		Institution:      company,
		AccountType:      "brokerage",
		AccountLastFour:  lastFour,
		Currency:         currency,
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
