package ai

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

const (
	// DefaultClaudeModel is asked when no model is chosen.
	DefaultClaudeModel = "claude-sonnet-4-6"
	// minReplyTokens is the smallest limit tried when a model refuses more. It
	// is the smallest one a statement was ever read with.
	minReplyTokens = 2048
)

// client sends every AI question of this package: it is the one place that knows
// the protocols, the output limit, the time limit and what a refusal means. The
// thinking depth is always the one that the owner chose for the connection, or
// else the model's own.
type client struct {
	provider, apiKey, endpoint, model, effort string

	http *http.Client
	// limit is the output limit. Thinking counts against it too.
	limit *atomic.Int64
	// before, when set, runs ahead of every request. An error ends the asking.
	before func(ctx context.Context) error
	// session is the same for all requests about one file. Empty follows the
	// analysis job, or is new for each request.
	session string
}

// question is one prompt that expects a table or JSON back.
type question struct {
	kind         string // for the log
	system, user string
	// files are shown ahead of the prompt, so that a provider can reuse its copy
	// of a document between questions.
	files []content
	// format constrains Ollama's output; the others follow the prompt.
	format map[string]any
	// waits is how long to wait each time the provider asks to slow down.
	waits []time.Duration
}

// content is a text, or else an image or a PDF.
type content struct {
	text string
	mime string
	data []byte
}

func newClient(p *service.ResolvedProvider, limit int, timeout time.Duration, transport http.RoundTripper) (*client, error) {
	c := &client{
		provider: p.Provider, apiKey: p.Token, model: p.Model, effort: p.Effort, limit: new(atomic.Int64),
		http: &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: noRedirect},
	}
	c.limit.Store(int64(limit))
	path := ""
	switch p.Provider {
	case "openai":
		c.endpoint, path = DefaultOpenAIBaseURL, "/chat/completions"
	case "claude":
		c.endpoint, c.model = defaultClaudeEndpoint, cmp.Or(p.Model, DefaultClaudeModel)
	case "ollama":
		c.endpoint, path = DefaultOllamaBaseURL, "/api/chat"
	default:
		return nil, errors.New("ai: unsupported connection protocol")
	}
	if c.model == "" {
		return nil, errors.New("ai: the connection has no model")
	}
	c.endpoint = strings.TrimRight(cmp.Or(p.Endpoint, c.endpoint), "/") + path
	return c, nil
}

// newFileClient asks about one file.
func newFileClient(p *service.ResolvedProvider, doc ingestion.Document) (*client, error) {
	c, err := newClient(p, replyTokens(p.Effort), fileTimeout(p.Effort), nil)
	if err != nil {
		return nil, err
	}
	c.before, c.session = doc.BeforeSend, newSessionID()
	return c, nil
}

// ask returns the text of the answer. It asks once, again with a lower output
// limit while the model refuses that, and again after each wait of the question
// while the provider asks to slow down. The errors are those of this package.
func (c *client) ask(ctx context.Context, q question) (string, error) {
	waits := q.waits
	for {
		if c.before != nil {
			if err := c.before(ctx); err != nil {
				return "", Stopped{err}
			}
		}
		limit := c.limit.Load()
		text, err := c.send(ctx, q, int(limit))
		switch {
		case errors.Is(err, errCapRefused) && limit > minReplyTokens:
			c.limit.CompareAndSwap(limit, max(limit/2, minReplyTokens))
		case errors.Is(err, ErrRateLimited) && len(waits) > 0:
			select {
			case <-time.After(waits[0]):
			case <-ctx.Done():
				return "", ctx.Err()
			}
			waits = waits[1:]
		default:
			return text, err
		}
	}
}

func (c *client) send(ctx context.Context, q question, limit int) (string, error) {
	raw, err := json.Marshal(c.payload(q, limit))
	if err != nil {
		return "", fmt.Errorf("ai: marshal request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", ErrRejected
	}
	req.Header.Set("Content-Type", "application/json")
	setClientUserAgent(req.Header)
	switch c.provider {
	case "claude":
		req.Header.Set("x-api-key", c.apiKey)
		req.Header.Set("anthropic-version", anthropicVersion)
		setSessionID(req.Header, cmp.Or(c.session, analysisSession(ctx)))
	case "openai":
		if c.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+c.apiKey)
		}
		setSessionID(req.Header, cmp.Or(c.session, analysisSession(ctx)))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", transportFailure(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return "", transportFailure(err)
	}
	if err := c.statusFailure(resp.StatusCode, body); err != nil {
		return "", err
	}
	text, finish, ok := c.read(body)
	switch finish {
	case "length", "max_tokens", "model_context_window_exceeded":
		return "", errCutOff
	}
	if !ok {
		return "", replyError{finish}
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

type openAIPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	File     *openAIFile     `json:"file,omitempty"`
	ImageURL *openAIImageURL `json:"image_url,omitempty"`
}

type openAIFile struct {
	Filename string `json:"filename"`
	FileData string `json:"file_data"`
}

type openAIImageURL struct {
	URL string `json:"url"`
}

type openAIMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type ollamaMessage struct {
	Role    string   `json:"role"`
	Content string   `json:"content"`
	Images  []string `json:"images,omitempty"`
}

type claudeRequest struct {
	Model        string              `json:"model"`
	MaxTokens    int                 `json:"max_tokens"`
	System       string              `json:"system,omitempty"`
	Messages     []claudeMessage     `json:"messages"`
	Thinking     *claudeThinking     `json:"thinking,omitempty"`
	OutputConfig *claudeOutputConfig `json:"output_config,omitempty"`
}

type claudeMessage struct {
	Role    string        `json:"role"`
	Content []claudeBlock `json:"content"`
}

type claudeBlock struct {
	Type   string        `json:"type"`
	Text   string        `json:"text,omitempty"`
	Source *claudeSource `json:"source,omitempty"`
}

type claudeSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type claudeThinking struct {
	Type string `json:"type"`
}

type claudeOutputConfig struct {
	Effort string `json:"effort"`
}

func (c *client) payload(q question, limit int) any {
	encode := base64.StdEncoding.EncodeToString
	switch c.provider {
	case "openai":
		var user any = q.user
		if len(q.files) > 0 {
			var parts []openAIPart
			for _, f := range q.files {
				switch data := "data:" + f.mime + ";base64," + encode(f.data); f.mime {
				case "":
					parts = append(parts, openAIPart{Type: "text", Text: f.text})
				case "application/pdf":
					parts = append(parts, openAIPart{Type: "file", File: &openAIFile{Filename: "statement.pdf", FileData: data}})
				default:
					parts = append(parts, openAIPart{Type: "image_url", ImageURL: &openAIImageURL{URL: data}})
				}
			}
			user = append(parts, openAIPart{Type: "text", Text: q.user})
		}
		body := map[string]any{
			"model": c.model, "max_completion_tokens": limit, "stream": false,
			"messages": []openAIMessage{{"system", q.system}, {"user", user}},
		}
		if c.effort != "" {
			body["reasoning_effort"] = c.effort
		}
		return body
	case "ollama":
		var texts, images []string
		for _, f := range q.files {
			if f.mime == "" {
				texts = append(texts, f.text)
			} else {
				images = append(images, encode(f.data))
			}
		}
		body := map[string]any{
			"model": c.model, "stream": false, "format": q.format,
			"messages": []ollamaMessage{
				{Role: "system", Content: q.system + "\nReturn the same fields in the JSON schema provided."},
				{Role: "user", Content: strings.Join(append(texts, q.user), "\n\n"), Images: images},
			},
			"options": map[string]any{"num_predict": limit, "temperature": 0},
		}
		if c.effort != "" {
			body["think"] = ollamaThink(c.effort)
		}
		return body
	}
	var blocks []claudeBlock
	for _, f := range q.files {
		switch f.mime {
		case "":
			blocks = append(blocks, claudeBlock{Type: "text", Text: f.text})
		case "application/pdf":
			blocks = append(blocks, claudeBlock{Type: "document", Source: &claudeSource{"base64", f.mime, encode(f.data)}})
		default:
			blocks = append(blocks, claudeBlock{Type: "image", Source: &claudeSource{"base64", f.mime, encode(f.data)}})
		}
	}
	body := claudeRequest{
		Model: c.model, MaxTokens: limit, System: q.system,
		Messages: []claudeMessage{{"user", append(blocks, claudeBlock{Type: "text", Text: q.user})}},
	}
	if c.effort != "" {
		body.Thinking, body.OutputConfig = claudeThinkingFor(c.effort)
	}
	return body
}

type claudeReply struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	StopReason string `json:"stop_reason"`
}

// read takes the text and the reason the model stopped out of a reply. It is not
// ok unless the model ended its answer itself.
func (c *client) read(body []byte) (text, finish string, ok bool) {
	switch c.provider {
	case "openai":
		var reply struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
		}
		if json.Unmarshal(body, &reply) != nil || len(reply.Choices) != 1 {
			return "", "", false
		}
		choice := reply.Choices[0]
		return choice.Message.Content, choice.FinishReason, choice.FinishReason == "stop"
	case "ollama":
		var reply struct {
			Message    ollamaMessage `json:"message"`
			Done       bool          `json:"done"`
			DoneReason string        `json:"done_reason"`
			Error      string        `json:"error"`
		}
		err := json.Unmarshal(body, &reply)
		return reply.Message.Content, reply.DoneReason, err == nil && reply.Done && reply.Error == ""
	}
	var reply claudeReply
	err := json.Unmarshal(body, &reply)
	var b strings.Builder
	for _, block := range reply.Content {
		if block.Type == "text" {
			b.WriteString(block.Text)
		}
	}
	return b.String(), reply.StopReason, err == nil && reply.StopReason == "end_turn"
}

var (
	errCutOff     = fmt.Errorf("%w: the reply reached its limit", ingestion.ErrIncompleteExtraction)
	errCapRefused = fmt.Errorf("%w: the output limit is above what the model allows", ErrRejected)
)

// Stopped is why the caller forbids another request.
type Stopped struct{ error }

func (s Stopped) Unwrap() error { return s.error }

// replyError is an answer that cannot be read, or that did not end normally.
type replyError struct{ finish string }

func (replyError) Error() string { return "ai: the reply did not end normally" }
func (replyError) Unwrap() error { return ingestion.ErrIncompleteExtraction }

// statusFailure maps a refused request to its cause.
func (c *client) statusFailure(status int, body []byte) error {
	switch status {
	case http.StatusOK:
		return nil
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrUnauthorized
	case http.StatusTooManyRequests:
		var envelope struct{ Error struct{ Code string } }
		if json.Unmarshal(body, &envelope) == nil && envelope.Error.Code == "insufficient_quota" {
			return ErrQuota
		}
		return ErrRateLimited
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		if c.provider == "ollama" {
			return ErrUnsupported
		}
		if text := string(body); status == http.StatusBadRequest && (strings.Contains(text, "max_tokens") || strings.Contains(text, "max_completion_tokens")) {
			return errCapRefused
		}
		return ErrRejected
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return ErrTimeout
	}
	return ErrUnavailable
}

func transportFailure(err error) error {
	var network net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &network) && network.Timeout() {
		return ErrTimeout
	}
	return ErrUnavailable
}

// replyTokens is the output limit of a request about a file. Thinking counts
// against it too: OpenAI advises to keep at least 25,000 tokens for both.
func replyTokens(effort string) int {
	switch effort {
	case "", categorization.EffortNone, categorization.OllamaThinkFalse, categorization.EffortMinimal,
		categorization.EffortLow, categorization.EffortMedium:
		return 32768
	}
	return 65536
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

// fileTimeout leaves a request about a file time to fill its longer reply.
func fileTimeout(effort string) time.Duration {
	return max(5*time.Minute, 2*replyTimeout(effort))
}
