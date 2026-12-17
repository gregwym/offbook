package ai

import (
	"context"
	"errors"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// ModelCatalogReader implements the service's connection metadata reader
// using only the administrator's stored connection protocol, endpoint and
// decrypted credential. It never contacts any other host.
type ModelCatalogReader struct{}

func NewModelCatalogReader() *ModelCatalogReader { return &ModelCatalogReader{} }

func (*ModelCatalogReader) ReadModelCatalog(ctx context.Context, protocol, endpoint, token string) (categorization.ModelCatalog, error) {
	switch protocol {
	case "openai":
		return NewOpenAIProvider(OpenAIConfig{APIKey: token, BaseURL: endpoint}).ModelCatalog(ctx)
	case "claude":
		p, err := NewClaudeProvider(ClaudeConfig{APIKey: token, Endpoint: endpoint})
		if err != nil {
			return categorization.ModelCatalog{}, err
		}
		return p.ModelCatalog(ctx)
	case "ollama":
		return NewOllamaProvider(OllamaConfig{BaseURL: endpoint}).ModelCatalog(ctx)
	default:
		return categorization.ModelCatalog{}, errors.New("unsupported AI connection protocol")
	}
}
