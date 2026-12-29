package handler

import (
	"bytes"
	"context"
	"errors"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// normalizeReviewActivities keeps only supported activity choices keyed by a
// source line. The choice never carries an amount or quantity; those still
// come from the uploaded file.
func normalizeReviewActivities(in map[int]string) map[int]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[int]string, len(in))
	for line, raw := range in {
		if line <= 0 {
			continue
		}
		if activity := ingestion.NormalizeActivityChoice(raw); activity != "" {
			out[line] = activity
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// csvUnresolvedLines are rows whose date and amount parsed but whose activity
// local rules could not settle. In an investment account that includes money
// with a word no rule knows. Such lines with the same words and direction are
// one question: the line that is asked keeps the others in the second result.
func csvUnresolvedLines(ext *ingestion.Extraction, portfolio bool) ([]int, map[int][]int) {
	if ext == nil {
		return nil, nil
	}
	type wording struct {
		activity, description string
		out                   bool
	}
	var needed []int
	asked, alike := map[wording]int{}, map[int][]int{}
	for _, row := range ext.Rows {
		switch {
		case row.Err != "" && row.ActivityUnresolved:
			needed = append(needed, row.Line)
		case portfolio && row.Undecided():
			key := wording{row.Stated, row.Description, row.Amount.IsNegative()}
			if first, ok := asked[key]; ok {
				alike[first] = append(alike[first], row.Line)
				continue
			}
			asked[key] = row.Line
			needed = append(needed, row.Line)
		}
	}
	return needed, alike
}

// csvSemanticInput builds the minimal transaction fields for AI activity
// interpretation from the resolved column mapping. Account/card identifiers
// and unrelated columns are never included.
func csvSemanticInput(ext *ingestion.Extraction, needed []int) []ai.CSVActivityRow {
	if ext == nil || len(needed) == 0 {
		return nil
	}
	allowed := make(map[int]bool, len(needed))
	for _, line := range needed {
		allowed[line] = true
	}
	find := func(name string) int {
		name = strings.TrimSpace(name)
		if name == "" {
			return -1
		}
		for i, header := range ext.Headers {
			if strings.EqualFold(strings.TrimSpace(header), name) {
				return i
			}
		}
		return -1
	}
	m := ext.Mapping
	date, description := find(m.Date), find(m.Description)
	activity, symbol, quantity := find(m.Activity), find(m.Symbol), find(m.Quantity)
	amount, debit, credit := find(m.Amount), find(m.Debit), find(m.Credit)
	rows := make([]ai.CSVActivityRow, 0, len(needed))
	for _, row := range ext.Rows {
		if len(row.Raw) == 0 || !allowed[row.Line] {
			continue
		}
		at := func(i int) string {
			if i < 0 || i >= len(row.Raw) {
				return ""
			}
			return strings.TrimSpace(row.Raw[i])
		}
		rows = append(rows, ai.CSVActivityRow{
			Line: row.Line, Date: at(date), Description: at(description), Activity: at(activity),
			Symbol: at(symbol), Quantity: at(quantity), Amount: at(amount), Debit: at(debit), Credit: at(credit),
		})
	}
	return rows
}

// applyCSVActivityDecisions re-parses the original bytes with the validated
// activity choices. Every proposed line is checked against the file's own
// values; missing, duplicate, out-of-range or contradictory answers are simply
// dropped so those rows remain unresolved for an inline choice.
func applyCSVActivityDecisions(data []byte, mapping ingestion.ColumnMapping, existing, proposed map[int]string, needed []int) (map[int]string, *ingestion.ParseResult, map[int]string) {
	base := make(map[int]string, len(existing))
	for line, activity := range existing {
		base[line] = activity
	}
	if len(proposed) == 0 {
		return base, nil, nil
	}
	allowed := make(map[int]bool, len(needed))
	for _, line := range needed {
		allowed[line] = true
	}
	working := make(map[int]string, len(base)+len(proposed))
	for line, activity := range base {
		working[line] = activity
	}
	accepted := map[int]string{}
	for line, raw := range proposed {
		if !allowed[line] {
			continue
		}
		if _, fixed := base[line]; fixed {
			continue
		}
		if activity := ingestion.NormalizeActivityChoice(raw); activity != "" {
			working[line] = activity
			accepted[line] = activity
		}
	}
	for len(accepted) > 0 {
		parsed, err := ingestion.ParseWithActivities(bytes.NewReader(data), mapping, working)
		if err != nil {
			return base, nil, nil
		}
		bad := false
		for line := range accepted {
			valid := false
			for i := range parsed.Rows {
				if parsed.Rows[i].Line == line {
					valid = parsed.Rows[i].Valid()
					break
				}
			}
			if !valid {
				delete(accepted, line)
				delete(working, line)
				bad = true
			}
		}
		if !bad {
			return working, parsed, accepted
		}
	}
	return base, nil, nil
}

// interpretCSVActivities asks the configured Statement extraction target to
// explain the requested lines. It records the same consent and dispatch audit
// before sending. Any unavailable or invalid answer leaves the valid preview
// result intact and its uncertain rows visible.
func (h *TransactionHandler) interpretCSVActivities(c *gin.Context, userID, accountID int64, doc ingestion.Document, ext *ingestion.Extraction, needed []int) (map[int]string, error) {
	if h.globalAI == nil || ext == nil || len(needed) == 0 {
		return nil, nil
	}
	version := strings.TrimSpace(c.PostForm("config_version"))
	resolved, err := h.globalAI.ResolveVersion(c.Request.Context(), model.AIUseCaseStatementExtraction, version)
	if err != nil || resolved == nil {
		return nil, nil
	}
	rows := csvSemanticInput(ext, needed)
	if len(rows) == 0 {
		return nil, nil
	}
	audit, err := h.svc.StartCSVMappingAudit(c.Request.Context(), userID, accountID, resolved.ConnectionID, resolved.Provider, version, sanitizeUploadName(doc.Filename))
	if err != nil {
		if errors.Is(err, service.ErrAccountNotFound) {
			return nil, err
		}
		return nil, nil
	}
	if err := h.svc.MarkCSVMappingDispatched(c.Request.Context(), userID, audit.ID); err != nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), csvMappingTimeout)
	defer cancel()
	decisions, err := ai.SuggestCSVActivities(ctx, resolved, rows, needed)
	if err != nil {
		return nil, nil
	}
	_, _ = h.svc.MarkCSVMappingAnswered(c.Request.Context(), userID, audit.ID)
	return decisions, nil
}
