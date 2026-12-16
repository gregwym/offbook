package service

import (
	"encoding/json"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// AnalysisEstimate is the labeled guess shown before a re-analysis starts
// (#954). Tokens are approximate (about four characters each) and USD is
// set only for a model with a known price.
type AnalysisEstimate struct {
	Patterns     int      `json:"patterns"`
	Calls        int      `json:"calls"`
	InputTokens  int      `json:"input_tokens"`
	OutputTokens int      `json:"output_tokens"`
	Effort       string   `json:"effort"`
	USD          *float64 `json:"usd,omitempty"`
}

// suggestOnly reports whether a re-analysis verdict may only suggest a
// change to a category that rules, history or the owner already settled.
func (b *patternBook) suggestOnly(g *pattern) bool {
	return b.since != nil && g.fixed && g.verdict != nil && g.bankDetail == ""
}

// effectiveEffort is the depth shown in the estimate and bound into the
// analysis key. Unsupported models keep their prior request, which behaves
// as none.
func (b *patternBook) effectiveEffort() string {
	if b.config != nil && categorization.SupportsEffort(b.config.PreferredProvider, value(b.config.PreferredModel), b.config.ReasoningEffort) {
		return b.config.ReasoningEffort
	}
	return categorization.EffortNone
}

// sentEffort is the depth Resolve hands to the provider factory: empty for
// a model outside the capability table so its request stays unchanged.
func (b *patternBook) sentEffort() string {
	if b.config != nil && categorization.SupportsEffort(b.config.PreferredProvider, value(b.config.PreferredModel), b.config.ReasoningEffort) {
		return b.config.ReasoningEffort
	}
	return ""
}

// estimate sizes the remaining requests exactly as analyze sends them.
func (b *patternBook) estimate(batch int) *AnalysisEstimate {
	out := &AnalysisEstimate{Patterns: len(b.pending), Effort: categorization.EffortNone}
	if batch <= 0 || len(b.pending) == 0 {
		return out
	}
	provider, model := b.config.PreferredProvider, value(b.config.PreferredModel)
	out.Effort = b.effectiveEffort()
	out.Calls = (len(b.pending) + batch - 1) / batch
	options, _ := json.Marshal(b.options)
	chars := 0
	for _, g := range b.pending {
		c, _ := json.Marshal(g.candidate)
		chars += len(c)
	}
	out.InputTokens = out.Calls*(categorization.EstimatedPromptTokens+len(options)/4) + chars/4
	out.OutputTokens = out.Patterns*categorization.EstimatedOutputPerPattern + out.Calls*categorization.ReasoningAllowance(out.Effort)
	if p, ok := categorization.ModelPrice(provider, model); ok {
		usd := float64(out.InputTokens)*p.InputPerMillion/1e6 + float64(out.OutputTokens)*p.OutputPerMillion/1e6
		out.USD = &usd
	}
	return out
}
