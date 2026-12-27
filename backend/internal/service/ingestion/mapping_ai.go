package ingestion

import (
	"bytes"
	"errors"
	"strings"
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
	// Without a clear format the dates are ambiguous, so date stays for a person.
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
			if ok {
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
	moneyAccepted := false
	dIdx, cIdx := find(p.Debit), find(p.Credit)
	proposesSplit := strings.TrimSpace(p.Debit) != "" || strings.TrimSpace(p.Credit) != ""
	if proposesSplit && len(records) > 0 {
		namedPresent := (strings.TrimSpace(p.Debit) == "" || dIdx >= 0) && (strings.TrimSpace(p.Credit) == "" || cIdx >= 0)
		distinct := dIdx != cIdx || (dIdx < 0 && cIdx < 0)
		free := (dIdx < 0 || !used[dIdx]) && (cIdx < 0 || !used[cIdx])
		if namedPresent && distinct && free && (dIdx >= 0 || cIdx >= 0) {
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
				if dIdx >= 0 {
					accepted.Debit = header[dIdx]
					used[dIdx] = true
				}
				if cIdx >= 0 {
					accepted.Credit = header[cIdx]
					used[cIdx] = true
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
			if ok {
				accepted.Amount = header[i]
				used[i] = true
			}
		}
	}

	if strings.TrimSpace(p.Balance) != "" && len(records) > 0 {
		if i := find(p.Balance); i >= 0 && !used[i] {
			ok := true
			for _, r := range records {
				v := field(r.fields, i)
				if v == "" {
					continue
				}
				if _, err := parseAmount(v); err != nil {
					ok = false
					break
				}
			}
			if ok {
				accepted.Balance = header[i]
				used[i] = true
			}
		}
	}

	if accepted.HasColumns() {
		res, err := parseTable(table, accepted)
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
