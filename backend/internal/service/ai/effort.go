package ai

import "github.com/gregwym/offbook/backend/internal/service/categorization"

// ollamaThink is what /api/chat takes for a depth: a boolean or a named level.
func ollamaThink(effort string) any {
	switch effort {
	case categorization.OllamaThinkTrue:
		return true
	case categorization.OllamaThinkFalse:
		return false
	}
	return effort
}

// claudeThinkingFor pairs a depth with the thinking mode Claude expects.
func claudeThinkingFor(effort string) (*claudeThinking, *claudeOutputConfig) {
	if effort == categorization.EffortNone {
		return &claudeThinking{Type: "disabled"}, &claudeOutputConfig{Effort: categorization.EffortLow}
	}
	return &claudeThinking{Type: "adaptive"}, &claudeOutputConfig{Effort: effort}
}
