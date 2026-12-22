package service

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// CategorySuggestion is one read-only recommendation for an existing
// category. It is never applied automatically and contains only owner-visible
// usage counts and sanitized owner examples.
type CategorySuggestion struct {
	Action           string                   `json:"action"`
	CategoryID       int64                    `json:"category_id"`
	CategorySlug     string                   `json:"category_slug"`
	Category         string                   `json:"category"`
	ParentID         *int64                   `json:"parent_id,omitempty"`
	Parent           string                   `json:"parent,omitempty"`
	ProposedName     string                   `json:"proposed_name,omitempty"`
	ProposedParentID *int64                   `json:"proposed_parent_id,omitempty"`
	ProposedParent   string                   `json:"proposed_parent,omitempty"`
	TargetID         int64                    `json:"target_id,omitempty"`
	Target           string                   `json:"target,omitempty"`
	Before           string                   `json:"before"`
	After            string                   `json:"after"`
	Reason           string                   `json:"reason"`
	Examples         []string                 `json:"examples,omitempty"`
	Usage            repository.CategoryUsage `json:"usage"`
	Confidence       float64                  `json:"confidence"`
}

type categoryReviewEntry struct {
	category model.Category
	usage    repository.CategoryUsage
	examples []string
}

func (s *CategorizationRuleService) categoryReviewExamples(ctx context.Context, uid, categoryID int64) []string {
	var raw []string
	_ = s.db.WithContext(ctx).Raw(`
		SELECT COALESCE(NULLIF(TRIM(t.description_clean), ''), NULLIF(TRIM(t.description), ''), NULLIF(TRIM(t.merchant_name), ''))
		FROM transactions t
		WHERE t.user_id = ? AND t.deleted_at IS NULL
		  AND (t.category_id = ? OR EXISTS (
		      SELECT 1 FROM transaction_splits sp
		      WHERE sp.transaction_id = t.id AND sp.user_id = t.user_id AND sp.category_id = ?
		  ))
		ORDER BY t.transaction_date DESC, t.id DESC
		LIMIT 8`, uid, categoryID, categoryID).Scan(&raw)
	out := make([]string, 0, 3)
	seen := map[string]bool{}
	for _, v := range raw {
		clean := sanitizeClassificationText(v)
		if clean == "" || seen[strings.ToLower(clean)] {
			continue
		}
		seen[strings.ToLower(clean)] = true
		out = append(out, clean)
		if len(out) == 3 {
			break
		}
	}
	return out
}

// buildCategoryReviewInput collects the owner's visible category tree with
// owner-scoped usage and sanitized examples, plus the global analysis outcome
// summary. Nothing from another user is included.
func (s *CategorizationRuleService) buildCategoryReviewInput(ctx context.Context, uid int64, groups []PatternGroup) (categorization.CategoryReviewInput, []model.Category, map[string]categoryReviewEntry, error) {
	cats, err := s.catRepo.List(ctx, uid)
	if err != nil {
		return categorization.CategoryReviewInput{}, nil, nil, err
	}
	byID := map[int64]model.Category{0: {Name: "Uncategorized"}}
	for _, c := range cats {
		if c.IsReconciliationCategory() {
			continue
		}
		byID[c.ID] = c
	}
	usageRepo := repository.NewCategoryRepository(s.db)
	entries := map[string]categoryReviewEntry{}
	input := categorization.CategoryReviewInput{}
	for _, c := range cats {
		if c.IsReconciliationCategory() {
			continue
		}
		usage, err := usageRepo.Usage(ctx, uid, c.ID)
		if err != nil {
			return categorization.CategoryReviewInput{}, nil, nil, err
		}
		examples := s.categoryReviewExamples(ctx, uid, c.ID)
		entry := categoryReviewEntry{category: c, usage: usage, examples: examples}
		entries[c.Slug] = entry
		parentSlug := ""
		if c.ParentID != nil {
			if p, ok := byID[*c.ParentID]; ok {
				parentSlug = p.Slug
			}
		}
		input.Categories = append(input.Categories, categorization.CategoryReviewCategory{
			Slug: c.Slug, Name: c.Name, Parent: parentSlug, IsSystem: c.IsSystem,
			Usage: categorization.CategoryReviewUsage{
				Transactions: usage.Transactions, Splits: usage.Splits, Rules: usage.Rules,
				Budgets: usage.Budgets, Subcategories: usage.Subcategories,
			},
			Examples: examples,
		})
	}
	type outcomeAgg struct {
		key string
		out categorization.CategoryReviewOutcome
	}
	outcomes := map[string]*outcomeAgg{}
	order := []string{}
	for _, g := range groups {
		if g.ReviewOnly {
			continue
		}
		current := strings.TrimSpace(g.From)
		proposed := ""
		switch {
		case g.Create:
			if g.Parent != "" {
				proposed = g.Parent + " › " + g.To
			} else {
				proposed = g.To
			}
		case g.ChangesCategory:
			proposed = strings.TrimSpace(g.To)
		}
		if current == "" && proposed == "" {
			continue
		}
		reason := sanitizeClassificationText(g.Reason)
		if r := []rune(reason); len(r) > 120 {
			reason = string(r[:120])
		}
		example := sanitizeClassificationText(g.Merchant)
		key := digest(current, proposed, g.Direction, reason)
		agg := outcomes[key]
		if agg == nil {
			agg = &outcomeAgg{key: key, out: categorization.CategoryReviewOutcome{Current: current, Proposed: proposed, Direction: g.Direction, Reason: reason}}
			outcomes[key] = agg
			order = append(order, key)
		}
		agg.out.Count += g.Count
		if example != "" && len(agg.out.Examples) < 2 {
			dup := false
			for _, ex := range agg.out.Examples {
				if strings.EqualFold(ex, example) {
					dup = true
					break
				}
			}
			if !dup {
				agg.out.Examples = append(agg.out.Examples, example)
			}
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := outcomes[order[i]].out, outcomes[order[j]].out
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.Current != b.Current {
			return a.Current < b.Current
		}
		return a.Proposed < b.Proposed
	})
	for _, key := range order {
		input.Outcomes = append(input.Outcomes, outcomes[key].out)
		if len(input.Outcomes) == 120 {
			break
		}
	}
	return input, cats, entries, nil
}

func (s *CategorizationRuleService) reviewGlobalCategories(ctx context.Context, uid int64, b *patternBook, beforeCall func(context.Context) error) ([]CategorySuggestion, error) {
	if b.target == nil || s.factory == nil {
		return nil, ErrCategorizationSettings
	}
	p, err := s.currentTarget(ctx)
	if err != nil {
		return nil, err
	}
	if !b.target.sameDestination(p) {
		return nil, ErrCategorizationSettings
	}
	runtime := *p
	runtime.ScanAnalysis = true
	runtime.ClassificationPrompt = b.prompt
	cat, err := s.factory(&runtime)
	if err != nil {
		return nil, err
	}
	reviewer, ok := cat.(categorization.CategoryReviewer)
	if !ok {
		return nil, nil
	}
	preview, err := s.organize(ctx, uid, true, PatternRequest{Reanalyze: true, Since: b.since, ClassificationPrompt: b.prompt}, nil)
	if err != nil {
		return nil, err
	}
	input, cats, entries, err := s.buildCategoryReviewInput(ctx, uid, preview.Groups)
	if err != nil {
		return nil, err
	}
	if len(input.Categories) == 0 {
		return nil, nil
	}
	if beforeCall != nil {
		if err := beforeCall(ctx); err != nil {
			return nil, err
		}
	}
	raw, err := reviewer.ReviewCategories(ctx, input)
	if err != nil {
		return nil, err
	}
	return s.resolveCategorySuggestions(input, cats, entries, raw), nil
}

func (s *CategorizationRuleService) resolveCategorySuggestions(input categorization.CategoryReviewInput, cats []model.Category, entries map[string]categoryReviewEntry, raw []categorization.CategoryReviewSuggestion) []CategorySuggestion {
	bySlug := map[string]model.Category{}
	all := newCategoryCatalog(cats)
	for _, c := range cats {
		if !c.IsReconciliationCategory() {
			bySlug[c.Slug] = c
		}
	}
	threshold := s.verdictThreshold
	out := make([]CategorySuggestion, 0, len(raw))
	seenCategory := map[int64]bool{}
	for _, item := range raw {
		if item.Confidence < threshold || strings.TrimSpace(item.Reason) == "" {
			continue
		}
		reason := sanitizeClassificationText(item.Reason)
		if reason == "" {
			continue
		}
		action := strings.ToLower(strings.TrimSpace(item.Action))
		src, ok := bySlug[strings.TrimSpace(item.CategorySlug)]
		if !ok || seenCategory[src.ID] {
			continue
		}
		entry := entries[src.Slug]
		if entry.category.ID == 0 || entry.usage == (repository.CategoryUsage{}) {
			continue
		}
		// Only keep owner-visible sanitized examples supplied from this owner's
		// ledger; the model cannot inject arbitrary example text.
		examples := append([]string(nil), entry.examples...)
		if len(examples) == 0 && len(input.Categories) > 0 {
			examples = nil
		}
		suggestion := CategorySuggestion{
			Action: action, CategoryID: src.ID, CategorySlug: src.Slug, Category: src.Name,
			ParentID: src.ParentID, Reason: reason,
			Examples: examples, Usage: entry.usage, Confidence: item.Confidence,
		}
		suggestion.Parent = all[value(src.ParentID)].Name
		suggestion.Before = all.path(src)
		if !all.settle(&suggestion, item, bySlug) {
			continue
		}
		seenCategory[src.ID] = true
		out = append(out, suggestion)
		if len(out) == 20 {
			break
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CategorySlug != out[j].CategorySlug {
			return out[i].CategorySlug < out[j].CategorySlug
		}
		return out[i].Action < out[j].Action
	})
	return out
}

// settle fills in what a suggestion would change. It reports false when the
// change names an unknown category, does nothing or would not save.
func (all categoryCatalog) settle(out *CategorySuggestion, item categorization.CategoryReviewSuggestion, bySlug map[string]model.Category) bool {
	after := all[out.CategoryID]
	switch out.Action {
	case "rename":
		after.Name = strings.Join(strings.Fields(item.NewName), " ")
	case "move":
		after.ParentID = nil
		if slug := strings.TrimSpace(item.NewParentSlug); slug != "" {
			parent, ok := bySlug[slug]
			if !ok {
				return false
			}
			after.ParentID = &parent.ID
		}
	case "merge":
		target, ok := bySlug[strings.TrimSpace(item.TargetSlug)]
		if !ok {
			return false
		}
		out.TargetID, out.Target = target.ID, target.Name
		after = target
	default:
		return false
	}
	out.ProposedName, out.ProposedParentID = after.Name, after.ParentID
	out.ProposedParent = all[value(after.ParentID)].Name
	out.After = all.path(after)
	return out.Before != out.After && all.stillApplies(*out)
}

// stillApplies reports whether accepting a suggestion would change something
// and save.
func (all categoryCatalog) stillApplies(s CategorySuggestion) bool {
	src := all[s.CategoryID]
	switch s.Action {
	case "rename":
		name, err := all.checkUpdate(src.ID, s.ProposedName, src.ParentID)
		return err == nil && !strings.EqualFold(name, src.Name)
	case "move":
		_, err := all.checkUpdate(src.ID, src.Name, s.ProposedParentID)
		return err == nil && value(src.ParentID) != value(s.ProposedParentID)
	case "merge":
		return s.TargetID != 0 && all.checkRemoval(src.ID, &s.TargetID) == nil
	}
	return false
}

// estimateCategoryReviewTokens approximates the additional global summary
// request from the visible category tree and current groups without extra
// database work. The worker sends the full owner-visible usage/examples.
func (b *patternBook) estimateCategoryReviewTokens() (int, bool) {
	if b == nil || len(b.cats) == 0 {
		return 0, false
	}
	ids := make([]int64, 0, len(b.cats))
	for id := range b.cats {
		if id == 0 || b.cats[id].ID == 0 || b.cats[id].IsReconciliationCategory() {
			continue
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return 0, false
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	input := categorization.CategoryReviewInput{}
	for _, id := range ids {
		c := b.cats[id]
		parentSlug := ""
		if c.ParentID != nil {
			if p, ok := b.cats[*c.ParentID]; ok {
				parentSlug = p.Slug
			}
		}
		input.Categories = append(input.Categories, categorization.CategoryReviewCategory{
			Slug: c.Slug, Name: c.Name, Parent: parentSlug, IsSystem: c.IsSystem,
		})
	}
	user := categorization.BuildCategoryReviewPrompt(input)
	tokens := (len(categorization.CategoryReviewSystemPrompt)+3)/4 + (len(user)+3)/4
	if tokens < 1 {
		tokens = 1
	}
	return tokens, true
}

func encodeCategorySuggestions(suggestions []CategorySuggestion) (string, error) {
	if suggestions == nil {
		suggestions = []CategorySuggestion{}
	}
	raw, err := json.Marshal(suggestions)
	return string(raw), err
}

func decodeCategorySuggestions(raw *string) []CategorySuggestion {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var out []CategorySuggestion
	if json.Unmarshal([]byte(*raw), &out) != nil || len(out) == 0 {
		return nil
	}
	return out
}

func (s *CategorizationRuleService) previewCategorySuggestions(ctx context.Context, uid int64, req PatternRequest) []CategorySuggestion {
	if s.db == nil {
		return nil
	}
	if req.Reanalyze && req.Since == nil {
		return nil
	}
	job, err := repository.NewClassificationQueueRepository(s.db).LatestAnalysisJob(ctx, uid)
	if err != nil || job == nil || !job.Reanalyze || job.SummaryState != "completed" {
		return nil
	}
	if req.Since != nil && (job.Since == nil || !job.Since.Equal(*req.Since)) {
		return nil
	}
	suggestions := decodeCategorySuggestions(job.SummaryResult)
	if len(suggestions) == 0 {
		return nil
	}
	cats, err := s.catRepo.List(ctx, uid)
	if err != nil {
		return nil
	}
	all := newCategoryCatalog(cats)
	out := make([]CategorySuggestion, 0, len(suggestions))
	for _, suggestion := range suggestions {
		if all.stillApplies(suggestion) {
			out = append(out, suggestion)
		}
	}
	return out
}
