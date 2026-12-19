package categorization

import (
	"bytes"
	"encoding/csv"
	"errors"
	"strconv"
	"strings"
)

// MaxCompactPromptChars keeps manual, automatic and estimated account batches
// on the same serializer split rule. It is a character budget, not a model
// claim; callers also keep the configured candidate count limit.
const MaxCompactPromptChars = 32000

var ErrInvalidCompactPrompt = errors.New("invalid compact classification prompt")

// BuildCompactPrompt serializes candidates as compact CSV tables. A batch never
// mixes accounts; the account background is emitted once for the batch.
func BuildCompactPrompt(candidates []Candidate, options []CategoryOption) string {
	var buf bytes.Buffer
	write := func(rows [][]string) {
		w := csv.NewWriter(&buf)
		for _, row := range rows {
			_ = w.Write(row)
		}
		w.Flush()
	}
	section := func(name string) {
		if buf.Len() > 0 {
			buf.WriteByte('\n')
		}
		buf.WriteString(name)
		buf.WriteByte('\n')
	}

	section("ACCOUNT")
	account := []string{"account_type", "institution", "currency"}
	if len(candidates) > 0 {
		account = []string{
			sanitizeCSV(candidates[0].AccountType),
			sanitizeCSV(candidates[0].Institution),
			sanitizeCSV(candidates[0].AccountCurrency),
		}
	}
	write([][]string{account})

	section("CATEGORIES")
	catRows := [][]string{{"slug", "name", "parent", "count"}}
	for _, o := range options {
		catRows = append(catRows, []string{cleanCSV(o.Slug), cleanCSV(o.Name), cleanCSV(o.Parent), strconv.Itoa(o.Count)})
	}
	write(catRows)

	section("STATS")
	statRows := [][]string{{"ref", "category", "direction", "source", "count", "correction"}}
	for _, c := range candidates {
		for _, h := range c.History {
			statRows = append(statRows, []string{
				strconv.Itoa(c.Ref), cleanCSV(h.Category), cleanCSV(h.Direction),
				cleanCSV(h.Source), strconv.Itoa(h.Count), strconv.FormatBool(h.Correction),
			})
		}
	}
	write(statRows)

	section("EXAMPLES")
	exampleRows := [][]string{{"ref", "relation", "merchant", "transaction_name", "category", "direction", "source", "correction"}}
	for _, c := range candidates {
		for _, ex := range c.Examples {
			exampleRows = append(exampleRows, []string{
				strconv.Itoa(c.Ref), cleanCSV(ex.Relation), cleanCSV(ex.MerchantName),
				cleanCSV(ex.TransactionName), cleanCSV(ex.Category), cleanCSV(ex.Direction),
				cleanCSV(ex.Source), strconv.FormatBool(ex.Correction),
			})
		}
	}
	write(exampleRows)

	section("PRIOR")
	priorRows := [][]string{{"ref", "category", "name", "parent", "count"}}
	// Every pending candidate in a batch shares the same cross-batch summary;
	// write each distinct proposal once instead of repeating it per candidate.
	seenPrior := map[string]bool{}
	for _, c := range candidates {
		for _, p := range c.PriorProposals {
			key := strings.Join([]string{p.Category, p.Name, p.Parent, strconv.Itoa(p.Count)}, "\x00")
			if seenPrior[key] {
				continue
			}
			seenPrior[key] = true
			priorRows = append(priorRows, []string{
				strconv.Itoa(c.Ref), cleanCSV(p.Category), cleanCSV(p.Name),
				cleanCSV(p.Parent), strconv.Itoa(p.Count),
			})
		}
	}
	write(priorRows)

	section("TRANSACTIONS")
	txRows := [][]string{{
		"ref", "merchant", "transaction_name", "descriptions", "bank", "bank_primary",
		"bank_kind", "bank_subtype", "bank_confidence", "direction", "count", "current",
		"pending", "kind", "currency", "asset", "amounts", "dates",
	}}
	for _, c := range candidates {
		merchant, txn := "", ""
		if c.MerchantName != nil {
			merchant = *c.MerchantName
		}
		txn = c.TransactionName
		txRows = append(txRows, []string{
			strconv.Itoa(c.Ref), sanitizeCSV(merchant), sanitizeCSV(txn),
			cleanJoin(c.Descriptions), cleanCSV(c.Bank), cleanCSV(c.BankPrimary),
			cleanCSV(c.BankKind), cleanCSV(c.BankSubtype), cleanCSV(c.BankConfidence),
			cleanCSV(c.AmountSign), strconv.Itoa(c.Count), cleanCSV(c.Current),
			strconv.FormatBool(c.Pending), cleanCSV(c.Kind), cleanCSV(c.Currency),
			cleanCSV(c.Asset), cleanJoin(c.Amounts), cleanJoin(c.Dates),
		})
	}
	write(txRows)
	return buf.String()
}

func sanitizeCSV(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > 120 {
		r = r[:120]
	}
	return string(r)
}

func cleanCSV(s string) string { return sanitizeCSV(s) }

func cleanJoin(values []string) string {
	parts := make([]string, 0, len(values))
	for _, v := range values {
		if s := sanitizeCSV(v); s != "" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " | ")
}

// SplitAccountBatches greedily groups consecutive candidates from the same
// account while respecting the configured row limit and compact prompt size.
// It never mixes accounts even if a caller passes a mixed slice.
func SplitAccountBatches(candidates []Candidate, options []CategoryOption, maxRows, maxChars int) [][]Candidate {
	if len(candidates) == 0 {
		return nil
	}
	if maxRows <= 0 {
		maxRows = 1
	}
	if maxChars <= 0 {
		maxChars = MaxCompactPromptChars
	}
	var batches [][]Candidate
	for i := 0; i < len(candidates); {
		account := candidates[i].AccountID
		batch := make([]Candidate, 0, min(maxRows, len(candidates)-i))
		for i < len(candidates) && candidates[i].AccountID == account && len(batch) < maxRows {
			trial := append(append([]Candidate(nil), batch...), candidates[i])
			if len(batch) > 0 && len(BuildCompactPrompt(trial, options)) > maxChars {
				break
			}
			batch = trial
			i++
		}
		if len(batch) == 0 {
			// A single oversized candidate still ships alone; truncation would
			// silently drop evidence and break row correspondence.
			batch = append(batch, candidates[i])
			i++
		}
		batches = append(batches, batch)
	}
	return batches
}

// ParseCompactPrompt decodes the prompt tables used by tests and diagnostics.
// It returns candidates and category options without include server-only IDs.
func ParseCompactPrompt(prompt string) ([]Candidate, []CategoryOption, error) {
	sections := map[string]string{}
	current := ""
	var body strings.Builder
	flush := func() {
		if current != "" {
			sections[current] = body.String()
			body.Reset()
		}
	}
	for _, line := range strings.Split(prompt, "\n") {
		switch line {
		case "ACCOUNT", "CATEGORIES", "STATS", "EXAMPLES", "PRIOR", "TRANSACTIONS":
			flush()
			current = line
		default:
			if current != "" {
				body.WriteString(line)
				body.WriteByte('\n')
			}
		}
	}
	flush()
	readRows := func(name string) ([][]string, error) {
		raw, ok := sections[name]
		if !ok {
			return nil, ErrInvalidCompactPrompt
		}
		rows, err := csv.NewReader(strings.NewReader(strings.TrimSpace(raw))).ReadAll()
		if err != nil || len(rows) == 0 {
			return nil, ErrInvalidCompactPrompt
		}
		return rows, nil
	}
	catRows, err := readRows("CATEGORIES")
	if err != nil {
		return nil, nil, err
	}
	var options []CategoryOption
	for _, row := range catRows[1:] {
		if len(row) < 4 {
			return nil, nil, ErrInvalidCompactPrompt
		}
		count, _ := strconv.Atoi(row[3])
		options = append(options, CategoryOption{Slug: row[0], Name: row[1], Parent: row[2], Count: count})
	}
	txRows, err := readRows("TRANSACTIONS")
	if err != nil {
		return nil, nil, err
	}
	if len(txRows[0]) < 18 {
		return nil, nil, ErrInvalidCompactPrompt
	}
	candidates := make([]Candidate, 0, len(txRows)-1)
	for _, row := range txRows[1:] {
		if len(row) < 18 {
			return nil, nil, ErrInvalidCompactPrompt
		}
		ref, err := strconv.Atoi(row[0])
		if err != nil {
			return nil, nil, ErrInvalidCompactPrompt
		}
		count, _ := strconv.Atoi(row[10])
		pending, _ := strconv.ParseBool(row[12])
		var merchant *string
		if row[1] != "" {
			m := row[1]
			merchant = &m
		}
		var descriptions, amounts, dates []string
		if row[3] != "" {
			descriptions = strings.Split(row[3], " | ")
		}
		if row[16] != "" {
			amounts = strings.Split(row[16], " | ")
		}
		if row[17] != "" {
			dates = strings.Split(row[17], " | ")
		}
		candidates = append(candidates, Candidate{
			Ref: ref, MerchantName: merchant, TransactionName: row[2],
			Descriptions: descriptions, Bank: row[4], BankPrimary: row[5],
			BankKind: row[6], BankSubtype: row[7], BankConfidence: row[8],
			AmountSign: row[9], Count: count, Current: row[11], Pending: pending,
			Kind: row[13], Currency: row[14], Asset: row[15], Amounts: amounts, Dates: dates,
		})
	}
	if len(sections["ACCOUNT"]) > 0 {
		accRows, err := csv.NewReader(strings.NewReader(strings.TrimSpace(sections["ACCOUNT"]))).ReadAll()
		if err == nil && len(accRows) > 0 && len(accRows[0]) >= 3 {
			// Stored on every candidate for stable account grouping in tests.
			for i := range candidates {
				candidates[i].AccountType = accRows[0][0]
				candidates[i].Institution = accRows[0][1]
				candidates[i].AccountCurrency = accRows[0][2]
			}
		}
	}
	return candidates, options, nil
}
