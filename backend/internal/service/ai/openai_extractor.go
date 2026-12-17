package ai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// OpenAIExtractor implements non-streaming statement extraction for official
// OpenAI (native PDF) and compatible image endpoints (page images plus any
// readable text). It never uploads a separate Files object and never retries.
type OpenAIExtractor struct {
	apiKey    string
	baseURL   string
	model     string
	effort    *string
	nativePDF bool
	maxTokens int
	http      *http.Client
}

func NewOpenAIExtractor(cfg OpenAIConfig, model string, effort *string, nativePDF bool) *OpenAIExtractor {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = DefaultOpenAIBaseURL
	}
	effortValue := ""
	if effort != nil && categorization.SupportsEffort("openai", model, *effort) {
		effortValue = *effort
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{
			Timeout:       categorizeTimeout(effortValue),
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	maxTokens := DefaultExtractMaxTokens
	if effort != nil && categorization.SupportsEffort("openai", model, *effort) {
		maxTokens = categorization.MaxTokens(*effort)
	}
	return &OpenAIExtractor{
		apiKey: cfg.APIKey, baseURL: base, model: model, effort: effort,
		nativePDF: nativePDF, maxTokens: maxTokens, http: client,
	}
}

func (e *OpenAIExtractor) Name() string { return "openai" }

func (e *OpenAIExtractor) Handles(mime string) bool {
	switch normalizeMediaType(mime) {
	case "application/pdf", "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	default:
		return false
	}
}

type openAIFilePart struct {
	Filename string `json:"filename"`
	FileData string `json:"file_data"`
}

type openAIContentPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	File     *openAIFilePart `json:"file,omitempty"`
	ImageURL *openAIImageURL `json:"image_url,omitempty"`
}

type openAIImageURL struct {
	URL string `json:"url"`
}

type openAIExtractMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type openAIExtractRequest struct {
	Model           string                 `json:"model"`
	Messages        []openAIExtractMessage `json:"messages"`
	Stream          bool                   `json:"stream"`
	MaxTokens       int                    `json:"max_completion_tokens,omitempty"`
	ReasoningEffort *string                `json:"reasoning_effort,omitempty"`
}

func (e *OpenAIExtractor) Extract(ctx context.Context, doc ingestion.Document) (*ingestion.Extraction, error) {
	mt := normalizeMediaType(doc.MIME)
	parts := []openAIContentPart{{Type: "text", Text: extractUserPrompt}}
	method := ""
	switch mt {
	case "application/pdf":
		if e.nativePDF {
			method = "native_pdf"
			parts = append(parts, openAIContentPart{
				Type: "file",
				File: &openAIFilePart{
					Filename: "statement.pdf",
					FileData: "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(doc.Data),
				},
			})
		} else {
			method = "page_images"
			if len(doc.PageImages) == 0 {
				return nil, ingestion.ErrUnsupportedMediaType
			}
			for i, img := range doc.PageImages {
				text := ""
				if doc.PDF != nil && i < len(doc.PDF.Pages) {
					text = strings.TrimSpace(doc.PDF.Pages[i].Text)
				}
				label := fmt.Sprintf("Page %d image. ", i+1)
				if text != "" {
					label += "Readable text from this page:\n" + text
				} else {
					label += "This page has no readable text layer; read the image and mark it image-only."
				}
				parts = append(parts,
					openAIContentPart{Type: "text", Text: label},
					openAIContentPart{Type: "image_url", ImageURL: &openAIImageURL{URL: "data:image/png;base64," + base64.StdEncoding.EncodeToString(img)}},
				)
			}
		}
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		method = "photo"
		parts = append(parts, openAIContentPart{
			Type: "image_url", ImageURL: &openAIImageURL{URL: "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(doc.Data)},
		})
	default:
		return nil, ingestion.ErrUnsupportedMediaType
	}
	reqBody := openAIExtractRequest{
		Model: e.model,
		Messages: []openAIExtractMessage{
			{Role: "system", Content: extractSystemPrompt},
			{Role: "user", Content: parts},
		},
		Stream:    false,
		MaxTokens: e.maxTokens,
	}
	if e.effort != nil && categorization.SupportsEffort("openai", e.model, *e.effort) {
		reqBody.ReasoningEffort = e.effort
	}
	raw, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("ai: marshal openai extract request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.baseURL+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return nil, ErrRejected
	}
	req.Header.Set("Content-Type", "application/json")
	if e.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.apiKey)
	}
	resp, err := e.http.Do(req)
	if err != nil {
		return nil, classifyProviderTransport(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, classifyProviderTransport(err)
	}
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, ErrUnauthorized
	case http.StatusTooManyRequests:
		var env struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(body, &env) == nil && env.Error.Code == "insufficient_quota" {
			return nil, ErrQuota
		}
		return nil, ErrRateLimited
	case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
		return nil, ErrRejected
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return nil, ErrTimeout
	default:
		return nil, ErrUnavailable
	}
	var reply struct {
		Choices []struct {
			Message      openAIMessage
			FinishReason string `json:"finish_reason"`
		}
	}
	if json.Unmarshal(body, &reply) != nil || len(reply.Choices) == 0 {
		return nil, ingestion.ErrIncompleteExtraction
	}
	choice := reply.Choices[0]
	if choice.FinishReason == "length" || choice.FinishReason == "content_filter" {
		return nil, ingestion.ErrIncompleteExtraction
	}
	if strings.TrimSpace(choice.Message.Content) == "" {
		return nil, ingestion.ErrEmptyExtraction
	}
	parsed, err := parseExtractionJSON(choice.Message.Content)
	if err != nil {
		return nil, err
	}
	if len(parsed.Rows) == 0 && len(parsed.Positions) == 0 && strings.TrimSpace(parsed.ClosingBalance) == "" {
		return nil, ingestion.ErrEmptyExtraction
	}
	source := "pdf"
	if mt != "application/pdf" {
		source = "photo"
	}
	return buildExtraction(parsed, source, doc, method)
}

func classifyProviderTransport(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrTimeout
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return ErrTimeout
	}
	return ErrUnavailable
}

var _ ingestion.Extractor = (*OpenAIExtractor)(nil)
