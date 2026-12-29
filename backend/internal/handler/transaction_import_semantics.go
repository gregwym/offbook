package handler

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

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

// csvFileInput builds what AI reads of a file from the resolved column mapping:
// the transaction fields of every line with a date, also of a note that moves
// nothing, and each symbol with its name. Account and card identifiers,
// unrelated columns and a text without a date are never included, although its
// words can stand in the date column.
func csvFileInput(ext *ingestion.Extraction, needed []int) ai.CSVFile {
	find := func(name string) int {
		name = strings.TrimSpace(name)
		if name == "" {
			return -1
		}
		return slices.IndexFunc(ext.Headers, func(header string) bool { return strings.EqualFold(strings.TrimSpace(header), name) })
	}
	m := ext.Mapping
	description := find(m.Description)
	activity, symbol, quantity := find(m.Activity), find(m.Symbol), find(m.Quantity)
	amount, debit, credit := find(m.Amount), find(m.Debit), find(m.Credit)
	file := ai.CSVFile{Needed: needed}
	read := func(n int, day time.Time, raw []string) ai.CSVRow {
		at := func(i int) string {
			if i < 0 || i >= len(raw) {
				return ""
			}
			return strings.TrimSpace(raw[i])
		}
		return ai.CSVRow{
			Line: n, Date: day.Format(time.DateOnly), Description: at(description), Activity: at(activity),
			Symbol: at(symbol), Quantity: at(quantity), Amount: at(amount), Debit: at(debit), Credit: at(credit),
		}
	}
	for _, note := range ext.Notes {
		if note.Raw != nil {
			file.Rows = append(file.Rows, read(note.Line, note.Date, note.Raw))
		}
	}
	for _, row := range ext.Rows {
		if len(row.Raw) == 0 || row.Date.IsZero() {
			continue
		}
		line := read(row.Line, row.Date, row.Raw)
		file.Rows = append(file.Rows, line)
		if !row.Valid() && !row.ActivityUnresolved {
			continue // it names no security that this import can bring in
		}
		if code := strings.ToUpper(line.Symbol); code != "" && !slices.ContainsFunc(file.Securities, func(s ai.CSVSecurity) bool { return s.Symbol == code }) {
			file.Securities = append(file.Securities, ai.CSVSecurity{Symbol: code, Name: cmp.Or(ext.Names[code], line.Description)})
		}
	}
	slices.SortFunc(file.Rows, func(a, b ai.CSVRow) int { return a.Line - b.Line })
	return file
}

// readsBetterWithAI: the preview leaves a question that the words of the file
// can answer, or takes a security below zero.
func readsBetterWithAI(res *service.ImportResult) bool {
	return len(res.Oversold) > 0 || slices.ContainsFunc(res.AssetTypes, func(t service.AssetTypePreview) bool { return t.Kind == "" })
}

// applyCSVActivityDecisions re-parses the original bytes with the validated
// activity choices. Every proposed line is checked against the file's own
// values; missing, duplicate, out-of-range or contradictory answers are simply
// dropped so those rows remain unresolved for an inline choice. A trade whose
// units the file does not print stays open too: as plain money it would look
// done while the holding is wrong.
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
					valid = parsed.Rows[i].Valid() || parsed.Rows[i].TradeWithoutUnits()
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

// readCSVWithAI asks the configured Statement extraction target what the file
// means. It records the same consent and dispatch audit before sending. Any
// unavailable or invalid answer leaves the valid preview result intact and its
// questions visible, and res says so.
func (h *TransactionHandler) readCSVWithAI(c *gin.Context, userID, accountID int64, doc ingestion.Document, ext *ingestion.Extraction, needed []int, res *service.ImportResult) (*ai.CSVReading, error) {
	if h.globalAI == nil {
		return nil, nil
	}
	version := strings.TrimSpace(c.PostForm("config_version"))
	resolved, err := h.globalAI.ResolveVersion(c.Request.Context(), model.AIUseCaseStatementExtraction, version)
	if err != nil || resolved == nil {
		return nil, nil
	}
	file := csvFileInput(ext, needed)
	if len(file.Rows) == 0 {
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
	ctx, cancel := context.WithTimeout(c.Request.Context(), csvFileTimeout)
	defer cancel()
	reading, err := ai.ReadCSVFile(ctx, resolved, file)
	if err != nil {
		res.AIFailed = "all"
		return nil, nil
	}
	_, _ = h.svc.MarkCSVMappingAnswered(c.Request.Context(), userID, audit.ID)
	return reading, nil
}
