package ingestion

import (
	"bytes"
	"errors"
	"strings"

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
	FlipSign    *bool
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
// exist in the header, a date order that parses every date, money columns that
// parse every amount, and the existing activity rules (a price column fails
// the trade sign check). Anything that does not hold is dropped, keeping the
// trusted part for the manual mapper.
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
			if strings.ToLower(strings.TrimSpace(h)) == name {
				return i
			}
		}
		return -1
	}
	used := map[int]bool{}
	accepted := ColumnMapping{FlipSign: p.FlipSign != nil && *p.FlipSign}

	// Date: the column and a named date order must parse every data record.
	// A numeric day/month format is refused when every value also reads with
	// the day and month swapped; that order is for a person to choose.
	if i := find(p.Date); i >= 0 {
		format := canonicalDateFormat(p.DateFormat)
		if format != "" && len(records) > 0 {
			ok := true
			for _, r := range records {
				v := field(r.fields, i)
				if v == "" {
					ok = false
					break
				}
				if _, err := parseDateLayout(v, format); err != nil {
					ok = false
					break
				}
			}
			if ok && !dateOrderAmbiguous(records, i, format) {
				accepted.Date, accepted.DateFormat = header[i], format
				used[i] = true
			}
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

	// Money: either separate money-out / money-in columns or one signed amount.
	// A column that accumulates like a running balance, or a proposal whose
	// amount and balance do not reconcile, is left for a person to choose.
	moneyAccepted := false
	dIdx, cIdx := find(p.Debit), find(p.Credit)
	proposesSplit := strings.TrimSpace(p.Debit) != "" || strings.TrimSpace(p.Credit) != ""
	proposedBalance := find(p.Balance)
	balanceAvailable := proposedBalance >= 0 && !used[proposedBalance]
	if proposesSplit && len(records) > 0 {
		namedPresent := (strings.TrimSpace(p.Debit) == "" || dIdx >= 0) && (strings.TrimSpace(p.Credit) == "" || cIdx >= 0)
		distinct := dIdx != cIdx || (dIdx < 0 && cIdx < 0)
		free := (dIdx < 0 || !used[dIdx]) && (cIdx < 0 || !used[cIdx])
		balanceConflict := proposedBalance >= 0 && (proposedBalance == dIdx || proposedBalance == cIdx)
		balanceLike := (dIdx >= 0 && (isBalanceHeader(header[dIdx]) || looksLikeRunningBalance(records, dIdx, header, used))) ||
			(cIdx >= 0 && (isBalanceHeader(header[cIdx]) || looksLikeRunningBalance(records, cIdx, header, used)))
		if namedPresent && distinct && free && !balanceConflict && !balanceLike && (dIdx >= 0 || cIdx >= 0) {
			ok := true
			for _, r := range records {
				any := false
				for _, i := range []int{dIdx, cIdx} {
					if i < 0 {
						continue
					}
					v := field(r.fields, i)
					if v == "" {
						continue
					}
					any = true
					if _, err := parseAmount(v); err != nil {
						ok = false
						break
					}
				}
				if !ok || !any {
					ok = false
					break
				}
			}
			if ok {
				if balanceAvailable && proposedBalance != dIdx && proposedBalance != cIdx {
					signed, signedOK := signedSplitColumn(records, dIdx, cIdx)
					bal, balOK := decimalColumn(records, proposedBalance)
					if !signedOK || !balOK || !runningBalanceMatches(bal, signed, false) {
						ok = false
					}
				}
			}
			if ok {
				if dIdx >= 0 {
					accepted.Debit = header[dIdx]
					used[dIdx] = true
				}
				if cIdx >= 0 {
					accepted.Credit = header[cIdx]
					used[cIdx] = true
				}
				if balanceAvailable && proposedBalance != dIdx && proposedBalance != cIdx {
					accepted.Balance = header[proposedBalance]
					used[proposedBalance] = true
				}
				// Separate money-out and money-in columns already carry their
				// direction; flipping them would reverse both.
				accepted.FlipSign = false
				moneyAccepted = true
			}
		}
	}
	if !moneyAccepted && strings.TrimSpace(p.Amount) != "" {
		if i := find(p.Amount); i >= 0 && !used[i] && len(records) > 0 {
			ok := true
			for _, r := range records {
				v := field(r.fields, i)
				if v == "" {
					ok = false
					break
				}
				d, err := parseAmount(v)
				if err != nil || d.IsZero() {
					ok = false
					break
				}
			}
			if ok && proposedBalance == i {
				ok = false
			}
			if ok && isBalanceHeader(header[i]) {
				ok = false
			}
			if ok && looksLikeRunningBalance(records, i, header, used) {
				ok = false
			}
			var amountValues []decimal.Decimal
			if ok {
				amountValues, ok = decimalColumn(records, i)
			}
			if ok && balanceAvailable && proposedBalance != i {
				bal, balOK := decimalColumn(records, proposedBalance)
				if !balOK || !runningBalanceMatches(bal, amountValues, accepted.FlipSign) {
					ok = false
				}
			}
			if ok {
				accepted.Amount = header[i]
				used[i] = true
				moneyAccepted = true
				if balanceAvailable && proposedBalance != i {
					accepted.Balance = header[proposedBalance]
					used[proposedBalance] = true
				}
			} else {
				accepted.FlipSign = false
			}
		}
	}
	if !moneyAccepted {
		accepted.Amount, accepted.Debit, accepted.Credit, accepted.Balance = "", "", "", ""
		accepted.FlipSign = false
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
				used[proposedBalance] = true
			}
		}
	}

	if accepted.HasColumns() {
		res, err := parseTableWith(table, accepted, false)
		if err == nil && res != nil && parsedCleanly(res.Rows) {
			return &SuggestedMapping{Mapping: res.Mapping, Result: res, Samples: res.Samples}, nil
		}
		var ue *UnmappableError
		if errors.As(err, &ue) {
			// Some required columns are still missing; keep every trusted one.
			return partialSuggestion(accepted, table), nil
		}
		// Rows that fail the existing amount/trade checks mean the money
		// column was not understood clearly. Keep the rest and ask for money.
		if accepted.Amount != "" || accepted.Debit != "" || accepted.Credit != "" {
			accepted.Amount, accepted.Debit, accepted.Credit = "", "", ""
		}
	}

	return partialSuggestion(accepted, table), nil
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

// signedSplitColumn combines separate money-out and money-in columns the same
// way the parser does: money in minus money out.
func signedSplitColumn(records []csvRecord, debitCol, creditCol int) ([]decimal.Decimal, bool) {
	if debitCol < 0 && creditCol < 0 {
		return nil, false
	}
	out := make([]decimal.Decimal, len(records))
	for i, r := range records {
		outAmt, inAmt := decimal.Zero, decimal.Zero
		any := false
		if debitCol >= 0 {
			if v := field(r.fields, debitCol); v != "" {
				d, err := parseAmount(v)
				if err != nil {
					return nil, false
				}
				outAmt, any = d.Abs(), true
			}
		}
		if creditCol >= 0 {
			if v := field(r.fields, creditCol); v != "" {
				d, err := parseAmount(v)
				if err != nil {
					return nil, false
				}
				inAmt, any = d.Abs(), true
			}
		}
		if !any {
			return nil, false
		}
		out[i] = inAmt.Sub(outAmt)
	}
	return out, true
}

// looksLikeRunningBalance reports whether col's consecutive differences match
// another numeric column or a separate money-out/money-in pair row by row.
// Such a column is a running balance, never the Amount of a transaction.
func looksLikeRunningBalance(records []csvRecord, col int, header []string, used map[int]bool) bool {
	values, ok := decimalColumn(records, col)
	if !ok || len(values) < 2 {
		return false
	}
	deltas := make([]decimal.Decimal, len(values)-1)
	nonZero := false
	for i := 1; i < len(values); i++ {
		deltas[i-1] = values[i].Sub(values[i-1])
		if !deltas[i-1].IsZero() {
			nonZero = true
		}
	}
	if !nonZero {
		return false
	}
	matches := func(candidate []decimal.Decimal) bool {
		if len(candidate) != len(values) {
			return false
		}
		for i := 1; i < len(values); i++ {
			if !candidate[i].Equal(deltas[i-1]) && !candidate[i].Neg().Equal(deltas[i-1]) {
				return false
			}
		}
		return true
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

// runningBalanceMatches proves the proposed amount column explains the change
// in the proposed balance column for every row after the first. Flipping signs
// is applied before comparing, so the checked relation is what parseTable will
// produce.
func runningBalanceMatches(balances, amounts []decimal.Decimal, flip bool) bool {
	if len(balances) != len(amounts) || len(amounts) < 2 {
		return false
	}
	for i := 1; i < len(amounts); i++ {
		amt := amounts[i]
		if flip {
			amt = amt.Neg()
		}
		if !balances[i].Sub(balances[i-1]).Equal(amt) {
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

// parsedCleanly reports whether a full-file parse produced rows and every
// readable data record satisfied the existing validators. Malformed CSV lines
// stay skipped error rows, as they do on the local path.
func parsedCleanly(rows []ParsedRow) bool {
	valid := 0
	for _, row := range rows {
		if row.Err == "" {
			valid++
			continue
		}
		if !strings.HasPrefix(row.Err, "malformed row:") {
			return false
		}
	}
	return valid > 0
}

// partialSuggestion names what is still missing from the trusted part, in the
// same order resolveMapping uses for a manual request.
func partialSuggestion(accepted ColumnMapping, table *statementTable) *SuggestedMapping {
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
	return out
}
