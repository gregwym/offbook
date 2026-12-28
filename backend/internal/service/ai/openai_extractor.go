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

	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// OpenAIExtractor implements non-streaming statement extraction for official
// OpenAI (native PDF) and compatible image endpoints (page images plus any
// readable text). It never uploads a separate Files object.
type OpenAIExtractor struct {
	apiKey    string
	baseURL   string
	model     string
	effort    *string
	nativePDF bool
	http      *http.Client
}

// OpenAIConfig is an OpenAI-compatible connection. Local servers may need no
// key; an empty BaseURL is OpenAI's own.
type OpenAIConfig struct {
	APIKey  string
	BaseURL string
}

func NewOpenAIExtractor(cfg OpenAIConfig, model string, effort *string, nativePDF bool) *OpenAIExtractor {
	base := strings.TrimRight(cfg.BaseURL, "/")
	if base == "" {
		base = DefaultOpenAIBaseURL
	}
	effortValue := ""
	if effort != nil {
		effortValue = *effort
	}
	client := &http.Client{Timeout: statementTimeout(effortValue), CheckRedirect: noRedirect}
	return &OpenAIExtractor{
		apiKey: cfg.APIKey, baseURL: base, model: model, effort: effort,
		nativePDF: nativePDF, http: client,
	}
}

func (e *OpenAIExtractor) Name() string { return "openai" }

func (e *OpenAIExtractor) Handles(mime string) bool {
	switch ingestion.MediaType(mime, "") {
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
	source, method := "photo", "photo"
	if ingestion.MediaType(doc.MIME, "") == "application/pdf" {
		source, method = "pdf", "page_images"
		if e.nativePDF {
			method = "native_pdf"
		}
	}
	effort := ""
	if e.effort != nil {
		effort = *e.effort
	}
	return readStatement(ctx, doc, effort, source, method, func(ctx context.Context, q statementQuestion, maxTokens int) (*documentExtraction, error) {
		return e.ask(ctx, doc, q, maxTokens)
	})
}

// ask sends the statement once, with one request about it. The
// request comes last, so the provider can reuse the document between parts.
func (e *OpenAIExtractor) ask(ctx context.Context, doc ingestion.Document, q statementQuestion, maxTokens int) (*documentExtraction, error) {
	mt := ingestion.MediaType(doc.MIME, "")
	var parts []openAIContentPart
	switch mt {
	case "application/pdf":
		if e.nativePDF {
			parts = append(parts, openAIContentPart{
				Type: "file",
				File: &openAIFilePart{
					Filename: "statement.pdf",
					FileData: "data:application/pdf;base64," + base64.StdEncoding.EncodeToString(doc.Data),
				},
			})
		} else {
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
		parts = append(parts, openAIContentPart{
			Type: "image_url", ImageURL: &openAIImageURL{URL: "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(doc.Data)},
		})
	default:
		return nil, ingestion.ErrUnsupportedMediaType
	}
	parts = append(parts, openAIContentPart{Type: "text", Text: q.text})
	reqBody := openAIExtractRequest{
		Model: e.model,
		Messages: []openAIExtractMessage{
			{Role: "system", Content: extractSystemPrompt},
			{Role: "user", Content: parts},
		},
		Stream:    false,
		MaxTokens: maxTokens,
	}
	if e.effort != nil && *e.effort != "" {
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
	setClientUserAgent(req.Header)
	setSessionID(req.Header, taskSession(ctx))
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
	if err := statementStatus(resp.StatusCode, body); err != nil {
		return nil, err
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
	switch choice.FinishReason {
	case "length":
		return nil, errCutOff
	case "content_filter":
		return nil, ingestion.ErrIncompleteExtraction
	}
	if strings.TrimSpace(choice.Message.Content) == "" {
		return nil, ingestion.ErrEmptyExtraction
	}
	return parseExtractionJSON(choice.Message.Content)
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
