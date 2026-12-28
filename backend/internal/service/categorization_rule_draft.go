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
	// AddTags as on CreateRuleInput (#546).
	AddTags []string
	// AccountID / AmountMin / AmountMax as on CreateRuleInput (#550).
	AccountID *int64
	AmountMin *decimal.Decimal
	AmountMax *decimal.Decimal
	Priority  int
	IsActive  bool
	// IncludeManual lets manual picks count as matches and changes (#1198).
	// Nil defaults to true so previews show what a rule would cover; false
	// leaves manual picks out and reports only the ones this draft wins.
	IncludeManual *bool
}

// DraftPreview reports a draft rule's impact against the user's existing
// transactions without writing anything.
type DraftPreview struct {
	Scanned int `json:"scanned"`
	// Matched counts rows where the draft is the winning rule (after priority
	// ordering against the user's other rules), including manual picks unless
	// IncludeManual is explicitly false (#1198).
	Matched int `json:"matched"`
	// WouldChange is the subset of Matched whose stored category, rule,
	// merchant (when the draft renames), hidden state (when it hides)
	// or tags (when it tags) differ.
	WouldChange int `json:"would_change"`
	// WouldRecategorize is the subset of Matched whose category the draft
	// would change (#552).
	WouldRecategorize int `json:"would_recategorize"`
	// WouldRename is the subset of Matched whose merchant the draft's rename
	// would change (#534).
	WouldRename int `json:"would_rename"`
	// WouldHide is the subset of Matched the draft would hide (#536).
	WouldHide int `json:"would_hide"`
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

	includeManual := in.IncludeManual == nil || *in.IncludeManual
	out := DraftPreview{Samples: []string{}}
	rows, err := s.txRepo.ListForCategorizationScope(ctx, repository.ShownAccounts(userID), repository.CategorizationScopeAll)
	if err != nil {
		return out, fmt.Errorf("scan transactions: %w", err)
	}
	for i := range rows {
		row := &rows[i]
		out.Scanned++
		d, ok := categorization.Match(rules, row)
		if !ok || d.RuleID != draft.ID {
			continue
		}
		if isManualPick(row) && !includeManual {
			out.SkippedManual++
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
		if d.TagsChanged(row) {
			out.WouldTag++
		}
		if d.SameAs(row) {
			continue
		}
		out.WouldChange++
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
