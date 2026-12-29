package ingestion

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/shopspring/decimal"
)

// MappingProposal is the mapping an AI suggests for a CSV with unfamiliar
// columns. Every field is a header name from the file, or empty when unsure.
// It never carries row values: the importer parses the original file itself.
type MappingProposal struct {
	Date        string
	DateFormat  string
	Amount      string
	Debit       string
	Credit      string
	Description string
	Activity    string
	Symbol      string
	Quantity    string
	Balance     string
	// MoneyOut and MoneyIn are cells of the amount column on a line that took
	// money out of the account and on one that brought it in.
	MoneyOut string
	MoneyIn  string
	// Currency is the column with the currency of the money, and CurrencyCode
	// the one currency that the file states for all of it.
	Currency     string
	CurrencyCode string
}

// SuggestedMapping is the validated part of a MappingProposal. When Result is
// set the complete mapping parsed the whole file and can be previewed as is.
// Otherwise Mapping holds only the trusted columns and Missing names what a
// person still has to choose, with Samples for reference.
type SuggestedMapping struct {
	Mapping ColumnMapping
	Missing []string
	Result  *ParseResult
	Samples []SampleRow
}

// ApplyMappingProposal accepts only what the file itself proves: columns that
// exist in the header, a date order that parses every date, transaction amounts,
// and the existing activity rules. Keep trusted fields for the manual mapper.
// Lines without a date, such as a closing note, prove nothing about a column.
// They stay in the preview as skipped rows, as they do for a familiar file.
func ApplyMappingProposal(data []byte, p MappingProposal) (*SuggestedMapping, error) {
	table, err := readTable(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	header := table.header
	records := make([]csvRecord, 0, len(table.records))
	for _, r := range table.records {
		if r.err == nil {
			records = append(records, r)
		}
	}
	find := func(name string) int {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			return -1
		}
		for i, h := range header {
			if strings.ToLower(strings.TrimSpace(h)) == name && !sensitiveSampleHeader(h) {
				return i
			}
		}
		return -1
	}
	date := dateColumn(records, len(header), find(p.Date), canonicalDateFormat(p.DateFormat), find(p.Amount), find(p.Debit), find(p.Credit))
	records = datedRecords(records, date, find(p.Amount), find(p.Debit), find(p.Credit))
	used := map[int]bool{}
	accepted := ColumnMapping{}

	// Date: one order of day and month must read every dated record. AI saw
	// only a few of them, so the whole file decides. An order is refused when
	// every value also reads with the day and month swapped; that is for a
	// person to choose.
	if i := date; i >= 0 {
		if format := provenDateFormat(records, i, canonicalDateFormat(p.DateFormat)); format != "" {
			accepted.Date, accepted.DateFormat = header[i], format
			used[i] = true
		}
	}

	if i := find(p.Description); i >= 0 && !used[i] {
		accepted.Description = header[i]
		used[i] = true
	}
	for _, extra := range []struct {
		name   string
		target *string
	}{
		{p.Activity, &accepted.Activity},
		{p.Symbol, &accepted.Symbol},
		{p.Quantity, &accepted.Quantity},
	} {
		if i := find(extra.name); i >= 0 && !used[i] {
			*extra.target = header[i]
			used[i] = true
		}
	}

	// Currency: a column of ISO codes, or one code for the whole file. A column
	// with another code on every line denies that, and so does one with several
	// codes, unless the heading of the money states the code.
	currencyOpen := false
	if named := strings.TrimSpace(p.Currency) + strings.TrimSpace(p.CurrencyCode); named != "" {
		i := slices.IndexFunc(header, func(h string) bool { return strings.EqualFold(strings.TrimSpace(h), strings.TrimSpace(p.Currency)) })
		code := currencyCode(p.CurrencyCode)
		stated := slices.ContainsFunc([]string{p.Amount, p.Debit, p.Credit}, func(h string) bool {
			return slices.ContainsFunc(strings.FieldsFunc(normalizeSampleHeader(h), func(r rune) bool { return !unicode.IsLetter(r) }), func(word string) bool { return strings.EqualFold(word, code) })
		})
		denied := code == "" || slices.ContainsFunc(header, func(h string) bool {
			codes, full := currencyCells(records, slices.Index(header, h))
			return full && !slices.Contains(codes, code) || len(codes) > 1 && !stated
		})
		if codes, _ := currencyCells(records, i); len(codes) > 0 && !used[i] {
			accepted.Currency = header[i]
			used[i] = true
		} else if !denied {
			accepted.CurrencyCode = code
		} else {
			currencyOpen = strings.TrimSpace(p.Currency) != ""
		}
	}

	// Money: either separate money-out / money-in columns or one signed amount.
	// A column that accumulates like a running balance, or a proposal whose
	// amount and balance do not reconcile, is left for a person to choose.
	amount, debit, credit := find(p.Amount), find(p.Debit), find(p.Credit)
	proposesSplit := strings.TrimSpace(p.Debit) != "" || strings.TrimSpace(p.Credit) != ""
	proposedBalance := find(p.Balance)
	balanceAvailable := proposedBalance >= 0 && !used[proposedBalance]
	order := 0
	if i := find(accepted.Date); i >= 0 {
		first, _ := parseDateLayout(field(records[0].fields, i), accepted.DateFormat)
		last, _ := parseDateLayout(field(records[len(records)-1].fields, i), accepted.DateFormat)
		order = first.Compare(last)
	}
	cashColumn := func(i int) bool {
		if i < 0 || used[i] || i == proposedBalance {
			return false
		}
		// A positive unit price passes the sign check on a sell-only statement.
		h := normalizeSampleHeader(header[i])
		return !containsHeaderWord(h, "price") && !slices.Contains(holdingUnits, h) &&
			!isBalanceHeader(header[i]) && !looksLikeRunningBalance(records, i, header, used, order)
	}
	currencyAt := currencyColumn(header)
	if accepted.Currency != "" {
		currencyAt = slices.Index(header, accepted.Currency)
	}
	// countLinks counts the lines with a balance on the line before, and how many
	// of these the amount explains. With either, it can go in or out.
	countLinks := func(values []decimal.Decimal, flip, either bool) (held, links int) {
		// Each currency has a balance of its own. Gaps in the export break some
		// links, and most of the others still have to hold.
		type line struct{ balance, amount decimal.Decimal }
		last := map[string]line{}
		oldestFirst, newestFirst := 0, 0
		fits := func(moved, amount decimal.Decimal) bool {
			return moved.Equal(amount) || either && moved.Equal(amount.Neg())
		}
		for i, r := range records {
			d, err := parseAmount(field(r.fields, proposedBalance))
			if err != nil {
				continue
			}
			now := line{d, values[i]}
			if flip {
				now.amount = now.amount.Neg()
			}
			currency := strings.ToUpper(field(r.fields, currencyAt))
			if before, ok := last[currency]; ok {
				links++
				if order <= 0 && fits(now.balance.Sub(before.balance), now.amount) {
					oldestFirst++
				}
				if order >= 0 && fits(before.balance.Sub(now.balance), before.amount) {
					newestFirst++
				}
			}
			last[currency] = now
		}
		return max(oldestFirst, newestFirst), links
	}
	reconciles := func(values []decimal.Decimal, flip bool) bool {
		held, links := countLinks(values, flip, false)
		return !balanceAvailable || held*2 > links
	}
	moneyAccepted := false
	if proposesSplit {
		if debit != credit && (strings.TrimSpace(p.Debit) == "" || cashColumn(debit)) &&
			(strings.TrimSpace(p.Credit) == "" || cashColumn(credit)) {
			if signed, ok := signedSplitColumn(records, debit, credit); ok && reconciles(signed, false) {
				if debit >= 0 {
					accepted.Debit = header[debit]
				}
				if credit >= 0 {
					accepted.Credit = header[credit]
				}
				moneyAccepted = true
			}
		}
	} else if cashColumn(amount) {
		values, amounts, ok := moneyColumn(records, amount)
		flip, unsigned := moneySigns(values, p, accepted.Activity != "")
		if ok && amounts > 0 && !reconciles(values, flip) {
			// The balance of the file says more than two examples.
			flip = !flip
			ok = reconciles(values, flip)
		}
		if unsigned && balanceAvailable {
			// A balance that fits more lines when some go the other way shows
			// that the column has no signs. One that does not, shows that it has.
			signed, _ := countLinks(values, flip, false)
			held, links := countLinks(values, false, true)
			unsigned = held > signed && held*2 > links
			ok = ok || unsigned
		}
		if ok && amounts > 0 {
			accepted.Amount, accepted.FlipSign, accepted.Unsigned = header[amount], flip && !unsigned, unsigned
			moneyAccepted = true
		}
	}
	if moneyAccepted && balanceAvailable {
		accepted.Balance = header[proposedBalance]
	}
	if !moneyAccepted {
		// A proposal that names only a balance column keeps that trusted hint;
		// when an amount/debit/credit was proposed and rejected as ambiguous,
		// no money column is trusted.
		if strings.TrimSpace(p.Amount) == "" && !proposesSplit && balanceAvailable && len(records) > 0 {
			ok := true
			for _, r := range records {
				v := field(r.fields, proposedBalance)
				if v == "" {
					continue
				}
				if _, err := parseAmount(v); err != nil {
					ok = false
					break
				}
			}
			if ok {
				accepted.Balance = header[proposedBalance]
			}
		}
	}

	hasMoney := accepted.Amount != "" || accepted.Debit != "" || accepted.Credit != ""
	if accepted.HasColumns() && hasMoney && !currencyOpen {
		res, err := parseTableWith(table, accepted, false)
		if err == nil && res != nil && provesMoney(res.Rows, func(i int) bool {
			return i != amount && i != debit && i != credit && cashColumn(i)
		}) {
			return &SuggestedMapping{Mapping: res.Mapping, Result: res, Samples: res.Samples}, nil
		}
		var ue *UnmappableError
		if errors.As(err, &ue) {
			// Some required columns are still missing; keep every trusted one.
			return partialSuggestion(accepted, table, false), nil
		}
		// No readable row, or money printed in a column nobody named, means the
		// money column was not understood. Keep the rest and ask for money.
		if accepted.Amount != "" || accepted.Debit != "" || accepted.Credit != "" {
			accepted.Amount, accepted.Debit, accepted.Credit = "", "", ""
			accepted.FlipSign, accepted.Unsigned = false, false
		}
	}

	return partialSuggestion(accepted, table, currencyOpen), nil
}

// moneySigns reads which way the money of an amount column goes from the cells
// that AI quotes. flip: money out has no minus sign and money in has one, as on
// a card statement, or all lines go the way of the one example. unsigned: money
// out and money in are printed alike, so the activity of each line has to say it.
func moneySigns(values []decimal.Decimal, p MappingProposal, activity bool) (flip, unsigned bool) {
	sign := func(example string) int {
		d, err := parseAmount(example)
		if err != nil || !slices.ContainsFunc(values, d.Equal) {
			return 0
		}
		return d.Sign()
	}
	if sign(p.MoneyOut) <= 0 {
		return false, false
	}
	in := sign(p.MoneyIn) > 0
	if slices.ContainsFunc(values, decimal.Decimal.IsNegative) {
		return !in, false
	}
	return !in && !activity, in || activity
}

// dateColumn is the proposed date column. If half of the lines of money have no
// date there, and one other column dates all of them, it is that column.
func dateColumn(records []csvRecord, columns, proposed int, format string, money ...int) int {
	paid := slices.DeleteFunc(slices.Clone(records), func(r csvRecord) bool {
		return !slices.ContainsFunc(money, func(i int) bool { _, err := parseAmount(field(r.fields, i)); return err == nil })
	})
	dated := slices.DeleteFunc(slices.Clone(paid), func(r csvRecord) bool { return !looksLikeDateValue(field(r.fields, proposed)) })
	if proposed < 0 || len(dated)*2 > len(paid) {
		return proposed
	}
	found := proposed
	for i := range columns {
		if i != proposed && provenDateFormat(paid, i, format) != "" {
			if found != proposed {
				return proposed
			}
			found = i
		}
	}
	return found
}

// provenDateFormat names the order of the dates of a column: the proposed one if
// it reads them all, or else the only one that does.
func provenDateFormat(records []csvRecord, col int, proposed string) string {
	reads := func(format string) bool {
		return len(records) > 0 && !dateOrderAmbiguous(records, col, format) &&
			!slices.ContainsFunc(records, func(r csvRecord) bool { _, err := parseDateLayout(field(r.fields, col), format); return err != nil })
	}
	if proposed != "" && reads(proposed) {
		return proposed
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

// isBalanceHeader refuses a column whose own heading names a balance; the
// amount must come from a transaction money column, never a running balance.
func isBalanceHeader(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	if strings.Contains(n, "balance") {
		return true
	}
	for _, alias := range headerAliases[FieldBalance] {
		if n == alias {
			return true
		}
	}
	return false
}

// decimalColumn parses a column as money for every readable record, or
// reports false when a cell is empty or not numeric.
func decimalColumn(records []csvRecord, col int) ([]decimal.Decimal, bool) {
	if col < 0 || len(records) == 0 {
		return nil, false
	}
	out := make([]decimal.Decimal, len(records))
	for i, r := range records {
		v := field(r.fields, col)
		if v == "" {
			return nil, false
		}
		d, err := parseAmount(v)
		if err != nil {
			return nil, false
		}
		out[i] = d
	}
	return out, true
}

// moneyColumn reads a money column. A cell that is empty or not an amount
// counts as zero: a share transfer has no cash, and a note is that row's own
// problem. The column holds money only when more of its cells are amounts than
// other text.
func moneyColumn(records []csvRecord, col int) (values []decimal.Decimal, amounts int, ok bool) {
	values = make([]decimal.Decimal, len(records))
	other := 0
	for i, r := range records {
		v := field(r.fields, col)
		if v == "" {
			continue
		}
		d, err := parseAmount(v)
		if err != nil {
			other++
			continue
		}
		values[i] = d
		amounts++
	}
	return values, amounts, other == 0 || amounts > other
}

// signedSplitColumn combines separate money-out and money-in columns the same
// way the parser does: money in minus money out. At least one amount must be
// present.
func signedSplitColumn(records []csvRecord, debitCol, creditCol int) ([]decimal.Decimal, bool) {
	debits, out, debitOK := moneyColumn(records, debitCol)
	credits, in, creditOK := moneyColumn(records, creditCol)
	for i := range credits {
		credits[i] = credits[i].Abs().Sub(debits[i].Abs())
	}
	return credits, debitOK && creditOK && out+in > 0
}

// looksLikeRunningBalance reports whether col's consecutive differences match
// another numeric column or a separate money-out/money-in pair row by row.
// Rows without a value in col are left out.
// Such a column is a running balance, never the Amount of a transaction.
func looksLikeRunningBalance(records []csvRecord, col int, header []string, used map[int]bool, order int) bool {
	var shown []csvRecord
	var values []decimal.Decimal
	for _, r := range records {
		if d, err := parseAmount(field(r.fields, col)); err == nil {
			shown, values = append(shown, r), append(values, d)
		}
	}
	if len(values) < 2 {
		return false
	}
	records = shown
	if !slices.ContainsFunc(values[1:], func(v decimal.Decimal) bool { return !v.Equal(values[0]) }) {
		return false
	}
	matches := func(candidate []decimal.Decimal) bool {
		// Before mapping, the source may give unsigned amounts.
		return runningBalanceMatches(values, candidate, order, func(delta, amount decimal.Decimal) bool {
			return delta.Abs().Equal(amount.Abs())
		})
	}
	for j := range header {
		if j == col || used[j] {
			continue
		}
		if candidate, ok := decimalColumn(records, j); ok && matches(candidate) {
			return true
		}
	}
	for j := range header {
		if j == col || used[j] {
			continue
		}
		for k := j + 1; k < len(header); k++ {
			if k == col || used[k] {
				continue
			}
			if candidate, ok := signedSplitColumn(records, j, k); ok && matches(candidate) {
				return true
			}
		}
	}
	return false
}

// Each balance is after its transaction. Compare the difference to the
// newer row. If the dates tie or are unknown, try each order for the whole file.
func runningBalanceMatches(balances, amounts []decimal.Decimal, order int, matches func(decimal.Decimal, decimal.Decimal) bool) bool {
	if len(balances) != len(amounts) || len(amounts) < 2 {
		return false
	}
	oldestFirst, newestFirst := order <= 0, order >= 0
	for i := 1; i < len(amounts); i++ {
		delta := balances[i].Sub(balances[i-1])
		oldestFirst = oldestFirst && matches(delta, amounts[i])
		newestFirst = newestFirst && matches(delta.Neg(), amounts[i-1])
		if !oldestFirst && !newestFirst {
			return false
		}
	}
	return true
}

// dateOrderAmbiguous reports whether a day/month numeric format is not proven
// by the values: every row can also be read with the day and month swapped.
// Year-first and named-month orders have only one reading.
func dateOrderAmbiguous(records []csvRecord, col int, format string) bool {
	if format == "" || strings.HasPrefix(format, "YYYY") || format == "YYYYMMDD" || strings.Contains(format, "MMM") {
		return false
	}
	if len(records) == 0 {
		return false
	}
	for _, r := range records {
		t, err := parseDateLayout(field(r.fields, col), format)
		if err != nil {
			return false
		}
		if t.Day() > 12 || t.Month() > 12 {
			return false
		}
	}
	return true
}

// datedRecords keeps the records whose cell in the date column is a date in
// any order the importer knows. When fewer records with money have one than
// not, the column does not date the transactions, so every record stays as
// evidence against it.
func datedRecords(records []csvRecord, date int, money ...int) []csvRecord {
	var out []csvRecord
	dated, undated := 0, 0
	for _, r := range records {
		hasMoney := slices.ContainsFunc(money, func(i int) bool {
			_, err := parseAmount(field(r.fields, i))
			return err == nil
		})
		if looksLikeDateValue(field(r.fields, date)) {
			out = append(out, r)
			if hasMoney {
				dated++
			}
		} else if hasMoney {
			undated++
		}
	}
	if len(out) == 0 || undated > dated {
		return records
	}
	return out
}

// provesMoney reports whether a full-file parse read at least one row and no
// dated row without an amount prints a number in another possible cash column,
// which would mean that the money is there. Any other row that cannot be read
// is a problem of that row. The preview shows it as skipped, and a row with an
// unclear activity waits for AI or an inline choice.
func provesMoney(rows []ParsedRow, otherCash func(int) bool) bool {
	readable := false
	for _, row := range rows {
		if row.Err == "" || row.ActivityUnresolved {
			readable = true
			continue
		}
		if row.Date.IsZero() || !row.Amount.IsZero() {
			continue
		}
		for i := range row.Raw {
			if d, err := parseAmount(field(row.Raw, i)); err == nil && !d.IsZero() && otherCash(i) {
				return false
			}
		}
	}
	return readable
}

// partialSuggestion names what is still missing from the trusted part, in the
// same order resolveMapping uses for a manual request.
func partialSuggestion(accepted ColumnMapping, table *statementTable, currencyOpen bool) *SuggestedMapping {
	out := &SuggestedMapping{Mapping: accepted, Samples: table.samples()}
	if accepted.Date == "" {
		out.Missing = append(out.Missing, FieldDate)
	}
	if accepted.Amount == "" && accepted.Debit == "" && accepted.Credit == "" {
		out.Missing = append(out.Missing, FieldAmount)
	}
	if accepted.Description == "" && accepted.Activity == "" {
		out.Missing = append(out.Missing, FieldDescription)
	}
	if currencyOpen {
		out.Missing = append(out.Missing, FieldCurrency)
	}
	return out
}
