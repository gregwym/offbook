package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// DraftRuleInput is an unsaved rule to evaluate. RuleID, when set, means the
// draft replaces that stored rule (edit); otherwise it is a new rule.
type DraftRuleInput struct {
	RuleID    *int64
	Pattern   string
	MatchType string
	// CategoryID as on CreateRuleInput (#553).
	CategoryID *int64
	AssetID    *int64
	// RenameMerchant as on CreateRuleInput (#534).
	RenameMerchant *string
	// HideMatches as on CreateRuleInput (#536).
	HideMatches bool
	// MarkReviewed as on CreateRuleInput (#538).
	MarkReviewed bool
	// AddTags as on CreateRuleInput (#546).
	AddTags []string
	// AccountID / AmountMin / AmountMax as on CreateRuleInput (#550).
	AccountID *int64
	AmountMin *decimal.Decimal
	AmountMax *decimal.Decimal
	Priority  int
	IsActive  bool
}

// DraftPreview reports a draft rule's impact against the user's existing
// transactions without writing anything.
type DraftPreview struct {
	Scanned int `json:"scanned"`
	// Matched counts rows where the draft is the winning rule (after priority
	// ordering against the user's other rules), manual picks excluded.
	Matched int `json:"matched"`
	// WouldChange is the subset of Matched whose stored category, rule,
	// merchant (when the draft renames), hidden state (when it hides),
	// review state (when it marks reviewed) or tags (when it tags) differ.
	WouldChange int `json:"would_change"`
	// WouldRecategorize is the subset of Matched whose category the draft
	// would change (#552).
	WouldRecategorize int `json:"would_recategorize"`
	// WouldRename is the subset of Matched whose merchant the draft's rename
	// would change (#534).
	WouldRename int `json:"would_rename"`
	// WouldHide is the subset of Matched the draft would hide (#536).
	WouldHide int `json:"would_hide"`
	// WouldMarkReviewed is the subset of Matched the draft would mark
	// reviewed (#538).
	WouldMarkReviewed int `json:"would_mark_reviewed"`
	// WouldTag is the subset of Matched that would gain at least one of the
	// draft's tags (#546).
	WouldTag      int `json:"would_tag"`
	SkippedManual int `json:"skipped_manual"`
	// Samples are up to draftSampleLimit descriptions of matched rows.
	Samples []string `json:"samples"`
}

const draftSampleLimit = 5

// PreviewDraft validates the draft like Create/Update would, merges it into
// the user's rule set at its priority, and reports which transactions it would
// win. Nothing is written.
func (s *CategorizationRuleService) PreviewDraft(ctx context.Context, userID int64, in DraftRuleInput) (DraftPreview, error) {
	if s.txRepo == nil {
		return DraftPreview{}, ErrInvalidApplyScope
	}
	draft := &model.CategorizationRule{
		UserID:         userID,
		Pattern:        strings.TrimSpace(in.Pattern),
		MatchType:      strings.TrimSpace(in.MatchType),
		CategoryID:     in.CategoryID,
		AssetID:        in.AssetID,
		Priority:       in.Priority,
		IsActive:       in.IsActive,
		ID:             math.MaxInt64, // new rules get the highest id, so lose priority ties
		RenameMerchant: normRename(in.RenameMerchant),
		HideMatches:    in.HideMatches,
		MarkReviewed:   in.MarkReviewed,
		AccountID:      in.AccountID,
		AmountMin:      in.AmountMin,
		AmountMax:      in.AmountMax,
	}
	checkAccount := in.AccountID != nil
	if in.RuleID != nil {
		existing, err := s.repo.GetByID(ctx, userID, *in.RuleID)
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				return DraftPreview{}, ErrRuleNotFound
			}
			return DraftPreview{}, err
		}
		draft.ID = *in.RuleID
		if checkAccount && existing.AccountID != nil && *existing.AccountID == *in.AccountID {
			checkAccount = false
		}
	}
	if checkAccount {
		if err := s.validateAccount(ctx, userID, in.AccountID); err != nil {
			return DraftPreview{}, err
		}
	}
	if err := s.setAddTags(ctx, draft, in.AddTags); err != nil {
		return DraftPreview{}, err
	}
	if err := s.validate(ctx, draft); err != nil {
		return DraftPreview{}, err
	}
	stored, err := s.repo.List(ctx, userID)
	if err != nil {
		return DraftPreview{}, fmt.Errorf("load rules: %w", err)
	}
	merged := make([]model.CategorizationRule, 0, len(stored)+1)
	for _, r := range stored {
		if in.RuleID != nil && r.ID == *in.RuleID {
			continue
		}
		merged = append(merged, r)
	}
	merged = append(merged, *draft)
	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].Priority != merged[j].Priority {
			return merged[i].Priority > merged[j].Priority
		}
		return merged[i].ID < merged[j].ID
	})
	rules := categorization.Compile(merged)

	out := DraftPreview{Samples: []string{}}
	const chunkSize = 1000
	afterID := int64(0)
	for {
		batch, err := s.txRepo.ListForCategorizationScope(ctx, userID, repository.CategorizationScopeAll, afterID, chunkSize)
		if err != nil {
			return out, fmt.Errorf("scan transactions: %w", err)
		}
		for i := range batch {
			row := &batch[i]
			out.Scanned++
			afterID = row.ID
			if row.CategorizationMethod != nil && *row.CategorizationMethod == "manual" {
				out.SkippedManual++
				continue
			}
			d, ok := categorization.Match(rules, row)
			if !ok || d.RuleID != draft.ID {
				continue
			}
			out.Matched++
			if len(out.Samples) < draftSampleLimit {
				out.Samples = append(out.Samples, draftSampleText(row))
			}
			if d.CategoryChanged(row) {
				out.WouldRecategorize++
			}
			if d.MerchantChanged(row) {
				out.WouldRename++
			}
			if d.HideChanged(row) {
				out.WouldHide++
			}
			if d.ReviewChanged(row) {
				out.WouldMarkReviewed++
			}
			if d.TagsChanged(row) {
				out.WouldTag++
			}
			if d.SameAs(row) {
				continue
			}
			out.WouldChange++
		}
		if len(batch) < chunkSize {
			break
		}
	}
	return out, nil
}

// draftSampleText labels a preview sample. The raw bank description comes
// before the cleaned label (#588): rule patterns are written against the
// bank string, so the preview shows the text the pattern matched.
func draftSampleText(t *model.Transaction) string {
	for _, p := range []*string{t.MerchantName, t.Description, t.DescriptionClean} {
		if p != nil && strings.TrimSpace(*p) != "" {
			return strings.TrimSpace(*p)
		}
	}
	return "(no description)"
}
