package service

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"unicode/utf8"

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

func categoryDisplayPath(cats map[int64]model.Category, c model.Category) string {
	if c.ParentID != nil {
		if p, ok := cats[*c.ParentID]; ok && p.ID != 0 {
			return p.Name + " › " + c.Name
		}
	}
	return c.Name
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
	if b.config == nil || (s.settings == nil && s.globalSettings == nil) || s.factory == nil {
		return nil, ErrCategorizationSettings
	}
	var p *ResolvedProvider
	var err error
	if s.globalSettings != nil {
		p, err = s.globalSettings.ResolveCategorizationForUser(ctx, uid)
	} else {
		p, err = s.settings.Resolve(ctx, uid)
	}
	if err != nil {
		return nil, err
	}
	if p == nil || p.Since == nil || !p.Since.Equal(*b.config.CategorizeSince) || p.Provider != b.config.PreferredProvider || p.Model != value(b.config.PreferredModel) || p.Endpoint != value(b.config.APIEndpoint) || p.Effort != b.sentEffort() {
		return nil, ErrCategorizationSettings
	}
	if s.globalSettings != nil && (p.ConnectionID != b.targetConnection || p.Revision != b.targetRevision) {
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
	byID := map[int64]model.Category{}
	for _, c := range cats {
		if c.IsReconciliationCategory() {
			continue
		}
		bySlug[c.Slug] = c
		byID[c.ID] = c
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
		if src.ParentID != nil {
			if p, ok := byID[*src.ParentID]; ok {
				suggestion.Parent = p.Name
			}
		}
		before := categoryDisplayPath(byID, src)
		parentPath := ""
		if src.ParentID != nil {
			if p, ok := byID[*src.ParentID]; ok {
				parentPath = p.Name
			}
		}
		switch action {
		case "rename":
			name := strings.Join(strings.Fields(item.NewName), " ")
			if name == "" || utf8.RuneCountInString(name) > MaxCategoryName || strings.EqualFold(name, src.Name) {
				continue
			}
			taken := false
			for _, other := range bySlug {
				if other.ID != src.ID && strings.EqualFold(other.Name, name) {
					taken = true
					break
				}
			}
			if taken {
				continue
			}
			suggestion.ProposedName = name
			suggestion.ProposedParentID = src.ParentID
			suggestion.ProposedParent = suggestion.Parent
			after := name
			if parentPath != "" {
				after = parentPath + " › " + name
			}
			suggestion.Before, suggestion.After = before, after
		case "move":
			parentSlug := strings.TrimSpace(item.NewParentSlug)
			var targetParent *model.Category
			if parentSlug != "" {
				p, ok := bySlug[parentSlug]
				if !ok || p.ID == src.ID || p.ParentID != nil || p.IsReconciliationCategory() {
					continue
				}
				targetParent = &p
			}
			if src.ParentID == nil && targetParent == nil {
				continue
			}
			if targetParent != nil && src.ParentID != nil && *src.ParentID == targetParent.ID {
				continue
			}
			// The taxonomy is two levels deep: a category that still groups
			// subcategories cannot move under another parent.
			if entry.usage.Subcategories > 0 && targetParent != nil {
				continue
			}
			suggestion.ProposedName = src.Name
			after := src.Name
			if targetParent != nil {
				id := targetParent.ID
				suggestion.ProposedParentID = &id
				suggestion.ProposedParent = targetParent.Name
				after = targetParent.Name + " › " + src.Name
			}
			suggestion.Before, suggestion.After = before, after
		case "merge":
			targetSlug := strings.TrimSpace(item.TargetSlug)
			target, ok := bySlug[targetSlug]
			if !ok || target.ID == src.ID || target.IsReconciliationCategory() {
				continue
			}
			if target.ParentID != nil && *target.ParentID == src.ID {
				continue
			}
			suggestion.TargetID = target.ID
			suggestion.Target = target.Name
			suggestion.ProposedName = target.Name
			suggestion.ProposedParentID = target.ParentID
			suggestion.Before = before
			suggestion.After = categoryDisplayPath(byID, target)
		default:
			continue
		}
		if suggestion.Before == "" || suggestion.After == "" || suggestion.Before == suggestion.After {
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
	byID := make(map[int64]model.Category, len(cats))
	for _, c := range cats {
		if c.IsReconciliationCategory() {
			continue
		}
		byID[c.ID] = c
	}
	out := make([]CategorySuggestion, 0, len(suggestions))
	for _, suggestion := range suggestions {
		src, ok := byID[suggestion.CategoryID]
		if !ok {
			continue
		}
		switch suggestion.Action {
		case "rename":
			if strings.TrimSpace(suggestion.ProposedName) != "" &&
				strings.EqualFold(strings.TrimSpace(src.Name), strings.TrimSpace(suggestion.ProposedName)) {
				continue
			}
		case "move":
			if suggestion.ProposedParentID == nil {
				if src.ParentID == nil {
					continue
				}
			} else {
				if _, ok := byID[*suggestion.ProposedParentID]; !ok {
					continue
				}
				if src.ParentID != nil && *src.ParentID == *suggestion.ProposedParentID {
					continue
				}
			}
		case "merge":
			if suggestion.TargetID == 0 {
				continue
			}
			if _, ok := byID[suggestion.TargetID]; !ok {
				continue
			}
		}
		out = append(out, suggestion)
	}
	return out
}
