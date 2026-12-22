package service

import (
	"slices"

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

// estimate sizes the remaining requests exactly as analyze sends them.
func (b *patternBook) estimate(batch int) *AnalysisEstimate {
	out := &AnalysisEstimate{Patterns: len(b.pending), Effort: categorization.EffortNone}
	if b.target == nil {
		return out
	}
	if b.target.Effort != "" {
		out.Effort = b.target.Effort
	}
	totalInput := 0
	if batch > 0 {
		prompt := categorization.SystemPrompt(b.prompt)
		remaining := slices.Clone(b.pending)
		for len(remaining) > 0 {
			selected := firstAccountBatch(remaining, b.options, batch, categorization.MaxCompactPromptChars)
			if len(selected) == 0 {
				break
			}
			candidates := make([]categorization.Candidate, len(selected))
			for i, task := range selected {
				candidates[i] = task.candidate
				candidates[i].Ref = i
			}
			out.Calls++
			user := categorization.BuildCompactPrompt(candidates, b.options)
			totalInput += (len(prompt)+3)/4 + (len(user)+3)/4
			remaining = slices.DeleteFunc(remaining, func(task *analysisTask) bool {
				return slices.Contains(selected, task)
			})
		}
	}
	if b.since != nil {
		if reviewTokens, ok := b.estimateCategoryReviewTokens(); ok {
			out.Calls++
			totalInput += reviewTokens
			out.OutputTokens += categorization.EstimatedCategoryReviewOutput
		}
	}
	out.InputTokens = totalInput
	out.OutputTokens += out.Patterns*categorization.EstimatedOutputPerPattern + out.Calls*categorization.ReasoningAllowance(out.Effort)
	// Known prices are official list prices; a proxy with the same model
	// name is never priced as the official service.
	if p, ok := categorization.ModelPrice(b.target.Provider, b.target.Model); ok && isOpenAIHost(b.target.Endpoint) {
		usd := float64(out.InputTokens)*p.InputPerMillion/1e6 + float64(out.OutputTokens)*p.OutputPerMillion/1e6
		out.USD = &usd
	}
	return out
}
