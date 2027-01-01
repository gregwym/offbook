// Package ingestion parses statement data into rows and positions for preview and import.
package ingestion

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

// Field is a logical column the importer needs. CSV headers are mapped onto
// these. Amount follows Offbook's sign convention (positive = money in,
// negative = money out) — most bank exports already use negative for debits,
// so values pass through unflipped.
const (
	FieldDate        = "date"
	FieldAmount      = "amount"
	FieldDescription = "description"
	// FieldDebit / FieldCredit are the split-column alternative to FieldAmount
	// (#542): many exports put money out and money in in separate unsigned
	// columns. Signed amount = |credit| − |debit|.
	FieldDebit  = "debit"
	FieldCredit = "credit"
	// FieldBalance is the balance after each line. Most exports have none.
	FieldBalance = "balance"
	// FieldCurrency is the currency of the money. It is missing only when the
	// file prints currencies and nothing says which one the money is in.
	FieldCurrency = "currency"
)

// ColumnMapping ties logical fields to source-CSV header names (matched
// case-insensitively, surrounding whitespace ignored). Empty values trigger
// auto-detection from a list of common aliases.
//
// The money comes from either Amount (one signed column) or the Debit +
// Credit pair. A requested Debit or Credit picks split mode; otherwise a
// single Amount column wins and the pair is the fallback. FlipSign negates
// every parsed amount, for exports that list purchases as positive (#542).
type ColumnMapping struct {
	Date        string `json:"date"`
	Amount      string `json:"amount"`
	Debit       string `json:"debit,omitempty"`
	Credit      string `json:"credit,omitempty"`
	Description string `json:"description"`
	Balance     string `json:"balance,omitempty"`
	FlipSign    bool   `json:"flip_sign,omitempty"`
	// Unsigned: the Amount column prints money in and money out alike, so what
	// each line was says which way its money went.
	Unsigned bool `json:"unsigned,omitempty"`
	// DateFormat names an explicit date order (for example DD/MM/YYYY) for
	// files whose dates do not read as the default US order. Empty keeps the
	// existing auto-detected layouts.
	DateFormat string `json:"date_format,omitempty"`
	// Activity, Symbol and Quantity optionally name the source columns for the
	// existing security-activity rules. Empty auto-detects the common names;
	// explicit names let an unfamiliar export (for example "Action") use the
	// same rules unchanged.
	Activity string `json:"activity,omitempty"`
	Symbol   string `json:"symbol,omitempty"`
	Quantity string `json:"quantity,omitempty"`
	// Currency names the column with the ISO code of the money. CurrencyCode is
	// the one currency of a file whose lines do not print it. Without both, the
	// money is in the currency of the account.
	Currency     string `json:"currency,omitempty"`
	CurrencyCode string `json:"currency_code,omitempty"`
}

// split reports whether the mapping reads money from Debit/Credit columns.
func (m ColumnMapping) split() bool { return m.Debit != "" || m.Credit != "" }

// LacksTradeColumn reports whether a file of units has no column that says what
// each line did, which security it did that with, or for how much money.
func (m ColumnMapping) LacksTradeColumn() bool {
	return m.Quantity != "" && (m.Activity == "" || m.Symbol == "" || m.Amount == "" && !m.split())
}

// Completed fills the columns that m does not have yet.
func (m ColumnMapping) Completed(with ColumnMapping) ColumnMapping {
	if m.Amount == "" && !m.split() {
		m.Amount, m.Debit, m.Credit, m.FlipSign = with.Amount, with.Debit, with.Credit, with.FlipSign
	}
	if m.Amount == with.Amount {
		m.FlipSign, m.Unsigned = m.FlipSign || with.FlipSign, m.Unsigned || with.Unsigned
	}
	m.Activity = cmp.Or(m.Activity, with.Activity)
	m.Symbol = cmp.Or(m.Symbol, with.Symbol)
	if m.Currency == "" && m.CurrencyCode == "" {
		m.Currency, m.CurrencyCode = with.Currency, with.CurrencyCode
	}
	return m
}

// headerAliases maps each logical field to header names commonly emitted by
// banks and brokerages. Lowercased; matched on trimmed, lowercased headers.
var headerAliases = map[string][]string{
	FieldDate:        {"date", "transaction date", "trans date", "posted date", "post date", "posting date"},
	FieldAmount:      {"amount", "transaction amount", "value", "amount (usd)"},
	FieldDescription: {"description", "name", "merchant", "merchant name", "payee", "memo", "details", "narrative"},
	FieldDebit:       {"debit", "debits", "debit amount", "withdrawal", "withdrawals", "withdrawal amount", "money out", "paid out"},
	FieldCredit:      {"credit", "credits", "credit amount", "deposit", "deposits", "deposit amount", "money in", "paid in"},
	FieldBalance: {"balance", "running balance", "running bal.", "ledger balance", "account balance", "closing balance",
		"balance after transaction", "current balance", "balance (usd)", "available balance"},
}

// dateLayouts are tried in order. Slash-separated dates are assumed US-style
// (MM/DD/YYYY) — an acknowledged limitation surfaced in the import preview.
var dateLayouts = []string{
	"2006-01-02",
	time.RFC3339,
	"2006/01/02",
	"01/02/2006",
	"1/2/2006",
	"01/02/06",
	"1/2/06",
	"01-02-2006",
	"02-Jan-2006",
	"Jan 2, 2006",
	"January 2, 2006",
}

// dateFormatLayouts maps the date orders the importer can be told explicitly
// (by a person or by the AI mapping proposal) to their Go time layouts.
var dateFormatLayouts = map[string][]string{
	"YYYY-MM-DD":   {"2006-01-02"},
	"YYYY/MM/DD":   {"2006/01/02", "2006/1/2"},
	"YYYYMMDD":     {"20060102"},
	"MM/DD/YYYY":   {"01/02/2006", "1/2/2006"},
	"DD/MM/YYYY":   {"02/01/2006", "2/1/2006"},
	"MM/DD/YY":     {"01/02/06", "1/2/06"},
	"DD/MM/YY":     {"02/01/06", "2/1/06"},
	"MM-DD-YYYY":   {"01-02-2006", "1-2-2006"},
	"DD-MM-YYYY":   {"02-01-2006", "2-1-2006"},
	"DD.MM.YYYY":   {"02.01.2006", "2.1.2006"},
	"DD MMM YYYY":  {"02 Jan 2006", "2 Jan 2006"},
	"DD-MMM-YYYY":  {"02-Jan-2006", "2-Jan-2006"},
	"MMM D, YYYY":  {"Jan 2, 2006"},
	"MMMM D, YYYY": {"January 2, 2006"},
}

// canonicalDateFormat normalizes a named date order, or returns empty when it
// is not one the parser knows.
func canonicalDateFormat(format string) string {
	key := strings.ToUpper(strings.Join(strings.Fields(strings.TrimSpace(format)), " "))
	if _, ok := dateFormatLayouts[key]; ok {
		return key
	}
	return ""
}

// parseDateLayout reads a date with an explicit named order; an empty order
// keeps the default auto-detected layouts.
func parseDateLayout(s, format string) (time.Time, error) {
	layouts, ok := dateFormatLayouts[format]
	if !ok {
		return parseDate(s)
	}
	if t, ok := readDay(s, layouts); ok {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("no layout matched")
}

// SampleRow is one data record shown under its columns before a mapping is
// chosen. Values stay in their original column positions, empty ones included.
type SampleRow struct {
	Line   int      `json:"line"`
	Values []string `json:"values"`
}

// ParsedRow is one neutral, validated (or errored) statement line.
type ParsedRow struct {
	Currency string `json:"currency,omitempty"`
	Activity string `json:"activity,omitempty"`
	// Stated is the activity as a CSV prints it. It is no part of the record of
	// the line: Raw has it already, and saved digests do not cover it.
	Stated string `json:"-"`
	// Wording is the same for lines of a CSV that say the same thing about other
	// amounts, so one answer fits them all. It is no part of the record either.
	Wording string `json:"-"`
	Symbol  string `json:"symbol,omitempty"`
	// Security is the name that Symbol was made from, when the statement prints
	// no ticker.
	Security  string           `json:"security,omitempty"`
	AssetKind string           `json:"asset_kind,omitempty"`
	Reference string           `json:"reference,omitempty"`
	Cash      *decimal.Decimal `json:"cash,omitempty"`
	// OriginalAmount is the signed cash parsed from the file when an unresolved
	// activity replaced Amount with asset units, so the preview can still show
	// the printed cash next to the pending choice.
	OriginalAmount *decimal.Decimal `json:"original_amount,omitempty"`
	Raw            []string         `json:"raw,omitempty"`
	// Line is the 1-based source line number (header = line 1), for error
	// messages the user can act on.
	Line        int             `json:"line"`
	Date        time.Time       `json:"date"`
	Amount      decimal.Decimal `json:"amount"`
	Description string          `json:"description"`
	// Err is non-empty when this row could not be parsed; Date/Amount are then
	// zero and the row is excluded from import.
	Err string `json:"error,omitempty"`
	// ActivityUnresolved marks a row whose date and amount parsed locally but
	// whose transaction meaning (buy, dividend, transfer...) still needs an AI
	// interpretation or the owner's choice in the preview.
	ActivityUnresolved bool `json:"activity_unresolved,omitempty"`
	// Confidence is the extractor's certainty in this row, 0–1. Deterministic
	// parsing (CSV) sets 1.0 for valid rows — there is no ambiguity once the
	// columns are mapped. The AI extractor (ADR-0019 phase 2) reports a real
	// per-row confidence the import service gates "needs review" on.
	Confidence float64 `json:"confidence"`
	// Statement evidence (#960). Page is 1-based in the original document;
	// SourceText and SourceLocator point at the exact line/region so the UI
	// can open the retained local page without calling the model again.
	Page          int       `json:"page,omitempty"`
	PostedDate    time.Time `json:"posted_date,omitempty"`
	SourceText    string    `json:"source_text,omitempty"`
	SourceLocator string    `json:"source_locator,omitempty"`
	MemoLines     []string  `json:"memo_lines,omitempty"`
	BalanceAfter  string    `json:"balance_after,omitempty"`
}

// Valid reports whether the row parsed cleanly and can be imported.
func (r ParsedRow) Valid() bool { return r.Err == "" }

// ParseResult is the outcome of parsing a CSV: the resolved mapping (so the
// caller can echo detected columns back to the UI), the source headers, and
// every data row (valid or errored).
type ParseResult struct {
	Mapping ColumnMapping `json:"mapping"`
	Headers []string      `json:"headers"`
	// Samples are a few data records aligned to Headers that show what the file
	// has, for the manual column mapper and for AI.
	Samples []SampleRow `json:"samples,omitempty"`
	Rows    []ParsedRow `json:"rows"`
	// Notes are the lines that are no transaction, such as the terms printed
	// below the table or a line that only tells how much tax was paid.
	Notes []NoteLine `json:"notes,omitempty"`
	// Names are what the file calls each symbol, if a column does that.
	Names map[string]string `json:"names,omitempty"`
	// Currencies are the codes that the file prints in other columns when no
	// column and no answer says which currency the money is in.
	Currencies []string `json:"-"`
	// OnlyIn: all money of the file counts as money in, because no amount has a
	// minus sign. The file can also be one that prints no signs.
	OnlyIn bool `json:"-"`
	// Closing is the last balance of the file, if it shows balances.
	Closing *runningBalance `json:"-"`
}

// NoteLine is a line that moves nothing, or a text above or below the
// transactions.
type NoteLine struct {
	Line int    `json:"line"`
	Text string `json:"text"`
	// Date and Raw are the date and the cells of a line that has a date. A text
	// around the table has none.
	Date time.Time `json:"-"`
	Raw  []string  `json:"-"`
}

// ErrNoHeader / ErrUnmappable are domain errors the handler maps to 4xx.
var (
	ErrEmptyFile  = fmt.Errorf("file is empty")
	ErrNoDataRows = fmt.Errorf("file has a header but no data rows")
	// ErrUnreadableCSV is a file that has no table at all.
	ErrUnreadableCSV = fmt.Errorf("file is not a readable CSV")
)

// UnmappableError reports which required fields could not be matched to a
// header during auto-detection, so the UI can ask the user to map them.
type UnmappableError struct {
	Missing []string `json:"missing"`
	Headers []string `json:"headers"`
	// Samples are a few data records aligned to Headers.
	Samples []SampleRow `json:"samples,omitempty"`
	// Suggestion are the columns that are already known.
	Suggestion *ColumnMapping `json:"mapping,omitempty"`
}

func (e *UnmappableError) Error() string {
	return fmt.Sprintf("could not auto-detect columns for: %s (headers: %s)",
		strings.Join(e.Missing, ", "), strings.Join(e.Headers, ", "))
}

// Parse reads a CSV and returns one ParsedRow per data line. The supplied
// mapping wins; any empty field is auto-detected from header aliases. A row
// that fails date/amount parsing is returned with Err set rather than aborting
// the whole file — partial files are common and the caller reports per-row.
func Parse(r io.Reader, requested ColumnMapping) (*ParseResult, error) {
	return ParseWithActivities(r, requested, nil)
}

// ParseWithActivities parses a CSV and applies an explicit activity choice per
// source line (from AI explanation or the owner's inline preview choice) to
// the original raw values. The choice only names the transaction meaning; date,
// amount, quantity and symbol always come from the file and are re-validated.
func ParseWithActivities(r io.Reader, requested ColumnMapping, activities map[int]string) (*ParseResult, error) {
	t, err := readTable(r)
	if err != nil {
		return nil, err
	}
	return parseTableWithChoices(t, requested, true, activities)
}

// statementTable is the raw CSV before any column mapping: the header labels
// and every non-empty data record after them.
type statementTable struct {
	header   []string
	records  []csvRecord
	headless bool
}

// readTable reads the statement table from r.
func readTable(r io.Reader) (*statementTable, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read statement: %w", err)
	}
	cr := newTableReader(data)
	header, records, err := statementHeader(cr)
	if err != nil {
		return nil, err
	}
	headless := len(records) > 0
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			records = append(records, csvRecord{line: cr.Line(), err: err})
			continue
		}
		if isBlank(rec) {
			continue
		}
		records = append(records, csvRecord{line: cr.Line(), fields: rec})
	}
	return &statementTable{header: header, records: records, headless: headless}, nil
}

// sampleRows is how many records show what a file has. The first two are for
// the owner, all of them for AI.
const sampleRows = 8

// samples returns the records that together show the most of the file, the best
// one first: those that fill columns that the ones before leave empty, then those
// with words that are new. A text without a date is no example of a transaction,
// so it is left out if any record has a date. Cells keep their column positions.
func (t *statementTable) samples() []SampleRow {
	usable := slices.DeleteFunc(slices.Clone(t.records), func(r csvRecord) bool { return r.err != nil })
	dated := slices.DeleteFunc(slices.Clone(usable), func(r csvRecord) bool { return !slices.ContainsFunc(r.fields, looksLikeDateValue) })
	if len(dated) > 0 {
		usable = dated
	}
	var out []SampleRow
	filled, words := map[int]bool{}, map[string]bool{}
	for len(out) < sampleRows && len(usable) > 0 {
		best, most := 0, -1
		for at, r := range usable {
			score := 0
			for i := range t.header {
				switch cell := field(r.fields, i); {
				case cell == "":
				case !filled[i]:
					score += len(t.header)
				case !strings.ContainsAny(cell, "0123456789") && !words[cell]:
					score++
				}
			}
			if score > most {
				best, most = at, score
			}
		}
		record := usable[best]
		usable = slices.Delete(usable, best, best+1)
		values := make([]string, len(t.header))
		for i := range values {
			if cell := field(record.fields, i); cell != "" {
				filled[i], words[cell] = true, true
			}
			if i < len(record.fields) {
				values[i] = strings.TrimSpace(record.fields[i])
			}
		}
		out = append(out, SampleRow{Line: record.line, Values: values})
	}
	return out
}

// HasColumns reports whether the mapping names any source column.
func (m ColumnMapping) HasColumns() bool {
	return m.Date != "" || m.Amount != "" || m.Debit != "" || m.Credit != "" || m.Description != "" || m.Balance != "" ||
		m.Activity != "" || m.Symbol != "" || m.Quantity != ""
}

// parseTableWith parses with or without the usual header-name auto-detection
// for the core date, amount and description columns. AI proposals are checked
// with autoDetect=false so a rejected core column can never sneak in through
// a familiar alias; supporting columns keep the existing common-name detection.
func parseTableWith(t *statementTable, requested ColumnMapping, autoDetect bool) (*ParseResult, error) {
	return parseTableWithChoices(t, requested, autoDetect, nil)
}

func parseTableWithChoices(t *statementTable, requested ColumnMapping, autoDetect bool, activities map[int]string) (*ParseResult, error) {
	header, records := t.header, t.records
	samples := t.samples()
	if t.headless && !requested.HasColumns() {
		requested = inferColumns(header, records, requested)
	}
	mapping, idx, err := resolveMapping(header, requested, autoDetect)
	if err != nil {
		var ue *UnmappableError
		if errors.As(err, &ue) {
			ue.Samples = samples
		}
		return nil, err
	}
	if mapping.DateFormat == "" {
		mapping.DateFormat = dateOrder(records, idx.date)
		idx.dateFormat = mapping.DateFormat
	}
	signless := idx.amount >= 0 && !slices.ContainsFunc(records, func(r csvRecord) bool {
		amount, err := parseAmount(field(r.fields, idx.amount))
		return err == nil && amount.IsNegative()
	})
	mapping.Unsigned = requested.Unsigned && signless
	res := &ParseResult{Mapping: mapping, Headers: header, Samples: samples}
	signs := idx.tradeSigns(records, activities)
	if mapping.Unsigned {
		signs.cash, signs.both = false, true
	}
	contracts, atPrice := idx.contracts(records, len(header))
	wording := idx.wordings(records)
	for _, record := range records {
		if record.err != nil {
			res.Rows = append(res.Rows, ParsedRow{Line: record.line, Err: fmt.Sprintf("malformed row: %v", record.err)})
			continue
		}
		rec := record.fields
		allowBlankAmount := idx.symbol >= 0 && field(rec, idx.symbol) != "" ||
			idx.units >= 0 && field(rec, idx.units) != ""
		row := parseRecord(record.line, rec, idx, allowBlankAmount)
		rawAmount := row.Amount
		row.Raw = rec
		row.Confidence = 1
		row.Reference = field(rec, idx.reference)
		row.Currency = strings.ToUpper(cmp.Or(field(rec, idx.currency), idx.printedCurrency(rec), mapping.CurrencyCode))
		activity := field(rec, idx.activity)
		row.Stated = strings.TrimSpace(activity)
		row.Wording = wording(rec)
		chosen, overridden := activities[record.line]
		if chosen = strings.TrimSpace(chosen); overridden && chosen != "" {
			activity = chosen
		} else {
			overridden = false
		}
		symbol, units := field(rec, idx.symbol), field(rec, idx.units)
		worth := false // the money of the line is what its units were worth
		if overridden || activity != "" || units != "" || symbol != "" || summaryDescription(field(rec, idx.description)) {
			said := idx.activityOf(rec, activities[record.line])
			units, cash := signs.settle(said, said == idx.activityOf(rec, "") || atPrice[record.line], finest(units), idx.cash(rec))
			worth = atPrice[record.line] && signs.worth(units, cash)
			trade := overridden && atPrice[record.line] && symbol != "" && NormalizeActivityChoice(activity) == "fee"
			if overridden && !trade && countsUnits(activity, units, cash) {
				units = ""
			}
			directed := true
			money := isMoney(symbol, row.Currency, units, cash)
			if kind := NormalizeActivityChoice(activity); money && number(cash).IsNegative() && kind != "buy" && kind != "sell" {
				units = cash // only the money can have a sign
			}
			if symbol != "" && (worth || money || !csvRowHasCash(rec, idx)) {
				units, directed = signs.moved(activity, row.Stated, units)
			}
			if money && directed {
				// The asset of the line is money, so its units are the money.
				row.Amount, symbol, units, cash = number(units), "", "", units
			}
			row = WithActivity(row, activity, symbol, field(rec, idx.kind), units, cash, field(rec, idx.description))
			if trade && !row.Date.IsZero() {
				row.Err = "The units times the price are the money, so this is a trade and not a fee. Choose Buy or Sell"
				row.ActivityUnresolved = true
			}
			if overridden && row.Valid() && row.Activity == ActivitySplit && row.Symbol == "" {
				row.Err = "This line moves money, and a split only changes units. Choose what the money was for"
				row.ActivityUnresolved = true
			}
			if !directed && row.Valid() {
				row.Err = "This file prints units without a sign. Choose Deposit if these came in or Withdrawal if they went out. Leave the line out if the holding did not change"
				row.ActivityUnresolved = true
			}
		}
		if row.Valid() && row.Symbol != "" && !row.Report() && csvRowHasCash(rec, idx) &&
			row.Activity != "buy" && row.Activity != "sell" && !worth &&
			(overridden || row.Activity == "deposit" || row.Activity == "withdrawal") {
			// A chosen activity (or a stated cash deposit/withdrawal) must not
			// silently drop the printed cash leg on an asset-units row, unless
			// the price shows that it is the value of the units. A file's own
			// reward/transfer row may print a value column there, so those stay
			// unchanged unless the activity was overridden.
			row.Err = "Check signed trade units and cash"
			row.ActivityUnresolved = true
		}
		if contracts[record.line] && !row.Date.IsZero() {
			row.Err = fmt.Sprintf("This is an option or another contract on %s, not %[1]s itself. Offbook cannot import contracts yet", strings.ToUpper(symbol))
			row.ActivityUnresolved = false
		}
		if row.Err != "" && row.ActivityUnresolved && row.Symbol != "" && !rawAmount.IsZero() && !row.Amount.Equal(rawAmount) {
			original := rawAmount
			row.OriginalAmount = &original
		}
		if mapping.Unsigned && row.Valid() && row.Symbol == "" && !row.Report() {
			switch way := moneyDirection(idx.activityOf(rec, activities[record.line]), overridden); way {
			case 0:
				row.Err = "This file prints money without a sign. Choose Deposit if this came in, Withdrawal if it went out, or what else it was"
				row.ActivityUnresolved = true
			default:
				row.Amount = row.Amount.Mul(decimal.NewFromInt(way))
			}
		}
		if mapping.FlipSign && row.Valid() && row.Symbol == "" && !row.Report() {
			row.Amount = row.Amount.Neg()
		}
		res.Rows = append(res.Rows, row)
	}

	idx.numbers = numberColumns(res.Rows, len(header))
	res.Rows, res.Notes = splitNotes(res.Rows, idx)
	if len(res.Rows) == 0 {
		return nil, ErrNoDataRows
	}
	var free []int
	for i := range header {
		if !idx.uses(i) {
			free = append(free, i)
		}
	}
	res.Names = securityNames(res.Rows, idx.symbol, free)
	if idx.currency < 0 && mapping.CurrencyCode == "" && slices.ContainsFunc(res.Rows, func(r ParsedRow) bool { return !r.Date.IsZero() && r.Currency == "" }) {
		for _, i := range free {
			codes, _ := currencyCells(records, i)
			for _, code := range codes {
				if !slices.Contains(res.Currencies, code) {
					res.Currencies = append(res.Currencies, code)
				}
			}
		}
	}
	res.Closing = readRunningBalance(res.Rows, idx.balance, free)
	if res.Closing == nil {
		res.Mapping.Balance = ""
	} else {
		res.Mapping.Balance = header[res.Closing.column]
	}
	res.OnlyIn = signless && !mapping.Unsigned && !mapping.FlipSign && slices.ContainsFunc(res.Rows, func(r ParsedRow) bool {
		return r.Valid() && r.Symbol == "" && !r.Report() && r.Amount.IsPositive()
	})
	return res, nil
}

type csvRecord struct {
	line   int
	fields []string
	err    error
}

// Find the table before applying the user's mapping. Preview and commit then
// start at the same physical record, even when commit supplies column names.
func statementHeader(cr *tableReader) ([]string, []csvRecord, error) {
	var first []string
	var data []csvRecord
	width := 0
	for {
		fields, err := cr.Read()
		if err == io.EOF {
			if first == nil {
				return nil, nil, ErrEmptyFile
			}
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read header: %w", err)
		}
		fields = trimAll(fields)
		if isBlank(fields) {
			continue
		}
		if first == nil {
			first = fields
		}
		if _, _, err := resolveMapping(fields, ColumnMapping{}, true); err == nil {
			return fields, nil, nil
		}

		filled := 0
		var date, amount bool
		for _, value := range fields {
			if value == "" {
				continue
			}
			filled++
			if _, err := parseDate(value); err == nil {
				date = true
			} else if _, err := parseAmount(value); err == nil {
				amount = true
			}
		}
		// A partial payment can still carry a date or amount. Keep it for the
		// row validator, including when a short first line omits a whole column.
		if date && filled >= 2 || amount && filled >= 3 {
			data = append(data, csvRecord{line: cr.Line(), fields: fields})
			width = max(width, len(fields))
			// A full-width payment can have an empty memo. Leave later rows
			// to the row validator even if the next one is malformed.
			if filled >= 3 || (date && amount && len(fields) >= 3) {
				break
			}
		} else if filled >= 3 {
			return fields, nil, nil // unfamiliar headings for manual mapping
		}
	}
	if len(data) == 0 {
		return first, nil, nil
	}
	labels := make([]string, width)
	for i := range labels {
		labels[i] = fmt.Sprintf("Column %d", i+1)
	}
	return labels, data, nil
}

// fieldIndex holds the resolved column positions for each logical field.
// amount is -1 in split mode, where debit/credit hold the positions instead
// (either may be -1 when only one side was mapped).
type fieldIndex struct {
	date, amount, debit, credit, description, balance  int
	activity, symbol, kind, units, reference, currency int
	dateFormat                                         string
	numbers                                            []int // columns that print numbers
}

// numberColumns are the columns that print a number on most lines.
func numberColumns(rows []ParsedRow, width int) (out []int) {
	for i := range width {
		numbers, texts := 0, 0
		for _, row := range rows {
			if cell := field(row.Raw, i); cell == "" {
				continue
			} else if _, err := parseAmount(cell); err == nil {
				numbers++
			} else {
				texts++
			}
		}
		if numbers > texts {
			out = append(out, i)
		}
	}
	return out
}

// uses reports whether a column already has a meaning.
func (f fieldIndex) uses(i int) bool {
	return slices.Contains([]int{f.date, f.amount, f.debit, f.credit, f.description, f.activity, f.symbol, f.kind, f.units, f.reference, f.currency}, i)
}

// splitNotes takes the lines that are no transaction out of the rows: those
// that move neither money nor units, the total of the others, and the text above
// the first and below the last transaction. Text without a date between two transactions can be a
// damaged one, so it stays. Without one transaction the columns are wrong and
// all rows stay.
func splitNotes(rows []ParsedRow, idx fieldIndex) ([]ParsedRow, []NoteLine) {
	isText := func(row ParsedRow) bool {
		return row.Raw != nil && row.Date.IsZero() && !idx.printsNumber(row.Raw)
	}
	idle := func(row ParsedRow) bool {
		return row.Raw != nil && !row.Report() && !isText(row) && idx.movesNothing(row.Raw)
	}
	sum, dated := decimal.Zero, 0
	for _, row := range rows {
		if !row.Date.IsZero() {
			amount, _ := parseAmount(idx.cash(row.Raw))
			sum, dated = sum.Add(amount), dated+1
		}
	}
	total := func(row ParsedRow) bool {
		amount, err := parseAmount(idx.cash(row.Raw))
		return row.Date.IsZero() && dated > 1 && err == nil && !amount.IsZero() && amount.Equal(sum)
	}
	kept := slices.DeleteFunc(slices.Clone(rows), func(row ParsedRow) bool { return idle(row) || total(row) })
	first := slices.IndexFunc(kept, func(row ParsedRow) bool { return !isText(row) })
	if first < 0 {
		return rows, nil
	}
	end := len(kept)
	for isText(kept[end-1]) {
		end--
	}
	kept = kept[first:end]
	stays := map[int]bool{}
	for _, row := range kept {
		stays[row.Line] = true
	}
	var notes []NoteLine
	for _, row := range rows {
		if !stays[row.Line] {
			note := NoteLine{Line: row.Line, Text: strings.Join(strings.Fields(strings.Join(row.Raw, " ")), " ")}
			if !row.Date.IsZero() {
				note.Date, note.Raw = row.Date, row.Raw
			}
			notes = append(notes, note)
		}
	}
	return kept, notes
}

// movesNothing reports whether every column of money and units is empty or 0.
// A line that ends before such a column is cut off. A number in a column
// without a meaning can be the one that is missing, unless the line prints a 0
// and the file has a column of units.
func (f fieldIndex) movesNothing(rec []string) bool {
	zero := false
	for _, i := range []int{f.amount, f.debit, f.credit, f.units} {
		if i >= len(rec) {
			return false
		}
		cell := field(rec, i)
		if cell == "" {
			continue
		}
		if v, err := parseAmount(cell); err != nil || !v.IsZero() {
			return false
		}
		zero = true
	}
	if zero && f.units >= 0 {
		// Text in a column of numbers means that the cells of this line do not
		// stand below their headings, and then its 0 can be another number.
		return !slices.ContainsFunc(f.numbers, func(i int) bool {
			cell := field(rec, i)
			_, err := parseAmount(cell)
			return cell != "" && err != nil
		})
	}
	for i := range rec {
		if f.uses(i) || zero && i == f.balance {
			continue
		}
		if v, err := parseAmount(field(rec, i)); err == nil && !v.IsZero() {
			return false
		}
	}
	return true
}

// printsNumber reports whether a row has a number in a column of money or units.
func (f fieldIndex) printsNumber(rec []string) bool {
	return slices.ContainsFunc([]int{f.amount, f.debit, f.credit, f.balance, f.units}, func(i int) bool {
		_, err := parseAmount(field(rec, i))
		return err == nil
	})
}

// currencyCells returns the currency codes that a column prints. It has none if
// any cell says something else. full tells that every line has one.
func currencyCells(records []csvRecord, col int) (codes []string, full bool) {
	full = true
	for _, r := range records {
		cell := field(r.fields, col)
		if cell == "" {
			full = false
			continue
		}
		code := currencyCode(cell)
		if code == "" {
			return nil, false
		}
		if !slices.Contains(codes, code) {
			codes = append(codes, code)
		}
	}
	return codes, full
}

func currencyColumn(header []string) int {
	return slices.IndexFunc(header, func(h string) bool {
		return slices.Contains([]string{"currency", "currency code", "iso_currency_code"}, strings.ToLower(strings.TrimSpace(h)))
	})
}

func resolveMapping(header []string, requested ColumnMapping, autoDetect bool) (ColumnMapping, fieldIndex, error) {
	lower := make(map[string]int, len(header))
	for i, h := range header {
		lower[strings.ToLower(h)] = i
	}

	resolve := func(field, requestedName string, allowAuto bool) (string, int) {
		if requestedName != "" {
			if i, ok := lower[strings.ToLower(strings.TrimSpace(requestedName))]; ok {
				return header[i], i
			}
			return "", -1 // requested a header that doesn't exist
		}
		if !allowAuto {
			return "", -1
		}
		for _, alias := range headerAliases[field] {
			if i, ok := lower[alias]; ok {
				return header[i], i
			}
		}
		return "", -1
	}

	out := ColumnMapping{FlipSign: requested.FlipSign, DateFormat: canonicalDateFormat(requested.DateFormat)}
	idx := fieldIndex{amount: -1, debit: -1, credit: -1, dateFormat: out.DateFormat}
	column := func(names ...string) int {
		for _, name := range names {
			if i, ok := lower[name]; ok {
				return i
			}
		}
		return -1
	}
	// An explicit column name wins; empty keeps the existing common-name detection.
	pick := func(requestedName string, names ...string) (string, int) {
		if requestedName != "" {
			for i, h := range header {
				if strings.EqualFold(strings.TrimSpace(h), strings.TrimSpace(requestedName)) {
					return h, i
				}
			}
			return "", -1
		}
		if i := column(names...); i >= 0 {
			return header[i], i
		}
		return "", -1
	}
	out.Activity, idx.activity = pick(requested.Activity, "activity", "activity type", "record type", "type")
	idx.kind = column("asset kind", "asset_kind")
	out.Symbol, idx.symbol = pick(requested.Symbol, "asset", "symbol", "ticker")
	out.Quantity, idx.units = pick(requested.Quantity, "quantity", "units", "shares")
	if idx.currency = -1; requested.Currency != "" {
		out.Currency, idx.currency = pick(requested.Currency)
	} else if out.CurrencyCode = currencyCode(requested.CurrencyCode); out.CurrencyCode == "" {
		if idx.currency = currencyColumn(header); idx.currency >= 0 {
			out.Currency = header[idx.currency]
		}
	}
	idx.reference = column("transaction id", "transaction_id", "reference")
	var missing []string

	if name, i := resolve(FieldDate, requested.Date, autoDetect); i >= 0 {
		out.Date, idx.date = name, i
	} else {
		missing = append(missing, FieldDate)
	}
	// Money: an explicit Debit/Credit request means split mode. Otherwise try
	// one Amount column, then fall back to an auto-detected Debit + Credit pair.
	splitMode := requested.split()
	if !splitMode {
		if name, i := resolve(FieldAmount, requested.Amount, autoDetect); i >= 0 {
			out.Amount, idx.amount = name, i
		} else if requested.Amount == "" && autoDetect {
			_, di := resolve(FieldDebit, "", true)
			_, ci := resolve(FieldCredit, "", true)
			splitMode = di >= 0 && ci >= 0
		}
		if !splitMode && idx.amount < 0 && idx.units < 0 {
			missing = append(missing, FieldAmount)
		}
	}
	if splitMode {
		// In split mode an explicitly requested side must exist; an omitted side
		// is auto-detected, and may be absent only if the other one resolved.
		dn, di := resolve(FieldDebit, requested.Debit, autoDetect)
		cn, ci := resolve(FieldCredit, requested.Credit, autoDetect)
		out.Debit, idx.debit = dn, di
		out.Credit, idx.credit = cn, ci
		if (requested.Debit != "" && di < 0) || (di < 0 && ci < 0) {
			missing = append(missing, FieldDebit)
		}
		if requested.Credit != "" && ci < 0 {
			missing = append(missing, FieldCredit)
		}
	}
	if name, i := resolve(FieldDescription, requested.Description, autoDetect); i >= 0 {
		out.Description, idx.description = name, i
	} else {
		if idx.activity < 0 {
			missing = append(missing, FieldDescription)
		} else {
			idx.description = idx.activity
		}
	}
	// Balance is supporting metadata: empty keeps the existing common-name
	// detection even when validating an AI proposal's core columns strictly.
	if name, i := resolve(FieldBalance, requested.Balance, true); i >= 0 && !idx.uses(i) {
		out.Balance, idx.balance = name, i
	} else if idx.balance = -1; requested.Balance != "" {
		missing = append(missing, FieldBalance)
	}

	if requested.Currency != "" && idx.currency < 0 {
		missing = append(missing, FieldCurrency)
	}
	if len(missing) > 0 {
		return out, idx, &UnmappableError{Missing: missing, Headers: header}
	}
	return out, idx, nil
}

func csvRowHasCash(rec []string, idx fieldIndex) bool {
	if idx.amount >= 0 {
		raw := field(rec, idx.amount)
		if raw == "" {
			return false
		}
		amount, err := parseAmount(raw)
		return err == nil && !amount.IsZero()
	}
	amount, err := splitAmount(field(rec, idx.debit), field(rec, idx.credit))
	return err == "" && !amount.IsZero()
}

// printedCurrency is the currency code in the cell of the money, if it has one.
func (f fieldIndex) printedCurrency(rec []string) string {
	for _, i := range []int{f.amount, f.debit, f.credit} {
		if code, _ := cutCurrency(field(rec, i)); code != "" {
			return code
		}
	}
	return ""
}

// countsUnits reports whether the units of a line are what its money was counted
// on, such as the shares that paid a dividend. Income, a fee and interest move
// money only. Units that came in for money that went out are a purchase, and
// that is no income, whoever says so. A tax on a dividend looks the same, so for
// a fee the word decides, unless the units times the price are the money.
func countsUnits(activity, units, cash string) bool {
	u, err := parseAmount(units)
	if err != nil {
		return false
	}
	c, err := parseAmount(cash)
	if err != nil || c.IsZero() {
		return false
	}
	switch NormalizeActivityChoice(activity) {
	case "fee":
		return true
	case "dividend", "interest":
		return !u.Mul(c).IsNegative()
	}
	return false
}

// cash is the money of a line as one signed amount.
func (f fieldIndex) cash(rec []string) string {
	if f.amount >= 0 || !csvRowHasCash(rec, f) {
		return field(rec, f.amount)
	}
	amount, _ := splitAmount(field(rec, f.debit), field(rec, f.credit))
	return amount.String()
}

// activityOf is the activity of a line: the choice, or else what the file says.
func (f fieldIndex) activityOf(rec []string, chosen string) string {
	return activityAlias(cmp.Or(strings.TrimSpace(chosen), field(rec, f.activity), field(rec, f.description)))
}

// moneyDirection is the way money of an activity goes: 1 in, -1 out, or 0 if it
// can be either. Interest is received or paid, so only a choice says which: who
// paid it chooses a fee.
func moneyDirection(activity string, chosen bool) int64 {
	switch NormalizeActivityChoice(activity) {
	case "dividend", "deposit", "reward":
		return 1
	case "fee", "withdrawal":
		return -1
	case "interest":
		if chosen {
			return 1
		}
	}
	return 0
}

// tradeSigns says how a file prints the direction of a trade. Some files print
// units or cash without a sign, or the cost of a purchase as a positive amount.
type tradeSigns struct {
	units, cash bool            // some units are negative, or the money of a purchase is
	both        bool            // buys and sells alike have units and cash of one sign
	unsigned    bool            // a sale has positive units, so no units say which way they went
	out         map[string]bool // the words that stand on a line with negative units
}

func (f fieldIndex) tradeSigns(records []csvRecord, activities map[int]string) (s tradeSigns) {
	s.out = map[string]bool{}
	var bought, sold bool
	for _, r := range records {
		units, err := parseAmount(field(r.fields, f.units))
		if err != nil {
			continue
		}
		if units.IsNegative() {
			s.units, s.out[field(r.fields, f.activity)] = true, true
		}
		cash, err := parseAmount(f.cash(r.fields))
		if err != nil {
			continue
		}
		// A sale has negative units and positive money in every file. Only the
		// cost of a purchase shows whether the money has signs.
		s.cash = s.cash || units.IsPositive() && cash.IsNegative()
		if units.Mul(cash).IsPositive() {
			activity := NormalizeActivityChoice(f.activityOf(r.fields, activities[r.line]))
			bought, sold = bought || activity == "buy", sold || activity == "sell"
		}
	}
	s.both = bought && sold
	s.unsigned = sold && !s.units
	return s
}

// worth reports whether money that is the units times their price can be what
// the units were worth. Money against the units is another movement, but where
// the file has no signs for its money it says nothing.
func (s tradeSigns) worth(units, cash string) bool {
	return number(units).Sign() == number(cash).Sign() || !s.cash && number(cash).IsPositive()
}

// moved gives units that move without money their direction. The word says it
// where the units have no sign: in the whole file, or on any line with the same
// word. ok is false if neither does.
func (s tradeSigns) moved(activity, stated, units string) (signed string, ok bool) {
	u, err := parseAmount(units)
	if err != nil || !u.IsPositive() {
		return units, true
	}
	switch NormalizeActivityChoice(activity) {
	case "withdrawal":
		if s.units && (stated == "" || s.out[stated]) {
			return units, true
		}
		return u.Neg().String(), true
	case "transfer":
		return units, s.units || !s.unsigned
	}
	return units, true
}

// settle gives the units and the cash of a trade their signs, where the file
// has none that say it. known is that the file's own word says the activity, or
// that the units times their price are the money. An activity that somebody chose
// for another line also needs the other lines to show that signs say nothing,
// because a dividend can print the units that it was paid on.
func (s tradeSigns) settle(activity string, known bool, units, cash string) (string, string) {
	u, err := parseAmount(units)
	if err != nil {
		return units, cash
	}
	c, err := parseAmount(cash)
	if err != nil || !u.Mul(c).IsPositive() {
		return units, cash
	}
	known = known || s.both
	switch {
	case activity == "sell" && u.IsPositive() && !s.units && (known || s.cash):
		units = u.Neg().String()
	case !s.cash && known && (activity == "buy" && u.IsPositive() || activity == "sell" && u.IsNegative()):
		cash = c.Neg().String()
	}
	return units, cash
}

// number is the amount in a cell, or 0.
func number(cell string) decimal.Decimal {
	v, _ := parseAmount(cell)
	return v
}

// finest rounds units to the 18 decimals that the ledger keeps. A file can print
// more where it worked the units out.
func finest(units string) string {
	if u, err := parseAmount(units); err == nil && !u.Equal(u.Round(18)) {
		return u.Round(18).String()
	}
	return units
}

// isMoney reports whether the asset of a line is the currency of its money. Then
// one unit is worth 1, which no security with such a symbol is.
func isMoney(symbol, currency, units, cash string) bool {
	u, c := number(units).Abs(), number(cash).Abs()
	return currencyCode(symbol) != "" && strings.EqualFold(strings.TrimSpace(symbol), currency) && !u.IsZero() && u.Equal(c)
}

var wordsOnly = regexp.MustCompile(`\pL+`)

// wordings gives lines that say the same the same key: the words of all their
// cells, without numbers and symbols, and the signs of the units and the money.
func (f fieldIndex) wordings(records []csvRecord) func(rec []string) string {
	symbols := map[string]bool{}
	for _, r := range records {
		symbols[strings.ToUpper(field(r.fields, f.symbol))] = true
	}
	return func(rec []string) string {
		var key strings.Builder
		for i, cell := range rec {
			if i == f.date || i == f.symbol {
				continue
			}
			for _, text := range strings.Fields(cell) {
				if strings.ContainsAny(text, "0123456789") {
					continue
				}
				for _, word := range wordsOnly.FindAllString(text, -1) {
					if !symbols[strings.ToUpper(word)] {
						key.WriteString(word + " ")
					}
				}
			}
			key.WriteByte(0)
		}
		fmt.Fprint(&key, number(field(rec, f.units)).Sign(), number(f.cash(rec)).Sign())
		return key.String()
	}
}

func parseRecord(line int, rec []string, idx fieldIndex, allowBlankAmount bool) ParsedRow {
	row := ParsedRow{Line: line}

	dateStr := field(rec, idx.date)
	d, err := parseDateLayout(dateStr, idx.dateFormat)
	if err != nil {
		row.Err = fmt.Sprintf("unparseable date %q", dateStr)
		if dateStr == "" {
			row.Err = "no date"
		}
		return row
	}
	row.Date = d

	var amt decimal.Decimal
	blankAmount := false
	if idx.amount >= 0 {
		amtStr := field(rec, idx.amount)
		if amtStr == "" && allowBlankAmount {
			blankAmount = true
		} else {
			amt, err = parseAmount(amtStr)
			if err != nil {
				row.Err = fmt.Sprintf("unparseable amount %q", amtStr)
				if amtStr == "" {
					row.Err = "no amount"
				}
				return row
			}
		}
	} else {
		debit, credit := field(rec, idx.debit), field(rec, idx.credit)
		if debit == "" && credit == "" && allowBlankAmount {
			blankAmount = true
		} else {
			amt, row.Err = splitAmount(debit, credit)
			if row.Err != "" {
				return row
			}
		}
	}
	if amt.IsZero() && allowBlankAmount {
		// A share transfer, reward or similar non-cash row may print 0.00;
		// the activity rules below decide whether zero cash fits.
		blankAmount = true
	}
	if !blankAmount && amt.IsZero() {
		row.Err = "amount is zero"
		return row
	}
	if !blankAmount {
		if _, err = model.ParseLedgerAmount(amt.String()); err != nil {
			row.Err = "Invalid precision"
			return row
		}
	}
	row.Amount = amt

	row.Description = field(rec, idx.description)
	// Deterministic parse: a cleanly parsed row is fully trusted.
	row.Confidence = 1.0
	return row
}

// NewRow builds a ParsedRow from raw string fields, running them through the
// exact same date/amount validators the CSV parser uses. This is the
// re-validation seam from ADR-0019 §3: the AI extractor produces raw strings,
// and feeding them here guarantees an LLM-proposed row is admitted only if its
// date and amount parse deterministically — a hallucinated "amount" of "lots"
// becomes an error row, never a transaction. confidence is the extractor's
// per-row certainty (0–1); a failed parse sets Err and the row is excluded.
func NewRow(line int, dateStr, amountStr, description string, confidence float64) ParsedRow {
	row := ParsedRow{Line: line, Description: strings.TrimSpace(description), Confidence: confidence}
	d, err := parseDate(dateStr)
	if err != nil {
		row.Err = fmt.Sprintf("unparseable date %q", dateStr)
		return row
	}
	row.Date = d
	amt, err := parseBareAmount(amountStr)
	if err != nil {
		row.Err = fmt.Sprintf("unparseable amount %q", amountStr)
		return row
	}
	if amt.IsZero() {
		row.Err = "amount is zero"
		return row
	}
	if _, err = model.ParseLedgerAmount(amt.String()); err != nil {
		row.Err = "Invalid precision"
		return row
	}
	row.Amount = amt
	return row
}

func parseDate(s string) (time.Time, error) {
	if t, ok := readDay(s, dateLayouts); ok {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("no layout matched")
}

// splitAmount combines a Debit/Credit pair into one signed amount: money in
// minus money out. Signs inside the columns are ignored (some banks print
// debits as negatives, most as unsigned), so a debit always reduces the
// balance. An empty side counts as zero; both empty is an error.
func splitAmount(debitStr, creditStr string) (decimal.Decimal, string) {
	if debitStr == "" && creditStr == "" {
		return decimal.Zero, "no debit or credit amount"
	}
	out, in := decimal.Zero, decimal.Zero
	if debitStr != "" {
		d, err := parseAmount(debitStr)
		if err != nil {
			return decimal.Zero, fmt.Sprintf("unparseable debit %q", debitStr)
		}
		out = d.Abs()
	}
	if creditStr != "" {
		c, err := parseAmount(creditStr)
		if err != nil {
			return decimal.Zero, fmt.Sprintf("unparseable credit %q", creditStr)
		}
		in = c.Abs()
	}
	return in.Sub(out), ""
}

// A comma is a thousands separator only in a correctly grouped integer part.
var groupedAmount = regexp.MustCompile(`^[+-]?[1-9][0-9]{0,2}(,[0-9]{3})+(\.[0-9]*)?([eE][+-]?[0-9]+)?$`)

// parseAmount strips currency symbols, thousands separators, and surrounding
// whitespace, and treats (123.45) accounting notation as -123.45.
func parseAmount(s string) (decimal.Decimal, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return decimal.Zero, fmt.Errorf("empty")
	}
	neg := false
	if strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") {
		neg = true
		s = s[1 : len(s)-1]
	}
	_, s = cutCurrency(s)
	// Currency signs and spaces are allowed in formatted amounts.
	replacer := strings.NewReplacer("$", "", "€", "", "£", "", " ", "")
	s = replacer.Replace(s)
	if s == "" || s == "-" {
		return decimal.Zero, fmt.Errorf("no digits")
	}
	if strings.Contains(s, ",") {
		if !groupedAmount.MatchString(s) {
			return decimal.Zero, fmt.Errorf("invalid thousands grouping")
		}
		s = strings.ReplaceAll(s, ",", "")
	}
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Zero, err
	}
	if neg {
		d = d.Neg()
	}
	return d, nil
}

// parseBareAmount refuses an amount with a currency code. A position, a balance
// and a line of a document have no place for the currency, and without it the
// money would count as the account's.
func parseBareAmount(s string) (decimal.Decimal, error) {
	if code, _ := cutCurrency(s); code != "" {
		return decimal.Zero, fmt.Errorf("amount in %s", code)
	}
	return parseAmount(s)
}

func trimAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = strings.TrimSpace(s)
	}
	return out
}

func isBlank(rec []string) bool {
	for _, f := range rec {
		if strings.TrimSpace(f) != "" {
			return false
		}
	}
	return true
}

// field returns the cell at i. A dash or "N/A" printed for "nothing here" is an
// empty cell.
func field(rec []string, i int) string {
	if i < 0 || i >= len(rec) {
		return ""
	}
	value := strings.TrimSpace(rec[i])
	if strings.Trim(value, "-–—") == "" || strings.EqualFold(value, "n/a") {
		return ""
	}
	return value
}
