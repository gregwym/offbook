package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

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

// question is one prompt that expects a table or JSON back.
type question struct {
	kind         string // for the log
	system, user string
	// format constrains Ollama's output; the others follow the prompt.
	format map[string]any
	// direct asks for the answer without thinking first, unless the owner chose
	// a depth. A model that thinks about every line of a table can use up the
	// whole reply before it answers.
	direct bool
}

// complete sends one question to the configured model and returns its text.
// Every failure is a service.AnalysisFailure. A thinking depth that the owner
// chose is always sent. Otherwise the model keeps its own default, except for a
// direct question.
func (c *PatternCategorizer) complete(ctx context.Context, q question) (string, error) {
	if !q.direct || c.effort != "" {
		return c.send(ctx, q, c.effort)
	}
	off := categorization.EffortNone
	if c.provider == "ollama" {
		off = categorization.OllamaThinkFalse
	}
	text, err := c.send(ctx, q, off)
	if errors.Is(err, service.AnalysisRejected) {
		return c.send(ctx, q, "") // not every model lets thinking be turned off
	}
	return text, err
}

func (c *PatternCategorizer) send(ctx context.Context, q question, effort string) (string, error) {
	raw, err := json.Marshal(c.payload(q, effort))
	if err != nil {
		return "", service.AnalysisRejected
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", service.AnalysisRejected
	}
	req.Header.Set("Content-Type", "application/json")
	setClientUserAgent(req.Header)
	switch c.provider {
	case "claude":
		req.Header.Set("x-api-key", c.apiKey)
		req.Header.Set("anthropic-version", anthropicVersion)
		setSessionID(req.Header, analysisSession(ctx))
	case "openai":
		if c.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+c.apiKey)
		}
		setSessionID(req.Header, analysisSession(ctx))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", transportFailure(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	if err != nil {
		return "", transportFailure(err)
	}
	if err := statusFailure(resp.StatusCode, body); err != nil {
		return "", err
	}
	text, finish, ok := c.read(body)
	switch finish {
	case "length", "max_tokens":
		return "", service.AnalysisTruncated
	}
	if !ok {
		return "", c.reject(ctx, q, "envelope", finish, 0, 0)
	}
	return text, nil
}

// analysisSession is stable across the batches of one background analysis job
// and fresh for each one-off request.
func analysisSession(ctx context.Context) string {
	if job := categorization.AnalysisBatch(ctx); job.JobID > 0 {
		return jobSessionID(job.JobID)
	}
	return newSessionID()
}

func (c *PatternCategorizer) payload(q question, effort string) any {
	maxTokens := categorization.MaxTokens(c.effort)
	switch c.provider {
	case "openai":
		body := map[string]any{
			"model": c.model, "max_completion_tokens": maxTokens,
			"messages": []openAIMessage{{Role: "system", Content: q.system}, {Role: "user", Content: q.user}},
		}
		if effort != "" {
			body["reasoning_effort"] = effort
		}
		return body
	case "ollama":
		return ollamaCategorizeRequest{
			Model:    c.model,
			Messages: []ollamaMessage{{Role: "system", Content: q.system + "\nReturn the same fields in the JSON schema provided."}, {Role: "user", Content: q.user}},
			Format:   q.format, Think: newOllamaThinkValue(effort),
			Options: &ollamaCategorizeOptions{NumPredict: maxTokens},
		}
	}
	body := claudeCategorizeRequest{claudeExtractRequest: claudeExtractRequest{
		Model: c.model, MaxTokens: maxTokens, System: q.system,
		Messages: []claudeExtractMessage{{Role: "user", Content: []claudeContentBlock{{Type: "text", Text: q.user}}}},
	}}
	if effort != "" {
		body.Thinking, body.OutputConfig = claudeThinkingFor(effort)
	}
	return body
}

// read takes the text and the reason the model stopped out of a reply.
func (c *PatternCategorizer) read(body []byte) (text, finish string, ok bool) {
	switch c.provider {
	case "openai":
		var reply struct {
			Choices []struct {
				Message      openAIMessage
				FinishReason string `json:"finish_reason"`
			}
		}
		if json.Unmarshal(body, &reply) != nil || len(reply.Choices) != 1 {
			return "", "", false
		}
		choice := reply.Choices[0]
		return choice.Message.Content, choice.FinishReason, choice.FinishReason == "stop"
	case "ollama":
		var reply struct {
			Message    ollamaMessage
			Done       bool
			DoneReason string `json:"done_reason"`
			Error      string `json:"error"`
		}
		err := json.Unmarshal(body, &reply)
		return reply.Message.Content, reply.DoneReason, err == nil && reply.Done && reply.Error == ""
	}
	var reply claudeExtractResponse
	err := json.Unmarshal(body, &reply)
	return reply.text(), reply.StopReason, err == nil && reply.StopReason == "end_turn"
}

func statusFailure(status int, body []byte) error {
	switch status {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return errors.Join(service.AnalysisDenied, ErrUnauthorized)
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		return service.AnalysisRejected
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return service.AnalysisTimeout
	case http.StatusTooManyRequests:
		var envelope struct{ Error struct{ Code string } }
		if json.Unmarshal(body, &envelope) == nil && envelope.Error.Code == "insufficient_quota" {
			return service.AnalysisQuota
		}
		return service.AnalysisLimited
	}
	return service.AnalysisUnavailable
}

func transportFailure(err error) error {
	var network net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) && network.Timeout() {
		return service.AnalysisTimeout
	}
	return service.AnalysisUnavailable
}

// reject logs why a reply was unusable, without its content.
func (c *PatternCategorizer) reject(ctx context.Context, q question, reason, finish string, valid, invalid int) error {
	batch := categorization.AnalysisBatch(ctx)
	log.Printf("ai: %s reply rejected provider=%s run=%d batch=%d reason=%s finish_reason=%s valid_rows=%d invalid_rows=%d",
		q.kind, c.provider, batch.JobID, batch.Sequence, reason, finish, valid, invalid)
	return service.AnalysisInvalid
}

// replyTimeout leaves room for thinking before the answer.
func replyTimeout(effort string) time.Duration {
	switch effort {
	case categorization.EffortNone, categorization.OllamaThinkFalse, categorization.EffortMinimal:
		return 60 * time.Second
	case categorization.EffortLow:
		return 90 * time.Second
	case "", categorization.EffortMedium:
		return 150 * time.Second
	case categorization.EffortHigh:
		return 240 * time.Second
	case categorization.EffortXHigh:
		return 300 * time.Second
	}
	return 360 * time.Second
}

// unfence drops a Markdown code fence around a reply.
func unfence(text string) string {
	s := strings.TrimSpace(text)
	if rest, ok := strings.CutPrefix(s, "```"); ok {
		rest = strings.TrimPrefix(strings.TrimPrefix(rest, "json"), "csv")
		s = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "```"))
	}
	return s
}

// object cuts the outermost JSON object out of a reply.
func object(s string) string {
	if start, end := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}'); start >= 0 && end >= start {
		return s[start : end+1]
	}
	return s
}

func listOf(name string, required []string, fields map[string]any) map[string]any {
	return map[string]any{
		"type": "object", "required": []string{name},
		"properties": map[string]any{name: map[string]any{
			"type": "array", "items": map[string]any{"type": "object", "properties": fields, "required": required},
		}},
	}
}

func jsonType(name string) map[string]any { return map[string]any{"type": name} }
