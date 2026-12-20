package service

import (
	"context"
	"fmt"
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// DismissAllForTest stores the Skip the organizer offered before #939, so
// tests can check how existing dismissals behave now that Skip is gone.
func (s *CategorizationRuleService) DismissAllForTest(ctx context.Context, uid int64) error {
	var res ApplyResult
	b, err := s.patterns(ctx, uid, false, nil, &res)
	if err != nil {
		return err
	}
	for _, g := range b.groups {
		if err := repository.NewAICategorizationVerdictRepository(s.db).Upsert(ctx, &model.AICategorizationVerdict{UserID: uid, MerchantKey: g.skipKey, Provider: "local", Pattern: new("{}")}); err != nil {
			return err
		}
	}
	return nil
}

// OrganizedGroupForTest exposes the final groups and their member IDs after
// the organizer's real preview decisions, without widening product JSON.
type OrganizedGroupForTest struct {
	Key             string
	Merchant        string
	AccountID       int64
	Source          string
	Direction       string
	Review          bool
	ReviewOnly      bool
	Status          string
	Count           int
	Unreviewed      int
	FromID          int64
	From            string
	To              string
	ChangesCategory bool
	ChangesTags     bool
	NoSuggestion    bool
	Create          bool
	Reason          string
	RowIDs          []int64
	UnreviewedIDs   []int64
}

// ObserveOrganizedGroupsForTest receives the final groups of each real
// Organize/Preview call on this service until cleared with nil.
func (s *CategorizationRuleService) ObserveOrganizedGroupsForTest(fn func([]OrganizedGroupForTest)) {
	if fn == nil {
		s.organizeObserver = nil
		return
	}
	s.organizeObserver = func(groups []*pattern) {
		out := make([]OrganizedGroupForTest, 0, len(groups))
		for _, g := range groups {
			item := OrganizedGroupForTest{
				Key: g.Key, Merchant: g.Merchant, AccountID: g.AccountID, Source: g.Source, Direction: g.Direction,
				Review: g.Review, ReviewOnly: g.ReviewOnly, Status: g.Status, Count: g.Count, Unreviewed: g.Unreviewed, FromID: g.FromID, From: g.From, To: g.To,
				ChangesCategory: g.ChangesCategory, ChangesTags: g.ChangesTags, NoSuggestion: g.NoSuggestion, Create: g.Create, Reason: g.Reason,
			}
			for _, r := range g.rows {
				item.RowIDs = append(item.RowIDs, r.before.ID)
				if r.before.ReviewedAt == nil {
					item.UnreviewedIDs = append(item.UnreviewedIDs, r.before.ID)
				}
			}
			out = append(out, item)
		}
		fn(out)
	}
}

func (s *CategorizationRuleService) saveVerdictForMerchantForTest(ctx context.Context, uid int64, merchant, pattern string, categoryID int64, confidence float64) error {
	var res ApplyResult
	b, err := s.patterns(ctx, uid, false, nil, &res)
	if err != nil {
		return err
	}
	for _, g := range b.groups {
		if strings.EqualFold(g.Merchant, merchant) {
			return repository.NewAICategorizationVerdictRepository(s.db).Upsert(ctx, &model.AICategorizationVerdict{
				UserID: uid, MerchantKey: g.cacheKey, CategoryID: categoryID, Confidence: confidence, Provider: "fake", Pattern: &pattern,
			})
		}
	}
	return fmt.Errorf("no organizer group for merchant %q", merchant)
}

// SaveUnreadableAnalysisForTest stores valid JSON that cannot decode into a
// saved verdict shape, as an older or corrupted analysis could leave behind.
// The first fields decode cleanly before the confidence type error so callers
// can prove partially decoded values are discarded too.
// SaveEmptyAnalysisForTest stores the legacy empty refusal cache shape for
// every organizer group of one merchant: no category, new name, or reason.
func (s *CategorizationRuleService) SaveEmptyAnalysisForTest(ctx context.Context, uid int64, merchant string) (int, error) {
	var res ApplyResult
	b, err := s.patterns(ctx, uid, false, nil, &res)
	if err != nil {
		return 0, err
	}
	saved := 0
	const pattern = `{"ref":0,"analyzed_count":1,"guidance_digest":"0123456789abcdef"}`
	for _, g := range b.groups {
		if !strings.EqualFold(g.Merchant, merchant) {
			continue
		}
		if err := repository.NewAICategorizationVerdictRepository(s.db).Upsert(ctx, &model.AICategorizationVerdict{
			UserID: uid, MerchantKey: g.cacheKey, CategoryID: 0, Confidence: 0, Provider: "legacy", Pattern: new(pattern),
		}); err != nil {
			return saved, err
		}
		saved++
	}
	if saved == 0 {
		return 0, fmt.Errorf("no organizer group for merchant %q", merchant)
	}
	return saved, nil
}

func (s *CategorizationRuleService) SaveUnreadableAnalysisForTest(ctx context.Context, uid int64, merchant string) error {
	return s.saveVerdictForMerchantForTest(ctx, uid, merchant,
		`{"ref":0,"category_slug":"shopping","confidence":"oops","new_name":"Should Not Appear"}`, 0, .9)
}

// SaveAnalysisBelowThresholdForTest stores a decodable saved analysis whose
// confidence is below the configured organizer threshold.
func (s *CategorizationRuleService) SaveAnalysisBelowThresholdForTest(ctx context.Context, uid int64, merchant, slug string, categoryID int64, confidence float64) error {
	pattern := fmt.Sprintf(`{"ref":0,"category_slug":%q,"confidence":%g,"reason":"fixture"}`, slug, confidence)
	return s.saveVerdictForMerchantForTest(ctx, uid, merchant, pattern, categoryID, confidence)
}
