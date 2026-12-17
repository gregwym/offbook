package ai

import (
	"errors"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// NewChatProvider builds the streaming provider for a resolved global use
// case. It never falls back to environment credentials or another service.
func NewChatProvider(p *service.ResolvedProvider) (Provider, error) {
	if p == nil {
		return nil, nil
	}
	var inner Provider
	switch p.Provider {
	case "ollama":
		inner = NewOllamaProvider(OllamaConfig{BaseURL: p.Endpoint})
	case "openai":
		inner = NewOpenAIProvider(OpenAIConfig{APIKey: p.Token, BaseURL: p.Endpoint})
	case "claude":
		if p.Token == "" {
			return nil, errors.New("claude connection has no usable key")
		}
		cp, err := NewClaudeProvider(ClaudeConfig{APIKey: p.Token, Endpoint: p.Endpoint})
		if err != nil {
			return nil, err
		}
		inner = cp
	default:
		return nil, errors.New("unsupported AI connection protocol")
	}
	var effort *string
	maxTokens := 0
	if p.Effort != "" {
		e := p.Effort
		effort = &e
		maxTokens = categorization.MaxTokens(p.Effort)
	}
	return targetProvider{Provider: inner, model: p.Model, effort: effort, maxTokens: maxTokens}, nil
}
