package ai

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// PatternCategorizer suggests categories through any configured connection.
type PatternCategorizer struct {
	guidance                          string
	provider, apiKey, endpoint, model string
	effort                            string // "" keeps the model's default
	http                              *http.Client
}

func NewPatternCategorizer(p *service.ResolvedProvider) (categorization.Categorizer, error) {
	return NewPatternCategorizerWithTransport(p, nil)
}

// NewPatternCategorizerWithTransport is NewPatternCategorizer on a given
// transport; nil is the default one.
func NewPatternCategorizerWithTransport(p *service.ResolvedProvider, transport http.RoundTripper) (categorization.Categorizer, error) {
	if p.Model == "" {
		return nil, service.ErrCategorizationSettings
	}
	c := &PatternCategorizer{
		guidance: p.ClassificationPrompt, provider: p.Provider, apiKey: p.Token, model: p.Model, effort: p.Effort,
		http: &http.Client{
			Timeout: replyTimeout(p.Effort), Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	base := func(fallback, path string) string {
		if p.Endpoint != "" {
			fallback = p.Endpoint
		}
		return strings.TrimRight(fallback, "/") + path
	}
	switch p.Provider {
	case "openai":
		c.endpoint = base(DefaultOpenAIBaseURL, "/chat/completions")
	case "claude":
		c.endpoint = base(defaultClaudeEndpoint, "")
	case "ollama":
		c.endpoint = base(DefaultOllamaBaseURL, "/api/chat")
	default:
		return nil, service.ErrCategorizationSettings
	}
	return c, nil
}

var verdictFormat = listOf("verdicts", []string{"ref", "category_slug", "confidence"}, map[string]any{
	"ref": jsonType("integer"), "category_slug": jsonType("string"), "confidence": jsonType("number"),
	"reason": jsonType("string"), "new_name": jsonType("string"), "parent": jsonType("string"),
})

// Categorize returns the readable answers. With AnalysisInvalid the others
// were garbled; without it, an omitted candidate has no suggestion.
func (c *PatternCategorizer) Categorize(ctx context.Context, candidates []categorization.Candidate, options []categorization.CategoryOption) ([]categorization.Verdict, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	q := question{
		kind: "categorize", system: categorization.SystemPrompt(c.guidance),
		user: categorization.BuildCompactPrompt(candidates, options), format: verdictFormat,
	}
	text, err := c.complete(ctx, q)
	if err != nil {
		return nil, err
	}
	slugs := make(map[string]struct{}, len(options))
	for _, o := range options {
		slugs[o.Slug] = struct{}{}
	}
	rows := readVerdicts(text, len(candidates), slugs)
	verdicts := rows.verdicts()
	useExistingNames(verdicts, options)
	if rows.invalid > 0 {
		return verdicts, c.reject(ctx, q, rows.problem, "", len(verdicts), rows.invalid)
	}
	return verdicts, nil
}

// verdictRows collects answers by reference. Two answers for one reference
// contradict each other, so neither counts.
type verdictRows struct {
	slugs   map[string]struct{}
	seen    []bool
	byRef   []*categorization.Verdict
	problem string
	invalid int
}

func (r *verdictRows) reject(problem string) {
	if r.problem == "" {
		r.problem = problem
	}
	r.invalid++
}

func (r *verdictRows) add(v categorization.Verdict) {
	switch {
	case v.Ref < 0 || v.Ref >= len(r.seen):
		r.reject("bad_ref")
	case r.seen[v.Ref]:
		r.byRef[v.Ref] = nil
		r.reject("duplicate_ref")
	default:
		r.seen[v.Ref] = true
		switch {
		case !(v.Confidence >= 0 && v.Confidence <= 1):
			r.reject("bad_confidence")
		case !settleVerdict(&v, r.slugs):
			r.reject("unknown_category")
		default:
			r.byRef[v.Ref] = &v
		}
	}
}

func (r *verdictRows) verdicts() []categorization.Verdict {
	out := make([]categorization.Verdict, 0, len(r.byRef))
	for _, v := range r.byRef {
		if v != nil {
			out = append(out, *v)
		}
	}
	return out
}

// readVerdicts reads the CSV rows the prompt asks for, or the JSON object a
// constrained endpoint returns.
func readVerdicts(text string, count int, slugs map[string]struct{}) *verdictRows {
	out := &verdictRows{slugs: slugs, seen: make([]bool, count), byRef: make([]*categorization.Verdict, count)}
	s := unfence(text)
	if strings.HasPrefix(s, "{") {
		out.readJSON(object(s))
	} else {
		out.readCSV(s)
	}
	return out
}

func (r *verdictRows) readJSON(s string) {
	var wire struct {
		Verdicts []json.RawMessage `json:"verdicts"`
	}
	if json.Unmarshal([]byte(s), &wire) != nil || wire.Verdicts == nil {
		r.reject("json_envelope")
		return
	}
	for _, raw := range wire.Verdicts {
		var key struct {
			Ref *int `json:"ref"`
		}
		if json.Unmarshal(raw, &key) != nil || key.Ref == nil {
			r.reject("bad_ref")
			continue
		}
		var item struct {
			categorization.Verdict
			Confidence *float64 `json:"confidence"`
		}
		err := json.Unmarshal(raw, &item)
		v := item.Verdict
		v.Ref, v.Confidence = *key.Ref, -1
		if err == nil && item.Confidence != nil {
			v.Confidence = *item.Confidence
		}
		r.add(v)
	}
}

// readCSV keeps every complete row before a malformed one. A broken quote
// swallows the rest of the reply, so nothing after it is trusted.
func (r *verdictRows) readCSV(s string) {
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
		if len(row) == 1 && strings.TrimSpace(row[0]) == "" || first && strings.EqualFold(strings.TrimSpace(row[0]), "ref") {
			continue
		}
		if len(row) < 3 {
			r.reject("csv_fields")
			continue
		}
		v := categorization.Verdict{CategorySlug: row[1]}
		if v.Ref, err = strconv.Atoi(strings.TrimSpace(row[0])); err != nil {
			v.Ref = -1
		}
		if v.Confidence, err = strconv.ParseFloat(strings.TrimSpace(row[2]), 64); err != nil {
			v.Confidence = -1
		}
		if len(row) > 3 {
			v.NewName = row[3]
		}
		if len(row) > 4 {
			v.Parent = strings.TrimSpace(row[4])
		}
		if len(row) > 5 {
			v.Reason = strings.TrimSpace(strings.Join(row[5:], ","))
		}
		r.add(v)
	}
}

// settleVerdict reads the category a row names. A category outside the list is
// the model's proposal for a missing one, so it becomes a new-category verdict
// without a slug instead of an unusable row. An explicit "no category" is an
// answer too: it names nothing. It reports false only for a row it cannot read.
func settleVerdict(v *categorization.Verdict, slugs map[string]struct{}) bool {
	slug := strings.TrimSpace(v.CategorySlug)
	v.NewName = strings.TrimSpace(v.NewName)
	if _, known := slugs[slug]; known && slug != "" {
		v.CategorySlug = slug
		return true
	}
	v.CategorySlug = ""
	if v.NewName != "" {
		return true
	}
	switch strings.ToLower(slug) {
	case "", "none", "null", "n/a", "unknown", "uncertain", "uncategorized":
		*v = categorization.Verdict{Ref: v.Ref, Reason: strings.TrimSpace(v.Reason)}
		if v.Reason == "" {
			v.Reason = categorization.NoSuggestionReason
		}
		return true
	}
	words := strings.Join(strings.Fields(strings.NewReplacer("-", " ", "_", " ").Replace(slug)), " ")
	if words == "" || utf8.RuneCountInString(words) > service.MaxCategoryName {
		return false
	}
	v.NewName = cases.Title(language.English, cases.NoLower).String(words)
	return true
}

// useExistingNames turns a proposal for a category that is already listed into
// a verdict for that category. The parent has to match as well: the same name
// in another place is a different category, and creating it is the owner's call.
func useExistingNames(verdicts []categorization.Verdict, options []categorization.CategoryOption) {
	names := make(map[string]string, len(options))
	for _, o := range options {
		names[o.Slug] = o.Name
	}
	for i := range verdicts {
		v := &verdicts[i]
		if v.CategorySlug != "" || v.NewName == "" {
			continue
		}
		for _, o := range options {
			if strings.EqualFold(o.Name, v.NewName) && (v.Parent == o.Parent || o.Parent != "" && strings.EqualFold(v.Parent, names[o.Parent])) {
				v.CategorySlug, v.NewName, v.Parent = o.Slug, "", ""
				break
			}
		}
	}
}
