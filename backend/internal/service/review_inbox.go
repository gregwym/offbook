package service

import (
	"context"
	"slices"
	"strings"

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
