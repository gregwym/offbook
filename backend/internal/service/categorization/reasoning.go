package categorization

import "slices"

// Thinking depths the owner can choose for categorization (#954).
const (
	EffortNone   = "none"
	EffortLow    = "low"
	EffortMedium = "medium"
	EffortHigh   = "high"
)

var allEfforts = []string{EffortNone, EffortLow, EffortMedium, EffortHigh}

// reasoningModels lists the models whose thinking parameters were checked
// against the provider documentation (OpenAI Chat Completions
// `reasoning_effort` and model pages; Anthropic `thinking` and
// `output_config.effort`). Any other model keeps the request it got before
// the setting existed, because an unknown parameter or value can be a 400.
var reasoningModels = map[string]map[string][]string{
	"openai": {
		"gpt-6-luna":    allEfforts,
		"gpt-5.6-sol":   allEfforts,
		"gpt-5.6-terra": allEfforts,
		"gpt-5.6-luna":  allEfforts,
	},
	"claude": {
		// Thinking can be disabled at effort high or below.
		"claude-haiku-5-5": allEfforts,
	},
}

// ReasoningEfforts returns the depths a provider and model accept, empty
// when the model is not known to take a thinking parameter.
func ReasoningEfforts(provider, model string) []string {
	return append([]string{}, reasoningModels[provider][model]...)
}

// SupportsEffort reports whether the model accepts this depth.
func SupportsEffort(provider, model, effort string) bool {
	return slices.Contains(reasoningModels[provider][model], effort)
}

// MaxTokens is the completion cap for a depth. Both providers count
// thinking tokens against it, so deeper thinking needs more room for the
// same JSON answer.
func MaxTokens(effort string) int {
	switch effort {
	case EffortLow:
		return 4096
	case EffortMedium:
		return 8192
	case EffortHigh:
		return 16384
	}
	return 2048
}

// The numbers below only feed the cost estimate shown before a
// re-analysis. Thinking tokens per call are an assumption, not a
// measurement. Prices are USD per million tokens from the provider's
// pricing page (OpenAI, 2026-12-15); a model without a price shows tokens
// only.
var reasoningAllowance = map[string]int{EffortLow: 1000, EffortMedium: 3000, EffortHigh: 8000}

// EstimatedPromptTokens covers the fixed instructions sent with every
// categorization call.
const EstimatedPromptTokens = 200

// EstimatedOutputPerPattern is the visible JSON per verdict.
const EstimatedOutputPerPattern = 45

type Price struct{ InputPerMillion, OutputPerMillion float64 }

var prices = map[string]map[string]Price{
	"openai": {"gpt-6-luna": {InputPerMillion: 0.10, OutputPerMillion: 0.50}},
}

// ReasoningAllowance is the assumed thinking tokens per call at a depth.
func ReasoningAllowance(effort string) int { return reasoningAllowance[effort] }

// ModelPrice returns the list price for a model, if known.
func ModelPrice(provider, model string) (Price, bool) {
	p, ok := prices[provider][model]
	return p, ok
}
