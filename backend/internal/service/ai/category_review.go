package ai

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

var reviewFormat = listOf("suggestions", []string{"action", "category_slug", "reason", "confidence"}, map[string]any{
	"action": jsonType("string"), "category_slug": jsonType("string"), "new_name": jsonType("string"),
	"new_parent_slug": jsonType("string"), "target_slug": jsonType("string"), "reason": jsonType("string"),
	"confidence": jsonType("number"),
})

// ReviewCategories asks which existing categories should be renamed, moved or
// merged. The caller checks the answer against the live list.
func (c *PatternCategorizer) ReviewCategories(ctx context.Context, input categorization.CategoryReviewInput) ([]categorization.CategoryReviewSuggestion, error) {
	if len(input.Categories) == 0 {
		return nil, nil
	}
	q := question{
		kind: "category review", system: categorization.CategoryReviewSystemPrompt,
		user: categorization.BuildCategoryReviewPrompt(input), format: reviewFormat,
	}
	text, err := c.complete(ctx, q)
	if err != nil {
		return nil, err
	}
	var wire struct {
		Suggestions []categorization.CategoryReviewSuggestion `json:"suggestions"`
	}
	if json.Unmarshal([]byte(object(unfence(text))), &wire) != nil || wire.Suggestions == nil {
		return nil, c.reject(ctx, q, "review_json", "", 0, 0)
	}
	clean := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	out := make([]categorization.CategoryReviewSuggestion, 0, len(wire.Suggestions))
	for _, s := range wire.Suggestions {
		s.Action, s.Reason, s.NewName = strings.ToLower(clean(s.Action)), clean(s.Reason), clean(s.NewName)
		s.CategorySlug, s.NewParentSlug, s.TargetSlug = clean(s.CategorySlug), clean(s.NewParentSlug), clean(s.TargetSlug)
		if slices.Contains([]string{"rename", "merge", "move"}, s.Action) && s.CategorySlug != "" && s.Reason != "" && s.Confidence >= 0 && s.Confidence <= 1 {
			out = append(out, s)
		}
	}
	return out, nil
}
