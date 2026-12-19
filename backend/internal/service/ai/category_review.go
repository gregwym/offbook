package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func (c *PatternCategorizer) reviewRequestBody(input categorization.CategoryReviewInput) (any, int) {
	system := categorization.CategoryReviewSystemPrompt
	user := categorization.BuildCategoryReviewPrompt(input)
	maxTokens := DefaultCategorizeMaxTokens
	if c.effort != "" {
		maxTokens = categorization.MaxTokens(c.effort)
	}
	switch c.provider {
	case "openai":
		request := map[string]any{
			"model": c.model, "max_completion_tokens": maxTokens,
			"messages": []openAIMessage{{Role: "system", Content: system}, {Role: "user", Content: user}},
		}
		if c.effort != "" {
			request["reasoning_effort"] = c.effort
		}
		return request, maxTokens
	case "ollama":
		return ollamaCategorizeRequest{
			Model: c.model,
			Messages: []ollamaMessage{
				{Role: "system", Content: system + "\nReturn the same fields inside the provided suggestions JSON schema."},
				{Role: "user", Content: user},
			},
			Stream: false,
			Format: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"suggestions": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"action":          map[string]any{"type": "string"},
								"category_slug":   map[string]any{"type": "string"},
								"new_name":        map[string]any{"type": "string"},
								"new_parent_slug": map[string]any{"type": "string"},
								"target_slug":     map[string]any{"type": "string"},
								"reason":          map[string]any{"type": "string"},
								"examples":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								"confidence":      map[string]any{"type": "number"},
							},
							"required": []string{"action", "category_slug", "reason", "confidence"},
						},
					},
				},
				"required": []string{"suggestions"},
			},
			Think:   newOllamaThinkValue(c.effort),
			Options: &ollamaCategorizeOptions{NumPredict: maxTokens, Temperature: 0},
		}, maxTokens
	default:
		request := claudeCategorizeRequest{claudeExtractRequest: claudeExtractRequest{
			Model: c.model, MaxTokens: maxTokens, System: system,
			Messages: []claudeExtractMessage{{Role: "user", Content: []claudeContentBlock{{Type: "text", Text: user}}}},
		}}
		switch c.effort {
		case "":
		case categorization.EffortNone:
			request.Thinking = &claudeThinking{Type: "disabled"}
			request.OutputConfig = &claudeOutputConfig{Effort: categorization.EffortLow}
		default:
			request.Thinking = &claudeThinking{Type: "adaptive"}
			request.OutputConfig = &claudeOutputConfig{Effort: c.effort}
		}
		return request, maxTokens
	}
}

// ReviewCategories asks the configured model for one global summary of
// possible existing-category improvements. It returns only parsed suggestions;
// the caller validates them against owner-visible categories and usage.
func (c *PatternCategorizer) ReviewCategories(ctx context.Context, input categorization.CategoryReviewInput) ([]categorization.CategoryReviewSuggestion, error) {
	if len(input.Categories) == 0 {
		return nil, nil
	}
	reqBody, _ := c.reviewRequestBody(input)
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, service.AnalysisRejected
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
			return nil, logCategoryReviewReject(ctx, c.provider, "envelope", "envelope_json", "", 0, 0)
		}
		choice := reply.Choices[0]
		finishReason = choice.FinishReason
		if choice.FinishReason == "length" {
			return nil, service.AnalysisTruncated
		}
		if choice.FinishReason != "stop" {
			return nil, logCategoryReviewReject(ctx, c.provider, "unexpected_finish_reason", "", finishReason, 0, 0)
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
			return nil, logCategoryReviewReject(ctx, c.provider, "envelope", "envelope_json", "", 0, 0)
		}
		finishReason = reply.DoneReason
		if reply.DoneReason == "length" {
			return nil, service.AnalysisTruncated
		}
		text = reply.Message.Content
	default:
		var reply claudeExtractResponse
		if json.Unmarshal(body, &reply) != nil {
			return nil, logCategoryReviewReject(ctx, c.provider, "envelope", "envelope_json", "", 0, 0)
		}
		finishReason = reply.StopReason
		if reply.StopReason == "max_tokens" {
			return nil, service.AnalysisTruncated
		}
		if reply.StopReason != "end_turn" {
			return nil, logCategoryReviewReject(ctx, c.provider, "unexpected_finish_reason", "", finishReason, 0, 0)
		}
		text = reply.text()
	}
	suggestions, ok := parseCategoryReviewJSON(text)
	if !ok {
		return nil, logCategoryReviewReject(ctx, c.provider, "parse_error", "review_json", finishReason, 0, 0)
	}
	return suggestions, nil
}

func logCategoryReviewReject(ctx context.Context, provider, reason, parseError, finishReason string, validLines, invalidLines int) error {
	batch := categorization.AnalysisBatch(ctx)
	log.Printf("ai: category review reply rejected provider=%s job=%d batch=%d failure=%s reason=%s parse_error=%s finish_reason=%s valid_lines=%d invalid_lines=%d",
		provider, batch.JobID, batch.Sequence, service.AnalysisInvalid, reason, parseError, finishReason, validLines, invalidLines)
	return service.AnalysisInvalid
}

func parseCategoryReviewJSON(text string) ([]categorization.CategoryReviewSuggestion, bool) {
	s := strings.TrimSpace(text)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	s = strings.TrimSpace(s)
	if start := strings.IndexByte(s, '{'); start >= 0 {
		if end := strings.LastIndexByte(s, '}'); end >= start {
			s = s[start : end+1]
		}
	}
	var wire struct {
		Suggestions []json.RawMessage `json:"suggestions"`
	}
	if json.Unmarshal([]byte(s), &wire) != nil || wire.Suggestions == nil {
		return nil, false
	}
	out := make([]categorization.CategoryReviewSuggestion, 0, len(wire.Suggestions))
	for _, raw := range wire.Suggestions {
		var item struct {
			Action        string   `json:"action"`
			CategorySlug  string   `json:"category_slug"`
			NewName       string   `json:"new_name"`
			NewParentSlug string   `json:"new_parent_slug"`
			TargetSlug    string   `json:"target_slug"`
			Reason        string   `json:"reason"`
			Examples      []string `json:"examples"`
			Confidence    *float64 `json:"confidence"`
		}
		if json.Unmarshal(raw, &item) != nil || item.Confidence == nil || *item.Confidence < 0 || *item.Confidence > 1 {
			return nil, false
		}
		action := strings.ToLower(strings.TrimSpace(item.Action))
		if action != "rename" && action != "merge" && action != "move" {
			return nil, false
		}
		slug := strings.TrimSpace(item.CategorySlug)
		reason := strings.Join(strings.Fields(item.Reason), " ")
		if slug == "" || reason == "" {
			return nil, false
		}
		examples := make([]string, 0, len(item.Examples))
		for _, ex := range item.Examples {
			ex = strings.Join(strings.Fields(ex), " ")
			if ex != "" {
				examples = append(examples, ex)
			}
		}
		out = append(out, categorization.CategoryReviewSuggestion{
			Action: action, CategorySlug: slug,
			NewName:       strings.Join(strings.Fields(item.NewName), " "),
			NewParentSlug: strings.TrimSpace(item.NewParentSlug),
			TargetSlug:    strings.TrimSpace(item.TargetSlug),
			Reason:        reason, Examples: examples, Confidence: *item.Confidence,
		})
	}
	return out, true
}
