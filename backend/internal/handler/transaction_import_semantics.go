package handler

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"slices"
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

// csvFileInput builds what AI reads of a file: every line with a date, also of a
// note that moves nothing, with all of its cells, and each symbol with its name.
// A column that identifies a person or an account is never included, and neither
// is a text without a date, although its words can stand in the date column.
func csvFileInput(ext *ingestion.Extraction, needed []int) ai.CSVFile {
	m := ext.Mapping
	file := ai.CSVFile{Needed: needed, Mapping: map[string]string{}}
	for meaning, name := range map[string]string{
		"date": m.Date, "description": m.Description, "activity": m.Activity, "symbol": m.Symbol, "units": m.Quantity,
		"amount": m.Amount, "money out": m.Debit, "money in": m.Credit, "balance": m.Balance, "currency": m.Currency,
	} {
		if name != "" {
			file.Mapping[meaning] = name
		}
	}
	var lines []ingestion.ParsedRow
	for _, note := range ext.Notes {
		if note.Raw != nil {
			lines = append(lines, ingestion.ParsedRow{Line: note.Line, Date: note.Date, Raw: note.Raw})
		}
	}
	for _, row := range ext.Rows {
		if len(row.Raw) > 0 && !row.Date.IsZero() {
			lines = append(lines, row)
		}
	}
	slices.SortFunc(lines, func(a, b ingestion.ParsedRow) int { return a.Line - b.Line })
	cells := make([][]string, len(lines))
	for i, line := range lines {
		cells[i] = line.Raw
	}
	var kept []int
	for i, header := range ext.Headers {
		if !ingestion.SensitiveColumn(header, cells, i) {
			kept = append(kept, i)
			file.Columns = append(file.Columns, header)
		}
	}
	at := func(raw []string, name string) string {
		i := slices.IndexFunc(ext.Headers, func(h string) bool {
			return name != "" && strings.EqualFold(strings.TrimSpace(h), strings.TrimSpace(name))
		})
		if i < 0 || i >= len(raw) {
			return ""
		}
		return strings.TrimSpace(raw[i])
	}
	for _, line := range lines {
		row := ai.CSVRow{Line: line.Line, Cells: make([]string, len(kept))}
		for to, from := range kept {
			if from < len(line.Raw) {
				row.Cells[to] = strings.TrimSpace(line.Raw[from])
			}
		}
		file.Rows = append(file.Rows, row)
	}
	for _, row := range ext.Rows {
		if len(row.Raw) == 0 || row.Date.IsZero() || !row.Valid() && !row.ActivityUnresolved {
			continue // it names no security that this import can bring in
		}
		if code := strings.ToUpper(at(row.Raw, m.Symbol)); code != "" && !slices.ContainsFunc(file.Securities, func(s ai.CSVSecurity) bool { return s.Symbol == code }) {
			file.Securities = append(file.Securities, ai.CSVSecurity{Symbol: code, Name: cmp.Or(ext.Names[code], at(row.Raw, m.Description))})
		}
	}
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
