package categorization

// Thinking depths the owner can choose (#954, extended for #970). OpenAI,
// Claude and Ollama named levels use their protocol strings; Ollama boolean
// choices use OllamaThinkFalse / OllamaThinkTrue so storage is unambiguous.
const (
	EffortNone    = "none"
	EffortMinimal = "minimal"
	EffortLow     = "low"
	EffortMedium  = "medium"
	EffortHigh    = "high"
	EffortXHigh   = "xhigh"
	EffortMax     = "max"
)

// MaxTokens is the completion cap for a depth. Both providers count
// thinking tokens against it, so deeper thinking needs more room for the
// same JSON answer. Known older levels keep their previous caps; newer and
// future API-published levels get a conservative, non-zero cap.
func MaxTokens(effort string) int {
	switch effort {
	case EffortNone, EffortMinimal, OllamaThinkFalse:
		return 2048
	case EffortLow:
		return 4096
	case EffortMedium:
		return 8192
	case EffortHigh:
		return 16384
	case EffortXHigh:
		return 32768
	case EffortMax:
		return 65536
	default:
		// An explicit level not yet listed by this binary (for example a
		// future protocol level returned by model metadata) must not be
		// silently treated as no effort.
		return 65536
	}
}

// The numbers below only feed the cost estimate shown before a
// re-analysis. Thinking tokens per call are an assumption, not a
// measurement. Prices are USD per million tokens from the provider's
// pricing page (OpenAI, 2026-12-15); a model without a price shows tokens
// only.
var reasoningAllowance = map[string]int{
	EffortMinimal: 500,
	EffortLow:     1000,
	EffortMedium:  3000,
	EffortHigh:    8000,
	EffortXHigh:   16000,
	EffortMax:     24000,
}

// EstimatedPromptTokens conservatively covers the fixed instructions sent
// with an active Organize analysis. Daily processing and the synthetic sample
// keep the shorter LegacySystemPrompt.
const EstimatedPromptTokens = (len(DefaultSystemPrompt) + 3) / 4

// EstimatedOutputPerPattern is the visible JSON per verdict.
const EstimatedOutputPerPattern = 45

type Price struct{ InputPerMillion, OutputPerMillion float64 }

var prices = map[string]map[string]Price{
	"openai": {"gpt-6-luna": {InputPerMillion: 0.10, OutputPerMillion: 0.50}},
}

// ReasoningAllowance is the assumed thinking tokens per call at a depth.
// Explicit off/default is zero; a future or unnamed explicit level gets the
// conservative maximum allowance rather than being counted as zero.
func ReasoningAllowance(effort string) int {
	if effort == "" || effort == EffortNone || effort == OllamaThinkFalse {
		return 0
	}
	if allowance, ok := reasoningAllowance[effort]; ok {
		return allowance
	}
	return reasoningAllowance[EffortMax]
}

// ModelPrice returns the list price for a model, if known.
func ModelPrice(provider, model string) (Price, bool) {
	p, ok := prices[provider][model]
	return p, ok
}
