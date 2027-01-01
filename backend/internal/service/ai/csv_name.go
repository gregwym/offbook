package ai

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

var csvNameFormat = listOf("names", []string{"ref", "name"}, map[string]any{
	"ref": jsonType("integer"), "name": jsonType("string"),
})

// NameCSV asks the configured model for short readable names for the
// descriptions of entries imported from a file. It shares the same client and
// transport as Categorize. On a partly garbled reply it returns the valid names
// with AnalysisInvalid.
func (c *PatternCategorizer) NameCSV(ctx context.Context, candidates []categorization.NameCandidate, used []string) ([]categorization.NameVerdict, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	q := question{
		kind: "file names", system: categorization.CSVNameSystemPrompt,
		user: categorization.BuildCSVNamePrompt(candidates, used), format: csvNameFormat,
	}
	text, err := c.complete(ctx, q)
	if err != nil {
		return nil, err
	}
	rows := readNameVerdicts(text, len(candidates))
	names := rows.verdicts()
	if rows.invalid > 0 {
		return names, c.reject(ctx, q, rows.problem, "", len(names), rows.invalid)
	}
	return names, nil
}

type nameRows struct {
	seen    []bool
	byRef   []*categorization.NameVerdict
	problem string
	invalid int
}

func (r *nameRows) reject(problem string) {
	if r.problem == "" {
		r.problem = problem
	}
	r.invalid++
}

func (r *nameRows) add(v categorization.NameVerdict) {
	name := categorization.NormalizeCSVDisplayName(v.Name)
	switch {
	case v.Ref < 0 || v.Ref >= len(r.seen):
		r.reject("bad_ref")
	case r.seen[v.Ref]:
		r.byRef[v.Ref] = nil
		r.reject("duplicate_ref")
	case name == "":
		r.reject("bad_name")
	default:
		r.seen[v.Ref] = true
		v.Name = name
		r.byRef[v.Ref] = &v
	}
}

func (r *nameRows) verdicts() []categorization.NameVerdict {
	out := make([]categorization.NameVerdict, 0, len(r.byRef))
	for _, v := range r.byRef {
		if v != nil {
			out = append(out, *v)
		}
	}
	return out
}

func readNameVerdicts(text string, count int) *nameRows {
	out := &nameRows{seen: make([]bool, count), byRef: make([]*categorization.NameVerdict, count)}
	s := unfence(text)
	if strings.HasPrefix(s, "{") {
		out.readJSON(s)
	} else {
		out.readCSV(s)
	}
	return out
}

func (r *nameRows) readJSON(s string) {
	var wire struct {
		Names []json.RawMessage `json:"names"`
	}
	if json.Unmarshal([]byte(s), &wire) != nil || wire.Names == nil {
		r.reject("json_envelope")
		return
	}
	for _, raw := range wire.Names {
		var item struct {
			Ref  *int   `json:"ref"`
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &item) != nil || item.Ref == nil {
			r.reject("bad_ref")
			continue
		}
		r.add(categorization.NameVerdict{Ref: *item.Ref, Name: item.Name})
	}
}

func (r *nameRows) readCSV(s string) {
	reader := csv.NewReader(strings.NewReader(s))
	reader.FieldsPerRecord = -1
	for first := true; ; first = false {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return
		}
		if err != nil {
			r.reject("csv_parse")
			return
		}
		trimmed := make([]string, len(row))
		for i, cell := range row {
			trimmed[i] = strings.TrimSpace(cell)
		}
		if len(trimmed) == 1 && trimmed[0] == "" || first && len(trimmed) >= 2 && strings.EqualFold(trimmed[0], "ref") && strings.EqualFold(trimmed[1], "name") {
			continue
		}
		if len(trimmed) < 2 {
			r.reject("csv_fields")
			continue
		}
		ref, err := strconv.Atoi(trimmed[0])
		if err != nil {
			ref = -1
		}
		r.add(categorization.NameVerdict{Ref: ref, Name: strings.Join(trimmed[1:], ",")})
	}
}
