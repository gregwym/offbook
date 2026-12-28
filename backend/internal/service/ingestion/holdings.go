package ingestion

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// ErrSeveralAccounts: a holdings file mixes accounts, and an import goes into
// one of them.
var ErrSeveralAccounts = errors.New("this file has more than one list of holdings, usually one per account; export one account at a time")

var (
	holdingSymbol  = []string{"symbol", "ticker", "ticker symbol", "asset"}
	holdingUnits   = []string{"quantity", "qty", "qty (quantity)", "shares", "units"}
	holdingPrice   = []string{"price", "last price", "last price $", "share price", "current price"}
	holdingValue   = []string{"market value", "mkt val (market value)", "current value", "total value", "value", "value $"}
	holdingName    = []string{"name", "security name", "investment name", "description", "security description"}
	holdingKind    = []string{"asset kind", "asset_kind", "asset type", "security type", "type"}
	holdingAsOf    = []string{"as of", "as of date", "as-of date", "as_of"}
	holdingAccount = []string{"account number", "account", "account name"}
)

// accountNumber is how exports name an account in a title, such as
// "Roth IRA ...456" or "Account Number: X12345678".
var accountNumber = regexp.MustCompile(`(?i)(?:\.{3}|…|[x*]{2,}|\baccount(?: number| no| ending in)?[\s#:.*]+)-?([a-z]?\d{3,})\b`)

// accountTitle is a line that names an account without a number, such as
// "Account: Taxable" or "Roth IRA". "Individual Stocks" is not one.
var accountTitle = regexp.MustCompile(`(?i)\b(account|brokerage|ira|401\(?k|403\(?b|hsa|529|utma|ugma|taxable)\b|^(individual|joint|trust|custodial)$`)

// movement marks a header that belongs to activity: a list of holdings has no
// day or action of its own on a line.
var movement = regexp.MustCompile(`\b(date|time|timestamp|action|activity|transaction|side|fees?|commission)\b`)

type holdingColumns struct{ symbol, units, price, value, name, kind, asOf, account int }

// holdingsHeader reads a header that names symbols and units but nothing that
// happened to them.
func holdingsHeader(fields []string) (holdingColumns, bool) {
	column := func(names []string) int {
		for _, name := range names {
			if i := slices.IndexFunc(fields, func(f string) bool { return strings.EqualFold(f, name) }); i >= 0 {
				return i
			}
		}
		return -1
	}
	c := holdingColumns{
		symbol: column(holdingSymbol), units: column(holdingUnits), price: column(holdingPrice), value: column(holdingValue),
		name: column(holdingName), kind: column(holdingKind), asOf: column(holdingAsOf), account: column(holdingAccount),
	}
	if c.symbol < 0 || c.units < 0 {
		return c, false
	}
	for i, f := range fields {
		if i != c.asOf && movement.MatchString(strings.ToLower(f)) {
			return c, false
		}
	}
	return c, true
}

// readHoldings reads an export of what an account held on one day (#720). ok is
// false when the file is something else. Market values never become money: only
// a cash line states cash. Lines without a day of their own take the
// latest one on another line, else the one the file mentions around the table,
// or else today.
func readHoldings(data []byte, today time.Time) (ext *Extraction, ok bool, err error) {
	input := bufio.NewReader(bytes.NewReader(data))
	if prefix, _ := input.Peek(3); string(prefix) == "\uFEFF" {
		_, _ = input.Discard(3)
	}
	cr := csv.NewReader(input)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true

	var c holdingColumns
	var header []string
	var positions []ParsedPosition
	var cash []ParsedRow
	var accounts []string
	title, held := "", false      // the account named last, and whether a holding was read
	next, several := false, false // the file went on to another account
	day := time.Time{}
	account := func(name string) {
		if name != "" && !slices.Contains(accounts, name) {
			accounts = append(accounts, name)
		}
	}
	numbered := false // title is an account number
	mention := func(fields []string) {
		text := strings.ToLower(strings.TrimSpace(strings.Join(fields, " ")))
		name, number := "", false
		if m := accountNumber.FindStringSubmatch(text); m != nil {
			name, number = m[1], true
		} else if accountTitle.MatchString(text) {
			name = text
		}
		if name != "" {
			// One number can be written in full and by its last digits. Names
			// must be equal: "IRA" and "Roth IRA" are two accounts.
			same := name == title || (number && numbered && (strings.HasSuffix(title, name) || strings.HasSuffix(name, title)))
			next = held && !same
			title, numbered = name, number
		}
		if at, found := mentionedDay(strings.Join(fields, " ")); found && day.IsZero() {
			day = at
		}
	}
	for {
		fields, readErr := cr.Read()
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			if header == nil {
				return nil, false, nil // the transaction reader reports it
			}
			var malformed *csv.ParseError
			if !errors.As(readErr, &malformed) {
				return nil, true, fmt.Errorf("read holdings: %w", readErr)
			}
			positions = append(positions, ParsedPosition{Line: malformed.StartLine, Err: "malformed row"})
			continue
		}
		fields = trimAll(fields)
		if isBlank(fields) {
			continue
		}
		if header == nil {
			if c, ok = holdingsHeader(fields); ok {
				header = fields
			} else {
				mention(fields)
			}
			continue
		}
		if table, again := holdingsHeader(fields); again {
			// Another table. Only an account on every line says whose it is.
			several = several || c.account < 0 || table.account < 0
			c = table
			continue
		}
		line, _ := cr.FieldPos(0)
		// A dated column outside the known as-of or lot-symbol positions marks a
		// transaction export with unfamiliar headings, not a holdings snapshot.
		for j, value := range fields {
			if j == c.asOf || j == c.symbol || strings.TrimSpace(value) == "" {
				continue
			}
			if looksLikeDateValue(strings.TrimSpace(value)) {
				return nil, false, nil
			}
		}
		symbol := strings.TrimRight(field(fields, c.symbol), "*")
		units, price, value := figure(field(fields, c.units)), figure(field(fields, c.price)), figure(field(fields, c.value))
		name, kind := field(fields, c.name), field(fields, c.kind)
		if units == "" && value == "" {
			mention(fields) // a note under the table
			continue
		}
		account(field(fields, c.account))
		if strings.EqualFold(symbol, "account total") {
			next = true
			continue
		}
		several = several || (next && c.account < 0)
		held = true
		switch {
		case isCashLine(symbol, name, kind, units):
			if value == "" {
				value = units
			}
			cash = append(cash, cashLine(line, field(fields, c.asOf), value))
			continue
		case totalLine(symbol) || (symbol == "" && units == ""):
			continue
		}
		if _, err := parseDate(symbol); err == nil {
			continue // a purchase lot of the holding above it, named by its day
		}
		// The day comes last, once the whole file is read.
		p := NewPosition(line, symbol, name, holdingAssetKind(kind), units, price, value, field(fields, c.asOf), today, 1)
		if p.Valid() && field(fields, c.asOf) == "" {
			p.AsOf = time.Time{}
		}
		if holdingAssetKind(kind) == "" {
			p.AssetKind = "" // the ledger's own asset, or the kind of account, decides
		}
		positions = append(positions, p)
	}
	if header == nil {
		return nil, false, nil
	}
	if several || len(accounts) > 1 {
		return nil, true, ErrSeveralAccounts
	}
	if len(positions) == 0 && len(cash) == 0 {
		return nil, true, ErrNoDataRows
	}
	// A line without a day belongs with the lines that have one, then with the
	// day the file mentions.
	dated := time.Time{}
	for _, p := range positions {
		if p.Valid() && p.AsOf.After(dated) {
			dated = p.AsOf
		}
	}
	for _, r := range cash {
		if r.Valid() && r.Date.After(dated) {
			dated = r.Date
		}
	}
	switch {
	case !dated.IsZero():
		day = dated
	case day.IsZero():
		day = today
	}
	ext = &Extraction{Source: "csv", Headers: header, Rows: []ParsedRow{}}
	for _, p := range positions {
		if p.Valid() && p.AsOf.IsZero() {
			p.AsOf = day
		}
		// Cash and margin shares of one holding are still one holding.
		if i := slices.IndexFunc(ext.Positions, func(o ParsedPosition) bool {
			return o.Valid() && p.Valid() && o.Symbol == p.Symbol && o.AssetKind == p.AssetKind && o.AsOf.Equal(p.AsOf)
		}); i >= 0 {
			o := &ext.Positions[i]
			o.Quantity = o.Quantity.Add(p.Quantity)
			o.Value = addKnown(o.Value, p.Value)
			continue
		}
		ext.Positions = append(ext.Positions, p)
	}
	for _, r := range cash {
		if r.Valid() && r.Date.IsZero() {
			r.Date = day
		}
		if n := len(ext.Rows); n > 0 && r.Valid() && ext.Rows[n-1].Valid() && ext.Rows[n-1].Date.Equal(r.Date) {
			ext.Rows[n-1].Amount = ext.Rows[n-1].Amount.Add(r.Amount)
			continue
		}
		ext.Rows = append(ext.Rows, r)
	}
	ext.HoldingsAt = &day
	return ext, true, nil
}

// cashLine is the account's reported cash, never money that came in.
func cashLine(line int, asOf, value string) ParsedRow {
	r := ParsedRow{Line: line, Activity: "closing", Description: "Cash", Confidence: 1}
	amount, err := parseAmount(value)
	if err != nil {
		r.Err = fmt.Sprintf("unparseable amount %q", value)
		return r
	}
	r.Amount = amount
	if asOf != "" {
		if r.Date, err = parseDate(asOf); err != nil {
			r.Err = fmt.Sprintf("unparseable as-of date %q", asOf)
		}
	}
	return r
}

// A cash line names cash itself, or a money market sweep without any units.
func isCashLine(symbol, name, kind, units string) bool {
	if holdingAssetKind(kind) == "equity" {
		return false // a share can have the symbol CASH
	}
	s, k := strings.ToLower(symbol), strings.ToLower(kind)
	if s == "cash" || strings.HasPrefix(s, "cash ") || (s == "" && strings.HasPrefix(strings.ToLower(name), "cash")) {
		return true
	}
	return units == "" && (k == "cash" || strings.Contains(k, "money market") || strings.Contains(strings.ToLower(name), "money market"))
}

func totalLine(symbol string) bool {
	s := strings.ToLower(symbol)
	return s == "total" || strings.HasSuffix(s, " total") || strings.HasPrefix(s, "total ")
}

// figure is a cell with a number; exports write several words for none.
func figure(s string) string {
	switch strings.ToLower(s) {
	case "--", "-", "n/a", "na", "null":
		return ""
	}
	return s
}

func holdingAssetKind(kind string) string {
	k := strings.ToLower(kind)
	switch {
	case validPositionKinds[k]:
		return k
	case strings.Contains(k, "etf"), strings.Contains(k, "fund"):
		return "fund"
	case strings.Contains(k, "stock"), strings.Contains(k, "equit"):
		return "equity"
	case strings.Contains(k, "bond"), strings.Contains(k, "fixed income"):
		return "bond"
	case strings.Contains(k, "crypto"):
		return "crypto"
	}
	return ""
}

func addKnown(a, b *decimal.Decimal) *decimal.Decimal {
	if a == nil || b == nil {
		return nil
	}
	sum := a.Add(*b)
	return &sum
}

var dayInText = regexp.MustCompile(`\d{4}-\d{2}-\d{2}|\d{1,2}/\d{1,2}/\d{4}|[A-Z][a-z]{2,8}[ -]\d{1,2},?[ -]\d{4}`)

// mentionedDay finds the day an export names in a sentence, such as
// "Positions as of 04:00 PM ET, 12/24/2026" or "Date downloaded Dec-24-2026".
func mentionedDay(text string) (time.Time, bool) {
	found := dayInText.FindString(text)
	for _, layout := range append([]string{"Jan-2-2006", "Jan 2 2006", "January 2 2006"}, dateLayouts...) {
		if at, err := time.Parse(layout, found); err == nil {
			return at, true
		}
	}
	return time.Time{}, false
}
