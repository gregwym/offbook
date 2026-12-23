package ai

import (
	"errors"
	"net/url"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func IsOfficialOpenAIEndpoint(endpoint string) bool {
	ep := strings.TrimRight(strings.TrimSpace(endpoint), "/")
	if ep == "" {
		return true
	}
	u, err := url.Parse(ep)
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "api.openai.com") && (u.Path == "" || u.Path == "/v1")
}

// ExtractionUsesPageImages reports whether the selected connection/use case
// must locally convert PDF pages to images. Official OpenAI and Claude always
// receive the original PDF bytes instead.
func ExtractionUsesPageImages(p *service.ResolvedProvider) bool {
	if p == nil || p.Provider == "claude" {
		return false
	}
	if p.Provider == "ollama" {
		return true
	}
	return p.Provider == "openai" && !IsOfficialOpenAIEndpoint(p.Endpoint)
}

func ExtractionMethod(p *service.ResolvedProvider, mime string) string {
	mt := ingestion.MediaType(mime, "")
	if mt != "application/pdf" {
		return "photo"
	}
	if ExtractionUsesPageImages(p) {
		return "page_images"
	}
	return "native_pdf"
}

func NewDocumentExtractor(p *service.ResolvedProvider) (ingestion.Extractor, error) {
	if p == nil {
		return nil, nil
	}
	var effort *string
	if p.Effort != "" {
		e := p.Effort
		effort = &e
	}
	switch p.Provider {
	case "openai":
		native := IsOfficialOpenAIEndpoint(p.Endpoint)
		return NewOpenAIExtractor(OpenAIConfig{APIKey: p.Token, BaseURL: p.Endpoint}, p.Model, effort, native), nil
	case "claude":
		if p.Token == "" {
			return nil, errors.New("claude connection has no usable key")
		}
		return NewClaudeExtractor(ClaudeConfig{APIKey: p.Token, Endpoint: p.Endpoint, Model: p.Model, Effort: effort})
	case "ollama":
		if p.Model == "" {
			return nil, errors.New("ollama extraction needs a model")
		}
		return NewOllamaExtractor(p.Endpoint, p.Model, p.Effort), nil
	default:
		return nil, errors.New("unsupported AI connection protocol")
	}
}
