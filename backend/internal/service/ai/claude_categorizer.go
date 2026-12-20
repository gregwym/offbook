package ai

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// DefaultCategorizeMaxTokens includes reasoning as well as visible output.
// Deeper thinking raises the cap (categorization.MaxTokens).
const DefaultCategorizeMaxTokens = 2048

const categorizeSystemPrompt = categorization.LegacySystemPrompt

type PatternCategorizer struct {
	guidance                          string
	scan                              bool
	provider, apiKey, endpoint, model string
	// effort is the saved, validated explicit level; empty means Model
	// default and leaves every thinking field absent.
	effort string
	http   *http.Client
}

// Claude thinking fields (#954). Only models in the capability table get
// them.
type claudeCategorizeRequest struct {
	claudeExtractRequest
	Thinking     *claudeThinking     `json:"thinking,omitempty"`
	OutputConfig *claudeOutputConfig `json:"output_config,omitempty"`
}

type claudeThinking struct {
	Type string `json:"type"`
}

type claudeOutputConfig struct {
	Effort string `json:"effort"`
}

type ollamaCategorizeRequest struct {
	Model    string                   `json:"model"`
	Messages []ollamaMessage          `json:"messages"`
	Stream   bool                     `json:"stream"`
	Format   map[string]any           `json:"format"`
	Think    *ollamaThinkValue        `json:"think,omitempty"`
	Options  *ollamaCategorizeOptions `json:"options,omitempty"`
}

type ollamaCategorizeOptions struct {
	NumPredict  int     `json:"num_predict,omitempty"`
	Temperature float64 `json:"temperature"`
}

// categorizeTimeout leaves room for thinking before the answer.
func categorizeTimeout(effort string) time.Duration {
	switch effort {
	case categorization.EffortMinimal:
		return 60 * time.Second
	case categorization.EffortLow:
		return 90 * time.Second
	case categorization.EffortMedium:
		return 150 * time.Second
	case categorization.EffortHigh:
		return 240 * time.Second
	case categorization.EffortXHigh:
		return 300 * time.Second
	case categorization.EffortMax:
		return 360 * time.Second
	case "", categorization.EffortNone, categorization.OllamaThinkFalse:
		return 45 * time.Second
	default:
		// Future or unnamed explicit levels get the conservative ceiling.
		return 360 * time.Second
	}
}

func NewPatternCategorizer(p *service.ResolvedProvider) (categorization.Categorizer, error) {
	return NewPatternCategorizerWithTransport(p, nil)
}

// NewPatternCategorizerWithTransport builds the same categorizer as
// NewPatternCategorizer with a replacement HTTP transport. A nil transport
// keeps the default network transport; timeout and no-redirect rules are
// unchanged. Isolated tests use this to capture the exact serialized request
// without network access.
func NewPatternCategorizerWithTransport(p *service.ResolvedProvider, transport http.RoundTripper) (categorization.Categorizer, error) {
	// Global keyless compatible endpoints are allowed; legacy callers still
	// require a persisted token because they predate that setting.
	if p.Since == nil || p.Model == "" || (p.Token == "" && p.Key == "" && p.Provider != "ollama") {
		return nil, service.ErrCategorizationSettings
	}
	effort := p.Effort
	c := &PatternCategorizer{guidance: p.ClassificationPrompt, scan: p.ScanAnalysis, provider: p.Provider, apiKey: p.Token, endpoint: p.Endpoint, model: p.Model, effort: effort, http: &http.Client{Timeout: categorizeTimeout(effort), Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	switch p.Provider {
	case "openai":
		if c.endpoint == "" {
			c.endpoint = DefaultOpenAIBaseURL
		}
		c.endpoint = strings.TrimRight(c.endpoint, "/") + "/chat/completions"
	case "claude":
		if c.endpoint == "" {
			c.endpoint = defaultClaudeEndpoint
		}
	case "ollama":
		if c.endpoint == "" {
			c.endpoint = DefaultOllamaBaseURL
		}
		c.endpoint = strings.TrimRight(c.endpoint, "/")
	default:
		return nil, service.ErrCategorizationSettings
	}
	return c, nil
}

func (c *PatternCategorizer) Name() string { return c.provider }

// Categorize returns only unambiguous suggestions alongside AnalysisInvalid.
// With that error, omitted references are not abstentions.
func (c *PatternCategorizer) Categorize(ctx context.Context, candidates []categorization.Candidate, options []categorization.CategoryOption) ([]categorization.Verdict, error) {
	if len(candidates) == 0 {
		return nil, nil
	}
	validSlugs := make(map[string]struct{}, len(options))
	for _, o := range options {
		validSlugs[o.Slug] = struct{}{}
	}

	reqBody, _ := c.requestBody(candidates, options)
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("ai: marshal categorize request: %w", err)
	}

	target := c.endpoint
	if c.provider == "ollama" {
		target = strings.TrimRight(c.endpoint, "/") + "/api/chat"
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(raw))
	if err != nil {
		return nil, service.AnalysisRejected
	}
	httpReq.Header.Set("Content-Type", "application/json")
	switch c.provider {
	case "openai":
		if c.apiKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
		}
	case "ollama":
	default:
		httpReq.Header.Set("x-api-key", c.apiKey)
		httpReq.Header.Set("anthropic-version", anthropicVersion)
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, categorizationTransportError(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return nil, categorizationTransportError(err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, errors.Join(service.AnalysisDenied, ErrUnauthorized)
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		return nil, service.AnalysisRejected
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return nil, service.AnalysisTimeout
	case http.StatusTooManyRequests:
		var envelope struct{ Error struct{ Code string } }
		if json.Unmarshal(body, &envelope) == nil && envelope.Error.Code == "insufficient_quota" {
			return nil, service.AnalysisQuota
		}
		return nil, service.AnalysisLimited
	default:
		return nil, service.AnalysisUnavailable
	}
	var text, finishReason string
	switch c.provider {
	case "openai":
		var reply struct {
			Choices []struct {
				Message      openAIMessage
				FinishReason string `json:"finish_reason"`
			}
		}
		if json.Unmarshal(body, &reply) != nil || len(reply.Choices) != 1 {
			return nil, logCategorizeReject(ctx, c.provider, "envelope", "envelope_json", "", 0, 0)
		}
		choice := reply.Choices[0]
		finishReason = choice.FinishReason
		if choice.FinishReason == "length" {
			return nil, service.AnalysisTruncated
		}
		if choice.FinishReason != "stop" {
			return nil, logCategorizeReject(ctx, c.provider, "unexpected_finish_reason", "", finishReason, 0, 0)
		}
		text = choice.Message.Content
	case "ollama":
		var reply struct {
			Message    ollamaMessage
			Done       bool
			DoneReason string `json:"done_reason"`
			Error      string `json:"error"`
		}
		if json.Unmarshal(body, &reply) != nil || !reply.Done || reply.Error != "" {
			return nil, logCategorizeReject(ctx, c.provider, "envelope", "envelope_json", "", 0, 0)
		}
		finishReason = reply.DoneReason
		if reply.DoneReason == "length" {
			return nil, service.AnalysisTruncated
		}
		text = reply.Message.Content
	default:
		var reply claudeExtractResponse
		if json.Unmarshal(body, &reply) != nil {
			return nil, logCategorizeReject(ctx, c.provider, "envelope", "envelope_json", "", 0, 0)
		}
		finishReason = reply.StopReason
		if reply.StopReason == "max_tokens" {
			return nil, service.AnalysisTruncated
		}
		if reply.StopReason != "end_turn" {
			return nil, logCategorizeReject(ctx, c.provider, "unexpected_finish_reason", "", finishReason, 0, 0)
		}
		text = reply.text()
	}
	verdicts, report, err := parseCategorizeJSONReport(text, len(candidates), validSlugs)
	useExistingNames(verdicts, options)
	if err != nil {
		return verdicts, logCategorizeReject(ctx, c.provider, "parse_error", report.parseError, finishReason, len(verdicts), report.invalidLines)
	}
	return verdicts, nil
}

// logCategorizeReject logs why a provider reply was unusable without logging
// its content, so a failed batch can be traced from server logs alone.
func logCategorizeReject(ctx context.Context, provider, reason, parseError, finishReason string, validLines, invalidLines int) error {
	batch := categorization.AnalysisBatch(ctx)
	log.Printf("ai: categorize reply rejected provider=%s job=%d batch=%d failure=%s reason=%s parse_error=%s finish_reason=%s valid_lines=%d invalid_lines=%d",
		provider, batch.JobID, batch.Sequence, service.AnalysisInvalid, reason, parseError, finishReason, validLines, invalidLines)
	return service.AnalysisInvalid
}

// requestBody builds the provider payload Categorize sends and returns its
// max output token cap (including reasoning when the effort enables it).
func (c *PatternCategorizer) requestBody(candidates []categorization.Candidate, options []categorization.CategoryOption) (any, int) {
	userPrompt := buildCategorizeUserPrompt(candidates, options)
	system := categorizeSystemPrompt
	if c.scan {
		userPrompt = categorization.BuildCompactPrompt(candidates, options)
		system = categorization.SystemPrompt(c.guidance)
		if c.provider == "ollama" {
			system += "\nThis constrained endpoint must return the same fields inside the provided verdicts JSON schema."
		}
	}
	maxTokens := DefaultCategorizeMaxTokens
	if c.effort != "" {
		maxTokens = categorization.MaxTokens(c.effort)
	}
	switch c.provider {
	case "openai":
		request := map[string]any{"model": c.model, "max_completion_tokens": maxTokens, "messages": []openAIMessage{{Role: "system", Content: system}, {Role: "user", Content: userPrompt}}}
		// Only models checked against the documentation get the parameter;
		// others may reject it.
		if c.effort != "" {
			request["reasoning_effort"] = c.effort
		}
		return request, maxTokens
	case "ollama":
		return ollamaCategorizeRequest{
			Model: c.model,
			Messages: []ollamaMessage{
				{Role: "system", Content: system},
				{Role: "user", Content: userPrompt},
			},
			Stream: false,
			Format: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"verdicts": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"ref":           map[string]any{"type": "integer"},
								"category_slug": map[string]any{"type": "string"},
								"confidence":    map[string]any{"type": "number"},
								"reason":        map[string]any{"type": "string"},
								"new_name":      map[string]any{"type": "string"},
								"parent":        map[string]any{"type": "string"},
							},
							"required": []string{"ref", "category_slug", "confidence"},
						},
					},
				},
				"required": []string{"verdicts"},
			},
			Think:   newOllamaThinkValue(c.effort),
			Options: &ollamaCategorizeOptions{NumPredict: maxTokens, Temperature: 0},
		}, maxTokens
	default:
		request := claudeCategorizeRequest{claudeExtractRequest: claudeExtractRequest{
			Model:     c.model,
			MaxTokens: maxTokens,
			System:    system,
			Messages: []claudeExtractMessage{{
				Role:    "user",
				Content: []claudeContentBlock{{Type: "text", Text: userPrompt}},
			}},
		}}
		switch c.effort {
		case "":
		case categorization.EffortNone:
			// Disabling thinking is accepted only at effort high or
			// below, so pin the lowest effort with it.
			request.Thinking = &claudeThinking{Type: "disabled"}
			request.OutputConfig = &claudeOutputConfig{Effort: categorization.EffortLow}
		default:
			request.Thinking = &claudeThinking{Type: "adaptive"}
			request.OutputConfig = &claudeOutputConfig{Effort: c.effort}
		}
		return request, maxTokens
	}
}

// CategorizeRequestBound returns a conservative input token upper bound and
// the exact output token cap (including reasoning) for the payload Categorize
// would send with p. It builds the same serialized payload without sending
// anything. Each token covers at least one byte, so the serialized payload
// length bounds content tokens; a small fixed allowance covers provider chat
// framing and special tokens added outside the payload.
func CategorizeRequestBound(p *service.ResolvedProvider, candidates []categorization.Candidate, options []categorization.CategoryOption) (inputTokens int, outputTokens int, err error) {
	if p == nil || p.Model == "" {
		return 0, 0, service.ErrCategorizationSettings
	}
	c := &PatternCategorizer{guidance: p.ClassificationPrompt, scan: p.ScanAnalysis, provider: p.Provider, model: p.Model, effort: p.Effort}
	reqBody, maxTokens := c.requestBody(candidates, options)
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return 0, 0, fmt.Errorf("ai: marshal categorize request: %w", err)
	}
	const providerFramingTokenAllowance = 64
	return len(raw) + providerFramingTokenAllowance, maxTokens, nil
}

func categorizationTransportError(err error) error {
	var networkError net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkError) && networkError.Timeout()) {
		return service.AnalysisTimeout
	}
	return service.AnalysisUnavailable
}

func buildCategorizeUserPrompt(candidates []categorization.Candidate, options []categorization.CategoryOption) string {
	raw, _ := json.Marshal(struct {
		Categories []categorization.CategoryOption `json:"categories"`
		Patterns   []categorization.Candidate      `json:"patterns"`
	}{options, candidates})
	return string(raw)
}

// parseCategorizeJSON tolerates a leading/trailing markdown fence or stray
// prose by extracting the outermost {...} object before unmarshaling — same
// tolerant approach as parseExtractionJSON.
func parseCategorizeJSON(text string, count int, slugs map[string]struct{}) ([]categorization.Verdict, error) {
	verdicts, _, err := parseCategorizeJSONReport(text, count, slugs)
	return verdicts, err
}

type verdictParseReport struct {
	parseError   string
	invalidLines int
}

func (r *verdictParseReport) reject(kind string) {
	if r.parseError == "" {
		r.parseError = kind
	}
	r.invalidLines++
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
		v.EnsureNoSuggestionReason()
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
		parent := strings.TrimSpace(v.Parent)
		for _, o := range options {
			if strings.EqualFold(o.Name, v.NewName) && (parent == o.Parent || o.Parent != "" && strings.EqualFold(parent, names[o.Parent])) {
				v.CategorySlug, v.NewName, v.Parent = o.Slug, "", ""
				break
			}
		}
	}
}

func parseCategorizeJSONReport(text string, count int, slugs map[string]struct{}) ([]categorization.Verdict, verdictParseReport, error) {
	var report verdictParseReport
	s := strings.TrimSpace(text)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```csv")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") {
		return parseCompactVerdictCSVReport(s, count, slugs)
	}
	if start := strings.IndexByte(s, '{'); start > 0 {
		if end := strings.LastIndexByte(s, '}'); end >= start {
			s = s[start : end+1]
		}
	}
	var wire struct {
		Verdicts []json.RawMessage `json:"verdicts"`
	}
	if json.Unmarshal([]byte(s), &wire) != nil || wire.Verdicts == nil {
		report.reject("json_envelope")
		return nil, report, service.AnalysisInvalid
	}
	var failure error
	seen := make([]bool, count)
	byRef := make([]*categorization.Verdict, count)
	for _, raw := range wire.Verdicts {
		var key struct {
			Ref *int `json:"ref"`
		}
		if json.Unmarshal(raw, &key) != nil || key.Ref == nil || *key.Ref < 0 || *key.Ref >= count {
			failure = service.AnalysisInvalid
			report.reject("bad_ref")
			continue
		}
		ref := *key.Ref
		if seen[ref] {
			// A duplicate invalidates both answers, regardless of their order.
			byRef[ref] = nil
			failure = service.AnalysisInvalid
			report.reject("duplicate_ref")
			continue
		}
		seen[ref] = true
		var item struct {
			categorization.Verdict
			Confidence *float64 `json:"confidence"`
		}
		err := json.Unmarshal(raw, &item)
		if err != nil || item.Confidence == nil || *item.Confidence < 0 || *item.Confidence > 1 {
			failure = service.AnalysisInvalid
			if err != nil {
				report.reject("bad_row")
			} else {
				report.reject("bad_confidence")
			}
			continue
		}
		item.Verdict.Confidence = *item.Confidence
		if !settleVerdict(&item.Verdict, slugs) {
			failure = service.AnalysisInvalid
			report.reject("unknown_category")
			continue
		}
		byRef[ref] = &item.Verdict
	}
	out := make([]categorization.Verdict, 0, len(wire.Verdicts))
	for _, v := range byRef {
		if v != nil {
			out = append(out, *v)
		}
	}
	return out, report, failure
}

// parseCompactVerdictCSVReport parses the compact response table requested
// for active Organize and automatic classification. Omitted refs are abstentions;
// malformed rows and duplicates return AnalysisInvalid while preserving other
// unambiguous rows for the caller's partial-preview policy.
func parseCompactVerdictCSVReport(s string, count int, slugs map[string]struct{}) ([]categorization.Verdict, verdictParseReport, error) {
	var report verdictParseReport
	if strings.TrimSpace(s) == "" {
		return nil, report, nil
	}
	reader := csv.NewReader(strings.NewReader(s))
	reader.FieldsPerRecord = -1
	// Keep every complete record before a malformed one. A broken quote
	// swallows the rest of the reply, so nothing after it is trusted.
	var rows [][]string
	var failure error
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			failure = service.AnalysisInvalid
			report.reject("csv_parse")
			break
		}
		rows = append(rows, row)
	}
	seen := make([]bool, count)
	byRef := make([]*categorization.Verdict, count)
	first := true
	for _, row := range rows {
		if len(row) == 0 || (len(row) == 1 && strings.TrimSpace(row[0]) == "") {
			continue
		}
		if first {
			first = false
			if strings.EqualFold(strings.TrimSpace(row[0]), "ref") && len(row) > 1 && strings.EqualFold(strings.TrimSpace(row[1]), "category_slug") {
				continue
			}
		}
		if len(row) < 3 {
			failure = service.AnalysisInvalid
			report.reject("csv_fields")
			continue
		}
		ref, rerr := strconv.Atoi(strings.TrimSpace(row[0]))
		if rerr != nil || ref < 0 || ref >= count {
			failure = service.AnalysisInvalid
			report.reject("bad_ref")
			continue
		}
		if seen[ref] {
			byRef[ref] = nil
			failure = service.AnalysisInvalid
			report.reject("duplicate_ref")
			continue
		}
		seen[ref] = true
		confidence, cerr := strconv.ParseFloat(strings.TrimSpace(row[2]), 64)
		if cerr != nil || confidence < 0 || confidence > 1 || confidence != confidence {
			failure = service.AnalysisInvalid
			report.reject("bad_confidence")
			continue
		}
		v := categorization.Verdict{Ref: ref, CategorySlug: row[1], Confidence: confidence}
		if len(row) > 3 {
			v.NewName = strings.TrimSpace(row[3])
		}
		if len(row) > 4 {
			v.Parent = strings.TrimSpace(row[4])
		}
		if len(row) > 5 {
			v.Reason = strings.TrimSpace(strings.Join(row[5:], ","))
		}
		if !settleVerdict(&v, slugs) {
			failure = service.AnalysisInvalid
			report.reject("unknown_category")
			continue
		}
		byRef[ref] = &v
	}
	out := make([]categorization.Verdict, 0, len(rows))
	for _, v := range byRef {
		if v != nil {
			out = append(out, *v)
		}
	}
	return out, report, failure
}
