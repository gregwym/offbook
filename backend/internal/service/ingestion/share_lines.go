package ingestion

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"
)

// A stock plan statement tells one event several times: a list of releases, a
// page of details for each, and the activity of the shares, which often shows
// only what was left after tax. A long statement is read in parts, so no part
// sees all of them. Readers therefore only report what each line prints, and
// this file decides which lines are the same event and what it books
// (ADR 0057).

// The tables a line can stand in. An activity table runs from an opening to a
// closing, so it can be checked. A list or the details only describe events.
const (
	shareActivity = "activity"
	shareList     = "list"
	shareDetail   = "detail"
)

// sameEventDays is how far apart two tables date one event. An activity table
// prints the posting day, which is some days after the event.
const sameEventDays = 7

// ShareFacts are the figures that a line about shares prints, as text. All are
// empty for a line of an ordinary statement.
type ShareFacts struct {
	Table    string `json:"table,omitempty"`
	Security string `json:"security,omitempty"` // the name, when no ticker is printed
	Released string `json:"released,omitempty"`
	Withheld string `json:"withheld,omitempty"`
	Sold     string `json:"sold,omitempty"`
	Kept     string `json:"kept,omitempty"`
	Proceeds string `json:"proceeds,omitempty"`
	Fees     string `json:"fees,omitempty"`
	PaidOut  string `json:"paid_out,omitempty"`
}

// ShareLine is one printed line about shares.
type ShareLine struct {
	// Row has the day, the text and where it was found.
	Row             ParsedRow
	table, kind, id string
	symbol, name    string
	quantity, cash  *decimal.Decimal
	released, kept  *decimal.Decimal
	withheld, sold  *decimal.Decimal
	proceeds, fees  *decimal.Decimal
	paidOut         *decimal.Decimal
	unread          string
	in              *ShareTable // the activity table it stands in
	told            bool        // it belongs to an event
}

// shareEvent is one release, sale, purchase or transfer with all lines that
// tell it. The first line is the one of the activity table, if there is one.
type shareEvent struct{ lines []*ShareLine }

// shareSale is a sale to book, with the money that its details print.
type shareSale struct {
	event        *shareEvent
	shares       decimal.Decimal
	day          time.Time
	got, paidOut *decimal.Decimal
	// proceeds and fees are the parts of got, when both are printed.
	proceeds, fees *decimal.Decimal
}

// ShareTable is one activity table: what it prints at both ends and how its
// lines move the shares in between.
type ShareTable struct {
	Symbol  string          `json:"symbol"`
	Page    int             `json:"page,omitempty"`
	Opening decimal.Decimal `json:"opening"`
	Change  decimal.Decimal `json:"change"`
	Closing decimal.Decimal `json:"closing"`
	from    time.Time
	to      time.Time
	open    bool
	closed  bool
	lines   int
	upward  bool // the newest line comes first
}

func (t ShareTable) difference() decimal.Decimal { return t.Closing.Sub(t.Opening).Sub(t.Change) }

// NewShareLine reads the figures of a line. ok is false when the line is not
// about shares of a stock plan, so it stays an ordinary row.
func NewShareLine(row ParsedRow, activity, symbol, quantity, cash string, f ShareFacts) (ShareLine, bool) {
	table := strings.ToLower(strings.TrimSpace(f.Table))
	if table == "" && (strings.TrimSpace(f.Security) == "" || strings.TrimSpace(symbol) != "") ||
		strings.TrimSpace(quantity+f.Released+f.Withheld+f.Sold+f.Kept) == "" {
		return ShareLine{}, false
	}
	if table != shareList && table != shareDetail {
		table = shareActivity
	}
	l := ShareLine{Row: row, table: table, symbol: strings.ToUpper(strings.TrimSpace(symbol))}
	name, ticker := securityLabel(f.Security)
	l.name = name
	fillText(&l.symbol, ticker)
	for _, figure := range []struct {
		text string
		to   **decimal.Decimal
	}{
		{quantity, &l.quantity}, {cash, &l.cash}, {f.Released, &l.released}, {f.Withheld, &l.withheld}, {f.Sold, &l.sold},
		{f.Kept, &l.kept}, {f.Proceeds, &l.proceeds}, {f.Fees, &l.fees}, {f.PaidOut, &l.paidOut},
	} {
		if strings.TrimSpace(figure.text) == "" {
			continue
		}
		d, err := parseAmount(figure.text)
		if err != nil {
			l.unread = "Missing or invalid signed quantity"
			continue
		}
		// Only the figures of an activity line have a direction.
		if figure.to != &l.quantity && figure.to != &l.cash {
			d = d.Abs()
		}
		*figure.to = &d
	}
	l.kind = l.kindOf(activity)
	switch l.kind {
	case "sell":
		if l.quantity == nil {
			l.quantity = l.sold
		}
		if l.quantity != nil {
			l.quantity = new(l.quantity.Abs().Neg())
		}
	case "release", "buy":
		if table == shareActivity {
			fill(&l.quantity, l.kept)
			fill(&l.quantity, l.released)
		}
		if l.quantity != nil {
			l.quantity = new(l.quantity.Abs())
		}
	}
	return l, true
}

// TableEnd reports an opening or closing line.
func TableEnd(activity string) bool {
	a := strings.ToLower(strings.TrimSpace(activity))
	return strings.HasPrefix(a, "opening") || strings.HasPrefix(a, "closing")
}

func (l ShareLine) kindOf(activity string) string {
	a := strings.ToLower(strings.TrimSpace(activity))
	switch {
	case strings.HasPrefix(a, "opening"):
		return "opening"
	case strings.HasPrefix(a, "closing"):
		return "closing"
	case l.released != nil || strings.HasPrefix(a, "release") || strings.HasPrefix(a, "vest") || strings.HasPrefix(a, "distribution of shares"):
		return "release"
	}
	if a = activityAlias(a); a == "buy" || a == "sell" {
		return a
	}
	if l.table != shareActivity && l.proceeds != nil {
		return "sell"
	}
	return "transfer"
}

// eventID is the number that a statement gives a release or an order, without
// the words and signs around it: "Release (RB-123)" and "RB123" are the same.
func eventID(s string) string {
	id := ""
	for _, word := range strings.FieldsFunc(strings.ToUpper(s), func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("()[]:,;", r) }) {
		if strings.ContainsFunc(word, unicode.IsDigit) {
			id = strings.Map(func(r rune) rune {
				if unicode.IsLetter(r) || unicode.IsDigit(r) {
					return r
				}
				return -1
			}, word)
		}
	}
	return id
}

func amountOf(d *decimal.Decimal) decimal.Decimal {
	if d == nil {
		return decimal.Zero
	}
	return *d
}

func fill(to **decimal.Decimal, from *decimal.Decimal) {
	if *to == nil {
		*to = from
	}
}

func fillText(to *string, from string) {
	if *to == "" {
		*to = from
	}
}

// shareMerge books the lines of one statement.
type shareMerge struct {
	ext    *Extraction
	lines  []*ShareLine
	events []*shareEvent
	tables []*ShareTable
	rows   []ParsedRow
	// standIn has the names that are used as symbols, because the statement
	// prints no ticker for them.
	standIn map[string]string
	sales   []*shareSale
	// taken are ordinary cash rows, by line, that a sale books with its shares.
	taken map[int]bool
}

// MergeShares adds the events that lines about shares tell to the ordinary
// rows of the statement, each event once.
func (ext *Extraction) MergeShares(lines []ShareLine) {
	if len(lines) == 0 {
		return
	}
	m := &shareMerge{ext: ext, standIn: map[string]string{}, taken: map[int]bool{}}
	known := map[string]bool{}
	for i := range lines {
		l := &lines[i]
		if l.id = eventID(l.Row.Reference); l.id != "" {
			known[l.id] = true
		}
		m.lines = append(m.lines, l)
	}
	for _, l := range m.lines {
		if l.id != "" {
			continue
		}
		named := map[string]bool{}
		for _, word := range strings.Fields(l.Row.Description + " " + l.Row.SourceText) {
			if id := eventID(word); known[id] {
				named[id], l.id = true, id
			}
		}
		if len(named) > 1 {
			l.id = "" // it speaks of several events
		}
	}
	slices.SortStableFunc(m.lines, func(a, b *ShareLine) int { return a.Row.Page - b.Row.Page })
	m.name()
	m.readTables()
	m.pair()
	for _, e := range m.events {
		m.book(e)
	}
	m.bookSales()
	m.reportEnds()

	slices.SortStableFunc(m.rows, func(a, b ParsedRow) int {
		return strings.Compare(a.Date.Format(time.DateOnly)+a.Symbol+a.Reference, b.Date.Format(time.DateOnly)+b.Symbol+b.Reference)
	})
	line := 0
	for _, r := range ext.Rows {
		line = max(line, r.Line)
	}
	for i := range m.rows {
		line++
		m.rows[i].Line = line
		m.rows[i].Reference = "" // several rows tell one release, and a bank numbers it differently
	}
	ext.Rows = append(slices.DeleteFunc(slices.Clone(ext.Rows), func(r ParsedRow) bool { return m.taken[r.Line] }), m.rows...)
}

func (m *shareMerge) note(code string, page int, format string, args ...any) {
	if m.ext.Statement != nil {
		m.ext.Statement.Issues = append(m.ext.Statement.Issues, StatementIssue{Code: code, Page: page, Message: fmt.Sprintf(format, args...)})
	}
}

// assetNameSuffixes are legal forms and share wording that one source prints
// and another leaves out. Words that tell companies apart do not belong here.
var assetNameSuffixes = []string{
	"inc", "incorporated", "corp", "corporation", "co", "company", "ltd", "limited", "plc",
	"class", "common", "stock", "shares",
}

var (
	tickerInParens = regexp.MustCompile(`\(([A-Za-z0-9.\-]{1,32})\)\s*$`)
	cashLabel      = regexp.MustCompile(`(?i)^cash(?:\s*-?\s*\(?[a-z]{3}\)?)?$`)
)

// securityLabel reads a printed "<name> (<ticker>) - <exchange>". Everything
// but the name can be missing. A table of cash names no security.
func securityLabel(label string) (name, ticker string) {
	label = strings.TrimSpace(label)
	if cashLabel.MatchString(label) {
		return "", ""
	}
	name, _, _ = strings.Cut(label, " - ")
	name = strings.TrimSpace(name)
	if m := tickerInParens.FindStringSubmatch(name); m != nil {
		if short := strings.TrimSpace(strings.TrimSuffix(name, m[0])); short != "" {
			return short, strings.ToUpper(m[1])
		}
	}
	return name, ""
}

// NamesSecurity tells the table of a security from a table of cash.
func NamesSecurity(label string) bool {
	name, ticker := securityLabel(label)
	return name+ticker != ""
}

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

// AssetNameKey is a security's name without such words.
func AssetNameKey(s string) string {
	fields := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(fields) > 1 && fields[0] == "the" {
		fields = fields[1:]
	}
	for len(fields) > 1 && slices.Contains(assetNameSuffixes, fields[len(fields)-1]) {
		fields = fields[:len(fields)-1]
	}
	return strings.Join(fields, " ")
}

// name gives every line the symbol of its security: the printed ticker, or the
// one that the holdings of the same statement print next to that name. The name
// stands in for a ticker that the statement does not print at all.
func (m *shareMerge) name() {
	held := slices.DeleteFunc(slices.Clone(m.ext.Positions), func(p ParsedPosition) bool { return !p.Valid() })
	symbols, printed := map[string]string{}, map[string]string{} // by name
	closing := map[string]decimal.Decimal{}
	var names []string
	for _, l := range m.lines {
		if l.symbol == "" && l.name != "" {
			key := AssetNameKey(l.name)
			if !slices.Contains(names, key) {
				names = append(names, key)
				symbols[key], printed[key] = SymbolFromName(l.name), l.name
			}
			if l.kind == "closing" {
				closing[key] = closing[key].Add(amountOf(l.quantity))
			}
		}
	}
	used := map[string]bool{}
	for _, l := range m.lines {
		used[l.symbol] = true
	}
	find := func(key string, same func(ParsedPosition) bool) bool {
		found := map[string]bool{}
		symbol := ""
		for _, p := range held {
			if same(p) {
				found[p.Symbol], symbol = true, p.Symbol
			}
		}
		if len(found) != 1 {
			return false
		}
		symbols[key], used[symbol] = symbol, true
		return true
	}
	var left []string
	for _, key := range names {
		if !find(key, func(p ParsedPosition) bool {
			return AssetNameKey(p.Name) == key || strings.EqualFold(p.Symbol, symbols[key])
		}) && !find(key, func(p ParsedPosition) bool {
			name := AssetNameKey(p.Name)
			return name != "" && (strings.HasPrefix(name, key+" ") || strings.HasPrefix(key, name+" "))
		}) {
			left = append(left, key)
		}
	}
	// A name that is written in another way still closes at the shares held.
	for _, key := range left {
		shares, ok := closing[key]
		alone := !slices.ContainsFunc(left, func(k string) bool { return k != key && closing[k].Equal(shares) })
		if ok && alone {
			find(key, func(p ParsedPosition) bool { return !used[p.Symbol] && p.Quantity.Equal(shares) })
		}
	}
	for _, key := range names {
		symbol := symbols[key]
		if !slices.ContainsFunc(m.lines, func(l *ShareLine) bool { return l.symbol == symbol }) &&
			!slices.ContainsFunc(held, func(p ParsedPosition) bool { return p.Symbol == symbol && SymbolFromName(p.Name) != symbol }) {
			m.standIn[symbol] = printed[key]
		}
	}
	all := map[string]bool{}
	for _, l := range m.lines {
		if l.symbol == "" && l.name != "" {
			l.symbol = symbols[AssetNameKey(l.name)]
		}
		if l.symbol != "" {
			all[l.symbol] = true
		}
	}
	if len(all) == 0 {
		for _, p := range held {
			all[p.Symbol] = true
		}
	}
	// A table can leave out the name when the statement is about one security,
	// or when it goes on from the page before.
	running := ""
	for _, l := range m.lines {
		for symbol := range all {
			if len(all) == 1 {
				l.symbol = symbol
			}
		}
		if l.table == shareActivity {
			fillText(&l.symbol, running)
			running = l.symbol
		}
	}
}

// readTables finds where each activity table starts and ends. A table can run
// over several pages, and it can list the newest line first.
func (m *shareMerge) readTables() {
	current := map[string]*ShareTable{}
	for _, l := range m.lines {
		if l.table != shareActivity {
			continue
		}
		end := l.kind == "opening" || l.kind == "closing"
		if end && l.quantity == nil {
			l.unread = "Missing or invalid signed quantity"
			m.failed(l)
			continue
		}
		t := current[l.symbol]
		if t == nil || t.open && t.closed || t.closed && !t.upward && t.lines > 0 ||
			l.kind == "opening" && (t.open || t.lines > 0 && !t.closed) || l.kind == "closing" && t.closed {
			t = &ShareTable{Symbol: l.symbol, Page: l.Row.Page}
			current[l.symbol], m.tables = t, append(m.tables, t)
		}
		l.in = t
		switch l.kind {
		case "opening":
			t.Opening, t.from, t.open = *l.quantity, l.Row.Date, true
		case "closing":
			t.Closing, t.to, t.closed, t.upward = *l.quantity, l.Row.Date, true, t.lines == 0 && !t.open
		default:
			t.lines++
			t.Change = t.Change.Add(amountOf(l.quantity))
		}
	}
	// Next to a table that runs to a closing, one without any end is a list,
	// whatever the reader took it for.
	m.tables = slices.DeleteFunc(m.tables, func(t *ShareTable) bool {
		if t.open || t.closed || !m.checked(t.Symbol) {
			return false
		}
		for _, l := range m.lines {
			if l.in == t {
				l.table, l.in = shareList, nil
			}
		}
		return true
	})
}

// failed keeps a line that could not be read in the preview.
func (m *shareMerge) failed(l *ShareLine) {
	r := l.Row
	r.Symbol, r.Err = l.symbol, l.unread
	m.rows = append(m.rows, r)
}

// checked: a table that prints its closing lists the shares of this security.
func (m *shareMerge) checked(symbol string) bool {
	return slices.ContainsFunc(m.tables, func(t *ShareTable) bool { return t.Symbol == symbol && t.closed })
}

// tells reports whether a line of this table already tells this about the event.
func (e *shareEvent) tells(table, kind string) bool {
	return slices.ContainsFunc(e.lines, func(l *ShareLine) bool { return l.table == table && l.kind == kind })
}

// posted reports whether the activity table lists the event.
func (e *shareEvent) posted() bool { return e.lines[0].table == shareActivity }

func (e *shareEvent) id() string {
	for _, l := range e.lines {
		if l.id != "" {
			return l.id
		}
	}
	return ""
}

func daysApart(a, b time.Time) int {
	if a.IsZero() || b.IsZero() {
		return sameEventDays // it does not say
	}
	d := int(a.Sub(b).Hours() / 24)
	return max(d, -d)
}

// pair puts the lines that tell the same event together. Numbers decide first.
// Lines without one are the same event when two different tables have as many
// shares within some days, each line once. Two releases with numbers of their
// own always stay two.
func (m *shareMerge) pair() {
	releases := map[string]*shareEvent{}
	join := func(l *ShareLine, e *shareEvent) {
		if l.kind == "sell" && e.lines[0].kind == "release" {
			fill(&l.sold, new(amountOf(l.quantity).Abs()))
			l.quantity = nil
		}
		e.lines, l.told = append(e.lines, l), true
		if l.kind == "release" && l.id != "" {
			releases[l.id] = e
		}
	}
	tell := func(l *ShareLine) {
		if e := releases[l.id]; e != nil && l.kind != "buy" {
			join(l, e)
			return
		}
		e := &shareEvent{lines: []*ShareLine{l}}
		l.told = true
		if l.kind == "release" && l.id != "" {
			releases[l.id] = e
		}
		m.events = append(m.events, e)
	}
	for _, l := range m.lines {
		if l.table == shareActivity && l.kind != "opening" && l.kind != "closing" {
			tell(l)
		}
	}
	// A payment can belong to a release, so the releases go first.
	for _, step := range []struct {
		release bool
		table   string
	}{{true, shareDetail}, {true, shareList}, {false, shareDetail}, {false, shareList}} {
		var lines []*ShareLine
		for _, l := range m.lines {
			if l.table != step.table || (l.kind == "release") != step.release || l.kind == "opening" || l.kind == "closing" {
				continue
			}
			if l.id != "" && releases[l.id] != nil && l.kind != "buy" {
				tell(l)
			} else {
				lines = append(lines, l)
			}
		}
		// Only a line and an event that fit nothing else are the same for sure.
		// A common number decides first, then the shares and the days.
		var fits map[*ShareLine][]*shareEvent
		for _, numbered := range []bool{true, false} {
			fits = map[*ShareLine][]*shareEvent{}
			lineOf := map[*shareEvent]int{}
			for _, l := range lines {
				for _, e := range m.events {
					byID := l.id != "" && l.id == e.id()
					if l.told || e.tells(l.table, l.kind) || numbered && !byID || !byID && daysApart(l.Row.Date, e.lines[0].Row.Date) > sameEventDays || !same(l, e) {
						continue
					}
					fits[l] = append(fits[l], e)
					lineOf[e]++
				}
			}
			for _, l := range lines {
				if len(fits[l]) == 1 && lineOf[fits[l][0]] == 1 {
					join(l, fits[l][0])
				}
			}
		}
		for _, l := range lines {
			if l.told {
				continue
			}
			what := fmt.Sprintf("%s of %s shares on %s", map[string]string{"sell": "sale", "buy": "purchase", "release": "release", "transfer": "transfer"}[l.kind], amountOf(l.left()).Abs(), l.Row.Date.Format(time.DateOnly))
			listed := m.checked(l.symbol)
			switch {
			case len(fits[l]) > 0 && listed:
				m.note("not_counted", l.Row.Page, "The details of a %s fit more than one line of the statement, so they were not used. The activity table was booked as it stands.", what)
			case len(fits[l]) > 0:
				m.note("unclear", l.Row.Page, "A %s can be the same as more than one other line, so it was booked on its own. Check that it is not there twice.", what)
				tell(l)
			case !step.release && listed:
				// The activity table lists what moved. Only a release can be
				// missing there, when nothing of it was kept.
				m.note("not_counted", l.Row.Page, "A %s is not in the activity table, so it was not counted.", what)
			default:
				tell(l)
			}
		}
	}
}

// same reports whether a line can tell an event that another table lists.
func same(l *ShareLine, e *shareEvent) bool {
	base := e.lines[0]
	if l.symbol != base.symbol && l.symbol != "" && base.symbol != "" {
		return false
	}
	if id := e.id(); l.id != "" && id != "" && l.id != id {
		return false // two numbers are two events, whatever else is equal
	}
	if l.kind == "sell" && base.kind == "release" {
		// All of a release can be sold at once, and the payment tells it again.
		r := e.release()
		return !e.posted() && r.sold != nil && l.quantity != nil && r.sold.Equal(l.quantity.Abs())
	}
	if l.kind != base.kind {
		return false
	}
	if l.kind != "release" {
		return l.quantity != nil && base.quantity != nil && l.quantity.Equal(*base.quantity)
	}
	if l.id != "" && l.id == e.id() {
		return true
	}
	a, b := l.left(), base.left()
	return a != nil && b != nil && a.Equal(*b)
}

// left are the shares of a release that stayed in the account.
func (l ShareLine) left() *decimal.Decimal {
	if l.quantity != nil {
		return l.quantity
	}
	if l.kept == nil && l.released != nil {
		return new(l.released.Sub(amountOf(l.withheld)).Sub(amountOf(l.sold)))
	}
	return l.kept
}

// release joins what the lines of an event say. The details go before a list.
func (e *shareEvent) release() ShareLine {
	var r ShareLine
	for _, table := range []string{shareDetail, shareList, shareActivity} {
		for _, l := range e.lines {
			if l.table != table {
				continue
			}
			for _, f := range [][2]**decimal.Decimal{{&r.released, &l.released}, {&r.withheld, &l.withheld}, {&r.sold, &l.sold}, {&r.kept, &l.kept},
				{&r.proceeds, &l.proceeds}, {&r.fees, &l.fees}, {&r.paidOut, &l.paidOut}} {
				fill(f[0], *f[1])
			}
			if table != shareActivity {
				fill(&r.quantity, l.quantity)
			}
		}
	}
	return r
}

// book writes the rows of an event.
func (m *shareMerge) book(e *shareEvent) {
	base := e.lines[0]
	for _, l := range e.lines {
		if l.unread != "" {
			m.failed(l)
			return
		}
	}
	if base.quantity == nil && (base.kind != "release" || e.posted()) {
		base.unread = "Missing or invalid signed quantity"
		m.failed(base)
		return
	}
	facts := e.release()
	if base.kind != "release" {
		if facts.proceeds == nil && facts.paidOut == nil && base.cash != nil && base.cash.Sign() == -base.quantity.Sign() {
			m.add(e, base.kind, *base.quantity, base.cash, base.Row.Date) // the table has the money itself
		} else if base.kind == "sell" {
			m.sell(e, *base.quantity, facts, base.Row.Date)
		} else {
			m.add(e, "transfer", *base.quantity, nil, base.Row.Date)
		}
		return
	}

	day := base.Row.Date
	for _, l := range e.lines {
		if l.table != shareActivity && l.kind == "release" && !l.Row.Date.IsZero() {
			day = l.Row.Date // when it happened, not when it was posted
			break
		}
	}
	kept, table := facts.kept, base.in
	if kept == nil {
		kept = facts.quantity
	}
	if table != nil {
		if table.open && day.Before(table.from) {
			day = base.Row.Date // its opening does not have these shares yet
		}
		var total decimal.Decimal
		for _, l := range e.lines {
			if l.table == shareActivity {
				total = total.Add(amountOf(l.quantity))
			}
		}
		kept = &total
	}
	gross := facts.released
	if gross == nil {
		if kept == nil {
			base.unread = "Missing or invalid signed quantity"
			m.failed(base)
		} else if !kept.IsZero() {
			m.add(e, "release", *kept, nil, day)
		}
		return
	}
	// One figure that is not printed follows from the others.
	if kept != nil {
		if rest := gross.Sub(amountOf(facts.withheld)).Sub(amountOf(facts.sold)).Sub(*kept); rest.IsPositive() {
			if facts.withheld == nil {
				facts.withheld = &rest
			} else if facts.sold == nil {
				facts.sold = &rest
			}
		}
	}
	// The shares that are left are after tax and after the sale. The activity
	// table can also list the sale, or the tax too, on lines of their own.
	withheld, sold := amountOf(facts.withheld), amountOf(facts.sold)
	afterTax := gross.Sub(withheld)
	switch left := afterTax.Sub(sold); {
	case kept == nil || kept.Equal(left):
	case kept.Equal(afterTax):
		if table != nil {
			sold = decimal.Zero
		}
	case table != nil && kept.Equal(*gross):
		withheld, sold = decimal.Zero, decimal.Zero
	default:
		m.note("unbalanced", base.Row.Page, "Release %s: %s released, %s withheld and %s sold leave %s shares, but the statement shows %s. It was booked as %s.",
			e.id(), gross, withheld, sold, left, kept, kept)
		m.add(e, "release", *kept, nil, day)
		return
	}
	m.add(e, "release", *gross, nil, day)
	if !withheld.IsZero() {
		m.add(e, "withheld", withheld.Neg(), nil, day)
	}
	if !sold.IsZero() {
		m.sell(e, sold.Neg(), facts, day)
	}
}

// sell books a sale with the money that the statement prints for it. What was
// paid out at once leaves the account again.
func (m *shareMerge) sell(e *shareEvent, shares decimal.Decimal, facts ShareLine, day time.Time) {
	s := &shareSale{event: e, shares: shares, day: day, got: facts.paidOut}
	if facts.proceeds != nil && (facts.fees != nil || s.got == nil) {
		s.got = new(facts.proceeds.Sub(amountOf(facts.fees)))
	}
	if s.got == nil || !s.got.IsPositive() {
		s.got = nil
	} else {
		if facts.paidOut != nil && facts.paidOut.IsPositive() {
			s.paidOut = facts.paidOut
		}
		if facts.proceeds != nil && facts.fees != nil && !facts.fees.IsZero() {
			s.proceeds, s.fees = facts.proceeds, new(facts.fees.Neg())
		}
	}
	m.sales = append(m.sales, s)
}

// bookSales books the sales with their money. A table of cash can list the same
// money, as one line or before the fees. It is the same only when everything
// that the sale prints is there, and no line of it fits anything else.
func (m *shareMerge) bookSales() {
	// near are the cash rows of this amount around a sale, by line.
	near := func(s *shareSale, amount decimal.Decimal) []int {
		var lines []int
		for _, r := range m.ext.Rows {
			id := eventID(r.Reference)
			if r.Valid() && !r.Report() && r.Symbol == "" && r.Amount.Equal(amount) && daysApart(r.Date, s.day) <= sameEventDays &&
				(id == "" || s.event.id() == "" || id == s.event.id()) {
				lines = append(lines, r.Line)
			}
		}
		return lines
	}
	// ways are the lines that a sale can stand in, for each way to print it. A
	// way that misses a line is none.
	ways := func(s *shareSale) (out [][][]int) {
		if s.got == nil {
			return nil
		}
		for _, amounts := range [][]*decimal.Decimal{{s.got}, {s.proceeds, s.fees}} {
			var way [][]int
			for _, a := range amounts {
				if a != nil {
					way = append(way, near(s, *a))
				}
			}
			if s.paidOut != nil {
				way = append(way, near(s, s.paidOut.Neg()))
			}
			if amounts[0] != nil && !slices.ContainsFunc(way, func(lines []int) bool { return len(lines) == 0 }) {
				out = append(out, way)
			}
		}
		return out
	}
	claims := map[int]int{}
	found := make([][][][]int, len(m.sales))
	for i, s := range m.sales {
		found[i] = ways(s)
		mine := map[int]bool{}
		for _, way := range found[i] {
			for _, lines := range way {
				for _, line := range lines {
					mine[line] = true
				}
			}
		}
		for line := range mine {
			claims[line]++
		}
	}
	for i, s := range m.sales {
		if len(found[i]) == 0 {
			m.add(s.event, "sell", s.shares, s.got, s.day)
			if s.paidOut != nil {
				m.add(s.event, "paid out", s.paidOut.Neg(), nil, s.day)
			}
			continue
		}
		way := found[i][0]
		if len(found[i]) > 1 || slices.ContainsFunc(way, func(lines []int) bool { return len(lines) > 1 || claims[lines[0]] > 1 }) {
			m.note("unclear", s.event.lines[0].Row.Page, "The money of a sale of %s shares on %s fits more than one line of cash, so the sale was booked without it. The lines of cash were booked as they stand.",
				s.shares.Abs(), s.day.Format(time.DateOnly))
			m.add(s.event, "sell", s.shares, nil, s.day)
			continue
		}
		if s.paidOut != nil {
			way = way[:len(way)-1] // stays in the statement's own words
		}
		for _, lines := range way {
			m.taken[lines[0]] = true
		}
		m.add(s.event, "sell", s.shares, s.got, s.day)
	}
}

func (m *shareMerge) add(e *shareEvent, kind string, amount decimal.Decimal, cash *decimal.Decimal, day time.Time) {
	base := e.lines[0]
	from := base
	for _, l := range e.lines {
		if l.table == shareDetail && kind != "sell" || l.proceeds != nil && kind == "paid out" {
			from = l
		}
	}
	if day.IsZero() {
		day = from.Row.Date
	}
	what := map[string]string{"withheld": "Shares withheld for tax", "release": "Release", "paid out": "Sale proceeds paid out"}[kind]
	if kind == "sell" && base.kind == "release" {
		what = "Shares sold at release"
	}
	if what == "" {
		what = strings.TrimSpace(base.Row.Description)
	}
	if id := e.id(); base.kind == "release" && !strings.Contains(strings.ToUpper(what), id) {
		what += " (" + id + ")"
	}
	name := base.name
	if name == "" {
		name = base.symbol
	}
	what = describeWithAsset(what, name)
	r := from.Row
	r.Date, r.Err, r.Amount, r.Description, r.BalanceAfter = day, "", amount, what, ""
	if base.table == shareActivity && !base.Row.Date.Equal(day) {
		r.PostedDate = base.Row.Date
	}
	for _, l := range e.lines {
		r.Confidence = min(r.Confidence, l.Row.Confidence)
	}
	r.Reference = e.id()
	if day.IsZero() {
		r.Err = "unparseable date"
		m.rows = append(m.rows, r)
		return
	}
	if kind == "paid out" {
		m.rows = append(m.rows, WithActivity(r, "withdrawal", "", "", "", amount.String(), what))
		return
	}
	money, activity := "", "transfer"
	if cash != nil {
		money = cash.String()
		activity = kind
	}
	r = WithActivity(r, activity, base.symbol, "equity", amount.String(), money, what)
	r.Security = m.standIn[base.symbol]
	m.rows = append(m.rows, r)
}

// reportEnds adds what the activity tables of a security print at both ends
// together, and the holding if the statement lists none.
func (m *shareMerge) reportEnds() {
	// The table of a security can hold cash too, next to the table of cash.
	for _, l := range m.lines {
		if (l.kind == "opening" || l.kind == "closing") && l.cash != nil {
			for i := range m.ext.Rows {
				if r := &m.ext.Rows[i]; r.Activity == l.kind && r.Symbol == "" {
					r.Amount = r.Amount.Add(*l.cash)
					break
				}
			}
		}
	}
	var symbols []string
	for _, t := range m.tables {
		if t.closed && !slices.Contains(symbols, t.Symbol) {
			symbols = append(symbols, t.Symbol)
		}
	}
	for _, symbol := range symbols {
		var opening, closing decimal.Decimal
		var from, to time.Time
		printed, name := true, ""
		for _, l := range m.lines {
			if l.symbol == symbol && name == "" {
				name = l.name
			}
			if l.symbol == symbol && l.table == shareActivity && (from.IsZero() || l.Row.Date.Before(from)) && !l.Row.Date.IsZero() {
				from = l.Row.Date
			}
		}
		page := 0
		for _, t := range m.tables {
			if t.Symbol != symbol {
				continue
			}
			page = max(page, t.Page)
			opening, closing = opening.Add(t.Opening), closing.Add(t.Closing)
			if t.to.After(to) {
				to = t.to
			}
			// A table without an opening started empty, if it adds up that way.
			printed = printed && t.closed && (t.open || t.difference().IsZero())
			if m.ext.Statement != nil {
				m.ext.Statement.ShareTables = append(m.ext.Statement.ShareTables, *t)
			}
		}
		if symbol == "" {
			continue
		}
		end := func(activity, text string, day time.Time, shares decimal.Decimal) {
			m.rows = append(m.rows, ParsedRow{Activity: activity, Symbol: symbol, Security: m.standIn[symbol], AssetKind: "equity", Date: day, Amount: shares,
				Description: text + " " + symbol, Confidence: 1, Page: page})
		}
		if printed {
			end("opening", "Opening shares", from, opening)
		}
		end("closing", "Closing shares", to, closing)
		if !slices.ContainsFunc(m.ext.Positions, func(p ParsedPosition) bool { return p.Symbol == symbol }) {
			m.ext.Positions = append(m.ext.Positions, NewPosition(len(m.ext.Positions)+1, symbol, name, "equity", closing.String(), "", "", "", to, 1))
		}
	}
}

// checkShares compares every activity table with its own ends, the booked rows
// with all tables of a security, and the tables with the holdings. cash is
// compared the same way when the statement prints both ends.
func checkShares(ext *Extraction, note func(page int, format string, args ...any)) {
	var symbols []string
	for _, t := range ext.Statement.ShareTables {
		if d := t.difference(); !d.IsZero() {
			note(t.Page, "The activity table of %s goes from %s to %s shares, but its lines add up to %s: a difference of %s shares.", t.Symbol, t.Opening, t.Closing, t.Change, d)
		}
		if !slices.Contains(symbols, t.Symbol) {
			symbols = append(symbols, t.Symbol)
		}
	}
	for _, symbol := range append(symbols, "") {
		var opening, closing, moved decimal.Decimal
		opened, closed := false, false
		for _, r := range ext.Rows {
			if !r.Valid() {
				continue
			}
			if symbol == "" && r.Cash != nil {
				moved = moved.Add(*r.Cash)
			}
			if r.Symbol != symbol {
				continue
			}
			switch {
			case r.Activity == "opening":
				opening, opened = opening.Add(r.Amount), true
			case r.Activity == "closing":
				closing, closed = closing.Add(r.Amount), true
			case !r.Report():
				moved = moved.Add(r.Amount)
			}
		}
		what := "cash"
		if symbol != "" {
			what = symbol + " shares"
			// Each table was compared above, so this is about the rows that no
			// table lists.
			for _, t := range ext.Statement.ShareTables {
				if t.Symbol == symbol {
					closing = closing.Add(t.difference().Neg())
				}
			}
		}
		if d := closing.Sub(opening).Sub(moved); opened && closed && !d.IsZero() {
			note(0, "The statement goes from %s to %s %s, but the entries to book add up to %s: a difference of %s.", opening, closing, what, moved, d)
		}
	}
	for _, symbol := range symbols {
		var tables, held decimal.Decimal
		listed := false
		for _, t := range ext.Statement.ShareTables {
			if t.Symbol == symbol {
				tables = tables.Add(t.Closing)
			}
		}
		for _, p := range ext.Positions {
			if p.Valid() && p.Symbol == symbol {
				held, listed = held.Add(p.Quantity), true
			}
		}
		if listed && !held.Equal(tables) {
			note(0, "The activity tables of %s close at %s shares together, but the holdings list %s: a difference of %s shares.", symbol, tables, held, held.Sub(tables))
		}
	}
}
