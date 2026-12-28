package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// OllamaExtractor handles page images + readable text for PDFs and original
// photos through /api/chat with structured JSON output. No other service or
// model is tried if the selected one rejects image input.
type OllamaExtractor struct {
	baseURL string
	model   string
	effort  string
	http    *http.Client
}

func NewOllamaExtractor(baseURL, model, effort string) *OllamaExtractor {
	base := strings.TrimRight(baseURL, "/")
	if base == "" {
		base = DefaultOllamaBaseURL
	}
	return &OllamaExtractor{
		baseURL: base, model: model, effort: effort,
		http: &http.Client{
			Timeout:       statementTimeout(effort),
			CheckRedirect: noRedirect,
		},
	}
}

func (e *OllamaExtractor) Name() string { return "ollama" }

func (e *OllamaExtractor) Handles(mime string) bool {
	switch ingestion.MediaType(mime, "") {
	case "application/pdf", "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

type ollamaExtractMessage struct {
	Role    string   `json:"role"`
	Content string   `json:"content"`
	Images  []string `json:"images,omitempty"`
}

type ollamaExtractRequest struct {
	Model    string                 `json:"model"`
	Messages []ollamaExtractMessage `json:"messages"`
	Stream   bool                   `json:"stream"`
	Format   map[string]any         `json:"format"`
	Think    *ollamaThinkValue      `json:"think,omitempty"`
	Options  map[string]any         `json:"options,omitempty"`
}

func ollamaExtractSchema() map[string]any {
	str := map[string]any{"type": "string"}
	num := map[string]any{"type": "number"}
	integer := map[string]any{"type": "integer"}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"statement": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"institution": str, "account_type": str, "account_last4": str,
					"currency": str, "period_start": str, "period_end": str,
					"closing_date": str, "institution_address": str,
					"holder_names": map[string]any{"type": "array", "items": str},
					"page_count":   integer,
				},
			},
			"pages": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"page": integer, "kind": str, "rows_count": integer,
						"complete": map[string]any{"type": "boolean"}, "note": str,
					},
					"required": []string{"page", "kind", "complete"},
				},
			},
			"rows": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"date": str, "posted_date": str, "amount": str, "description": str,
						"confidence": num, "page": integer, "source_text": str, "source_locator": str,
						"memo_lines":    map[string]any{"type": "array", "items": str},
						"balance_after": str,
						"activity":      str, "symbol": str, "asset_kind": str, "quantity": str,
						"currency": str, "reference": str,
					},
					"required": []string{"date", "amount", "description", "confidence", "page", "source_text", "source_locator"},
				},
			},
			"summary": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"debits": str, "credits": str, "net": str, "opening": str, "closing": str,
					"debit_count": integer, "credit_count": integer,
				},
			},
			"balances": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object", "properties": map[string]any{"kind": str, "amount": str, "date": str, "page": integer},
				},
			},
			"credit_card": map[string]any{
				"type": "object", "properties": map[string]any{"statement_balance": str, "minimum_payment": str, "due_date": str},
			},
			"doc_totals": map[string]any{"type": "array", "items": str},
			"positions": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"symbol": str, "name": str, "asset_kind": str, "quantity": str,
						"price": str, "value": str, "as_of": str, "opening": str, "unvested": str, "confidence": num,
					},
				},
			},
			"closing_balance": str, "statement_date": str, "notes": str,
		},
		"required": []string{"statement", "pages", "rows", "summary"},
	}
}

// ollamaRepeatsSchema is the answer about the rows of all parts.
func ollamaRepeatsSchema() map[string]any {
	integer := map[string]any{"type": "integer"}
	return map[string]any{
		"type": "object",
		"properties": map[string]any{"repeats": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object", "properties": map[string]any{"row": integer, "same_as": integer}, "required": []string{"row", "same_as"},
			},
		}},
		"required": []string{"repeats"},
	}
}

func (e *OllamaExtractor) Extract(ctx context.Context, doc ingestion.Document) (*ingestion.Extraction, error) {
	source, method := "photo", "photo"
	if ingestion.MediaType(doc.MIME, "") == "application/pdf" {
		source, method = "pdf", "page_images"
	}
	return readStatement(ctx, doc, e.effort, source, method, func(ctx context.Context, q statementQuestion, maxTokens int) (*documentExtraction, error) {
		return e.ask(ctx, doc, q, maxTokens)
	})
}

// ask sends the statement once, with one request about it.
func (e *OllamaExtractor) ask(ctx context.Context, doc ingestion.Document, q statementQuestion, maxTokens int) (*documentExtraction, error) {
	mt := ingestion.MediaType(doc.MIME, "")
	user := q.text
	var images []string
	switch mt {
	case "application/pdf":
		if len(doc.PageImages) == 0 {
			return nil, ingestion.ErrUnsupportedMediaType
		}
		var b strings.Builder
		b.WriteString(user)
		for i, img := range doc.PageImages {
			_, _ = fmt.Fprintf(&b, "\n\n--- Page %d image ---\n", i+1)
			if doc.PDF != nil && i < len(doc.PDF.Pages) {
				if text := strings.TrimSpace(doc.PDF.Pages[i].Text); text != "" {
					b.WriteString("Readable text:\n" + text)
				} else {
					b.WriteString("No readable text layer. Read the image and mark every row as needing image verification.")
				}
			}
			images = append(images, base64.StdEncoding.EncodeToString(img))
		}
		user = b.String()
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		images = []string{base64.StdEncoding.EncodeToString(doc.Data)}
	default:
		return nil, ingestion.ErrUnsupportedMediaType
	}
	options := map[string]any{"temperature": 0}
	if e.effort != "" {
		options["num_predict"] = maxTokens
	}
	format := ollamaExtractSchema()
	if q.repeats {
		format = ollamaRepeatsSchema()
	}
	reqBody := ollamaExtractRequest{
		Model: e.model,
		Messages: []ollamaExtractMessage{
			{Role: "system", Content: extractSystemPrompt},
			{Role: "user", Content: user, Images: images},
		},
		Stream:  false,
		Format:  format,
		Think:   newOllamaThinkValue(e.effort),
		Options: options,
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("ai: marshal ollama extract request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+"/api/chat", bytes.NewReader(raw))
	if err != nil {
		return nil, ErrRejected
	}
	req.Header.Set("Content-Type", "application/json")
	setClientUserAgent(req.Header)
	resp, err := e.http.Do(req)
	if err != nil {
		return nil, classifyProviderTransport(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
			return nil, ErrUnsupported
		case http.StatusTooManyRequests:
			return nil, ErrRateLimited
		case http.StatusRequestTimeout, http.StatusGatewayTimeout:
			return nil, ErrTimeout
		default:
			return nil, ErrUnavailable
		}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, classifyProviderTransport(err)
	}
	var reply struct {
		Message    ollamaMessage
		Done       bool
		DoneReason string `json:"done_reason"`
		Error      string
	}
	if json.Unmarshal(body, &reply) != nil || reply.Error != "" {
		return nil, ErrUnavailable
	}
	if reply.DoneReason == "length" {
		return nil, errCutOff
	}
	if strings.TrimSpace(reply.Message.Content) == "" {
		return nil, ingestion.ErrEmptyExtraction
	}
	return parseExtractionJSON(reply.Message.Content)
}

var _ ingestion.Extractor = (*OllamaExtractor)(nil)
