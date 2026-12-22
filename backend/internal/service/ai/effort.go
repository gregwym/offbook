package ai

import (
	"encoding/json"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// ollamaThinkValue preserves Ollama's /api/chat and /api/show ability to use
// either JSON booleans or named strings for "think". Model default is a nil
// pointer, so the field is omitted entirely.
type ollamaThinkValue struct {
	value any
}

func (v ollamaThinkValue) MarshalJSON() ([]byte, error) {
	return json.Marshal(v.value)
}

func newOllamaThinkValue(effort string) *ollamaThinkValue {
	switch effort {
	case "":
		return nil
	case categorization.OllamaThinkTrue:
		return &ollamaThinkValue{value: true}
	case categorization.OllamaThinkFalse:
		return &ollamaThinkValue{value: false}
	default:
		return &ollamaThinkValue{value: effort}
	}
}

// claudeThinkingFor pairs a depth with the thinking mode Claude expects.
func claudeThinkingFor(effort string) (*claudeThinking, *claudeOutputConfig) {
	if effort == categorization.EffortNone {
		return &claudeThinking{Type: "disabled"}, &claudeOutputConfig{Effort: categorization.EffortLow}
	}
	return &claudeThinking{Type: "adaptive"}, &claudeOutputConfig{Effort: effort}
}
