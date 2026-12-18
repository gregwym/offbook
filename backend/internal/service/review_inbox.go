package service

import (
	"context"
	"slices"
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// The preview shows how many unreviewed transactions remain after applying.
type ReviewInbox struct {
	Total int `json:"total"`
}

func (s *CategorizationRuleService) reviewInbox(ctx context.Context, uid int64) (*ReviewInbox, error) {
	rows, err := repository.ReviewRows(ctx, s.db, uid)
	if err != nil {
		return nil, err
	}
	return &ReviewInbox{Total: len(rows)}, nil
}

func organizerSource(source string) bool {
	switch source {
	case "plaid", "csv", "pdf", "photo", "manual":
		return true
	}
	return false
}

// reviewOnlyGroups adds explicit review-only entries for unreviewed inbox rows
// that the normal categorization scope deliberately does not read. The scope
// conditions mirror ListForCategorizationScope(CategorizationScopeOrganize):
// pending, split, hidden, restored or unsupported-source rows are excluded
// there, never filled in from whatever is left over after decisions. These
// groups only settle review and never enter analysis, rules or suggestions.
func (s *CategorizationRuleService) addReviewOnlyGroups(ctx context.Context, uid int64, b *patternBook) error {
	rows, err := repository.ReviewRows(ctx, s.db, uid)
	if err != nil {
		return err
	}
	splits, err := repository.SplitTransactionIDs(ctx, s.db, uid)
	if err != nil {
		return err
	}
	byPurpose := map[string]*pattern{}
	var order []string
	symbols := map[int64]string{}
	for i := range rows {
		t := rows[i]
		if t.ReviewedAt != nil {
			continue
		}
		var states []string
		excluded := splits[t.ID] || t.HiddenAt != nil || t.RestoredAfterUserDeleteAt != nil || !organizerSource(t.Source)
		// Ordinary uncategorized pending purchases with a usable name are
		// covered by the main organizer scan for explicit analysis. Other
		// pending rows (categorized, unnamed, split, hidden, restored or
		// unsupported) stay review-only as before.
		hasName := strings.TrimSpace(value(t.MerchantName)) != ""
		if !hasName {
			hasName = transactionClassificationName(&t) != ""
		}
		mainPending := b.config != nil && t.Pending && t.Kind == model.KindFlow && t.CategoryID == nil && t.CategorizationMethod == nil && hasName
		if !excluded && mainPending {
			continue
		}
		if t.Pending {
			states = append(states, "Pending")
		}
		if splits[t.ID] {
			states = append(states, "Split")
		}
		if t.HiddenAt != nil {
			states = append(states, "Hidden")
		}
		if t.RestoredAfterUserDeleteAt != nil {
			states = append(states, "Restored")
		}
		if !organizerSource(t.Source) {
			states = append(states, "Unsupported source")
		}
		if len(states) == 0 {
			continue
		}
		status := strings.Join(states, " · ")
		name := categorization.NormalizeMerchantKey(t.MerchantName, t.DescriptionClean)
		direction := categorization.AmountSignCredit
		if t.Amount.IsNegative() {
			direction = categorization.AmountSignDebit
		}
		cat := value(t.CategoryID)
		purpose := digest(t.AccountID, t.AssetID, t.Source, direction, name, cat, value(t.CategorizationMethod), status)
		if name == "" {
			purpose = digest(purpose, t.ID)
			name = "Unidentified"
		}
		g := byPurpose[purpose]
		if g == nil {
			symbol, ok := symbols[t.AssetID]
			if !ok {
				a, err := repository.NewAssetRepository(s.db).GetByID(ctx, t.AssetID)
				if err != nil {
					return err
				}
				symbol = a.Symbol
				symbols[t.AssetID] = symbol
			}
			g = &pattern{
				PatternGroup: PatternGroup{
					Merchant: name, Direction: direction, AccountID: t.AccountID, Source: t.Source,
					Symbol: symbol, From: b.cats[cat].Name, To: b.cats[cat].Name,
					Review: true, ReviewOnly: true, Status: status, NoSuggestion: true,
					MarksReviewed: true, FromID: cat, Reason: markOnlyReason(status, t.Pending, cat),
					BudgetFrom: b.budget(cat), BudgetTo: b.budget(cat),
				},
				mapped: 0, fixed: true,
			}
			byPurpose[purpose] = g
			order = append(order, purpose)
		}
		symbol := symbols[t.AssetID]
		g.rows = append(g.rows, patternRow{before: t, after: t})
		g.Count++
		g.Unreviewed++
		g.Amount = g.Amount.Add(t.Amount)
		if g.Sample == "" {
			g.Sample = t.TransactionDate.Format("2006-01-02") + " · " + t.Amount.String() + " " + symbol
		}
	}
	for _, purpose := range order {
		g := byPurpose[purpose]
		state := make([]any, 0, len(g.rows)*9+1)
		for i := range g.rows {
			r := &g.rows[i]
			state = append(state, r.before.ID, r.before.UpdatedAt, value(r.before.ReviewedAt),
				value(r.before.CategoryID), value(r.before.CategorizationMethod), r.before.Pending,
				value(r.before.HiddenAt), value(r.before.RestoredAfterUserDeleteAt), splits[r.before.ID])
		}
		g.Key = digest(purpose, state)
		b.groups = append(b.groups, g)
	}
	return nil
}

// markOnlyReason explains why a review-only entry cannot take a category.
// An ordinary uncategorized pending expense is waiting for the bank, not for
// an analysis retry or a review tick.
func markOnlyReason(status string, pending bool, category int64) string {
	if pending && category == 0 && status == "Pending" {
		return "Pending · waiting for the bank to post; not sent for analysis while pending; marks reviewed only"
	}
	return status + " · marks reviewed only"
}

// An unrelated use of the merchant still requires opt-in. Only collapse
// confidence levels when the destination and the independent evidence agree.
func (b *patternBook) decisionKey(g *pattern, threshold float64) string {
	if !g.Review || !g.MarksReviewed || g.conflictingChoices || g.bank.Product != "bank" || g.mapped == 0 {
		return ""
	}
	if g.FromID != 0 && g.FromID != g.mapped || !g.Create && g.To != b.cats[g.mapped].Name {
		return ""
	}
	agrees := g.bank.Confidence == "MEDIUM" && threshold > 0 && g.verdict != nil &&
		g.verdict.Confidence >= threshold && b.cache[g.cacheKey].CategoryID == g.mapped
	if !trusted(g.bank.Confidence) && !agrees {
		return ""
	}
	g.Purpose = bankPurpose(g.bank)
	if g.Purpose == "" {
		return ""
	}
	if g.mixed && !g.Create {
		g.Reason = "This merchant has several uses. Confirm just this bank purpose."
	}
	return digest(g.AccountID, g.rows[0].before.AssetID, g.Source, g.Merchant, g.Direction,
		g.bank.Primary, g.bank.Detailed, g.FromID, g.To, g.Parent, g.Create, g.Reliable, g.ChangesTags, g.CanKeep)
}

// Keep provider caches granular. Join decisions only after resolving
// destinations and include every member in stale-preview and skip checks.
func (b *patternBook) decisions(threshold float64, daily bool) {
	byPurpose := map[string]*pattern{}
	decisions := b.groups[:0]
	for _, g := range b.groups {
		if g.evidenceOnly || !b.propose(g, threshold, daily) {
			continue
		}
		if daily {
			decisions = append(decisions, g)
			continue
		}
		g.CanKeep = g.Review && g.MarksReviewed && g.FromID != 0 && !manualCategory(&g.rows[0].before) &&
			slices.ContainsFunc(b.options, func(o categorization.CategoryOption) bool { return o.ID == g.FromID })
		if key := b.decisionKey(g, threshold); key != "" {
			if prior := byPurpose[key]; prior != nil {
				prior.rows = append(prior.rows, g.rows...)
				prior.Count += g.Count
				prior.Unreviewed += g.Unreviewed
				prior.Amount = prior.Amount.Add(g.Amount)
				prior.Key = digest(prior.Key, g.Key)
				prior.skipped = prior.skipped || g.skipped
				if !slices.Contains(strings.Split(prior.Evidence, " · "), g.Evidence) {
					prior.Evidence += " · " + g.Evidence
				}
				continue
			}
			byPurpose[key] = g
		}
		decisions = append(decisions, g)
	}
	b.groups = decisions
}
