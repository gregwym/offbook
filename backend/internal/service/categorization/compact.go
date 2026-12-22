package categorization

import (
	"bytes"
	"encoding/csv"
	"strconv"
	"strings"
)

// MaxCompactPromptChars keeps manual, automatic and estimated account batches
// on the same serializer split rule. It is a character budget, not a model
// claim; callers also keep the configured candidate count limit.
const MaxCompactPromptChars = 32000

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
