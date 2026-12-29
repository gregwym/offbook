package ingestion

import (
	"fmt"
	"hash/crc32"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/shopspring/decimal"
)

// ParsedPosition is one holding line an extractor read from a brokerage
// statement (#375). Like ParsedRow, every field is re-parsed deterministically
// from the model's raw strings: AI proposes, deterministic code admits. A
// failed parse sets Err and the position is excluded from reconciliation.
type ParsedPosition struct {
	Line   int    `json:"line"`
	Symbol string `json:"symbol"`
	Name   string `json:"name,omitempty"`
	// Security is the name that Symbol was made from, when the statement prints
	// no ticker.
	Security  string `json:"security,omitempty"`
	AssetKind string `json:"asset_kind"` // equity | fund | crypto | bond | other
	// Quantity is the units held per the statement (exact decimal).
	Quantity decimal.Decimal `json:"quantity"`
	// Opening is the units held at the start of the period, when printed.
	Opening *decimal.Decimal `json:"opening,omitempty"`
	// Price and Value are informational (preview only); they never feed the
	// ledger — quantities are facts, valuations derive from positions × prices.
	Price      *decimal.Decimal `json:"price,omitempty"`
	Value      *decimal.Decimal `json:"value,omitempty"`
	AsOf       time.Time        `json:"as_of"`
	Confidence float64          `json:"confidence"`
	Err        string           `json:"err,omitempty"`
}

// Valid reports whether the position parsed cleanly.
func (p ParsedPosition) Valid() bool { return p.Err == "" }

// assetNameSuffixes are legal forms and share wording that one source prints
// and another leaves out. Words that tell companies apart do not belong here.
var assetNameSuffixes = []string{
	"inc", "incorporated", "corp", "corporation", "co", "company", "ltd", "limited", "plc",
	"class", "common", "stock", "shares",
}

// NameWords are the words of a name in small letters, without punctuation.
func NameWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// AssetNameKey is a security's name without such words.
func AssetNameKey(s string) string {
	fields := NameWords(s)
	if len(fields) > 1 && fields[0] == "the" {
		fields = fields[1:]
	}
	for len(fields) > 1 && slices.Contains(assetNameSuffixes, fields[len(fields)-1]) {
		fields = fields[:len(fields)-1]
	}
	return strings.Join(fields, " ")
}

var writtenName = regexp.MustCompile(`\s|\p{Lu}.*\p{Ll}\p{Ll}`)

// PrintedSecurity reads what a statement prints for a security: a ticker, or
// its name when it prints no ticker. Then symbol only stands in for the ticker
// until the account tells which asset it is.
func PrintedSecurity(printed, kind string) (symbol, name string) {
	printed = strings.TrimSpace(printed)
	if strings.EqualFold(strings.TrimSpace(kind), "crypto") || !writtenName.MatchString(printed) {
		return printed, ""
	}
	return SymbolFromName(printed), printed
}

// SymbolFromName keeps every word, so it cannot pass for the ticker of another
// company, and no two long names get the same one.
func SymbolFromName(name string) string {
	words := strings.FieldsFunc(strings.ToUpper(name), func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("|,;:()[]", r) })
	symbol := strings.Join(words, "-")
	if len(symbol) <= 32 {
		return symbol
	}
	return fmt.Sprintf("%s-%08x", strings.ToValidUTF8(symbol[:23], ""), crc32.ChecksumIEEE([]byte(symbol)))
}

var validPositionKinds = map[string]bool{
	"equity": true, "fund": true, "crypto": true, "bond": true, "other": true,
}

// NewPosition validates an AI-proposed holding. asOfDefault (the statement
// date) is used when the line carries none. Zero quantities are admitted (a
// fully sold position the statement still lists reconciles the fold to 0);
// negative quantities are rejected (shorts are out of scope).
func NewPosition(line int, symbol, name, kind, qty, price, value, asOf string, asOfDefault time.Time, confidence float64) ParsedPosition {
	p := ParsedPosition{
		Line:       line,
		Symbol:     strings.ToUpper(strings.TrimSpace(symbol)),
		Name:       strings.TrimSpace(name),
		AssetKind:  strings.ToLower(strings.TrimSpace(kind)),
		Confidence: confidence,
	}
	if p.Symbol == "" || len(p.Symbol) > 32 || strings.ContainsAny(p.Symbol, " \t\n|") {
		p.Err = fmt.Sprintf("invalid symbol %q", symbol)
		return p
	}
	if !validPositionKinds[p.AssetKind] {
		p.AssetKind = "equity"
	}
	q, err := parseBareAmount(qty)
	if err != nil {
		p.Err = fmt.Sprintf("unparseable quantity %q", qty)
		return p
	}
	if q.IsNegative() {
		p.Err = "negative quantity"
		return p
	}
	p.Quantity = q
	if strings.TrimSpace(price) != "" {
		if d, err := parseBareAmount(price); err == nil && !d.IsNegative() {
			p.Price = &d
		}
	}
	if strings.TrimSpace(value) != "" {
		if d, err := parseBareAmount(value); err == nil {
			p.Value = &d
		}
	}
	p.AsOf = asOfDefault
	if strings.TrimSpace(asOf) != "" {
		d, err := parseDate(asOf)
		if err != nil {
			p.Err = fmt.Sprintf("unparseable as-of date %q", asOf)
			return p
		}
		p.AsOf = d
	}
	if p.AsOf.IsZero() {
		p.Err = "missing as-of date"
	}
	return p
}

// ParseClosingBalance validates the statement closing balance and its date.
// Returns ok=false when the balance is blank/unparseable (treated as absent,
// never fatal: the transaction rows stay importable).
func ParseClosingBalance(balance, asOf string) (bal decimal.Decimal, at time.Time, ok bool) {
	if strings.TrimSpace(balance) == "" {
		return decimal.Zero, time.Time{}, false
	}
	b, err := parseBareAmount(balance)
	if err != nil {
		return decimal.Zero, time.Time{}, false
	}
	t, err := parseDate(asOf)
	if err != nil {
		return decimal.Zero, time.Time{}, false
	}
	return b, t, true
}

// ParseStatementDate parses an extractor-proposed statement date; ok=false on
// blank/unparseable input.
func ParseStatementDate(s string) (time.Time, bool) {
	t, err := parseDate(s)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}
