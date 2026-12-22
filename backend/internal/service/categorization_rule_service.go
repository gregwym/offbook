package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

var (
	ErrRuleNotFound       = inputError("categorization rule not found")
	ErrEmptyPattern       = inputError("pattern must not be empty")
	ErrInvalidMatchType   = inputError("match_type must be one of: contains, regex, exact")
	ErrInvalidRegex       = inputError("pattern is not a valid regular expression")
	ErrInvalidPriority    = inputError("priority must be >= 0")
	ErrInvalidRuleOrder   = inputError("rule order must list each of your rules exactly once")
	ErrUnknownCategory    = inputError("category does not exist")
	ErrInvalidApplyScope  = inputError("scope must be one of: all, uncategorized, plaid_default")
	ErrRenameTooLong      = inputError("rename_merchant must be at most 200 characters")
	ErrUnknownRuleAccount = inputError("account does not exist")
	ErrInvalidAmountRange = inputError("amount_min and amount_max must be >= 0 and amount_min <= amount_max")
	ErrRuleHasNoAction    = inputError("rule must set a category, rename the merchant, add tags, hide or mark reviewed")
	// ErrRuleApplyRunNotFound: no such apply run for this user (#565).
	ErrRuleApplyRunNotFound = inputError("rule apply run not found")
	// ErrRuleApplyNotUndoable: the run was already undone, or a newer run
	// exists and must be undone first (#565).
	ErrRuleApplyNotUndoable = inputError("only your latest rules run can be undone, once")
	// ErrAnalysisJobNotFound: no such manual analysis job for this owner.
	ErrAnalysisJobNotFound = inputError("analysis job not found")
)

// maxRenameMerchant bounds a rule's merchant rename; merchant names are
// display labels, not free text.
const maxRenameMerchant = 200

var validMatchTypes = map[string]struct{}{
	"contains": {},
	"regex":    {},
	"exact":    {},
}

type CreateRuleInput struct {
	Pattern   string
	MatchType string
	// CategoryID is the category to set; nil keeps each matched row's
	// category, and the rule then needs another action (#553).
	CategoryID *int64
	// AssetID, when set, narrows the rule to transactions whose
	// asset_id matches. Either Pattern OR AssetID must be supplied —
	// a rule with neither has nothing to match on.
	AssetID *int64
	// RenameMerchant, when non-blank, is written to merchant_name on every
	// row the rule wins (#534). Blank means no rename.
	RenameMerchant *string
	// HideMatches hides the flow rows the rule wins (#536).
	HideMatches bool
	// MarkReviewed marks the flow rows the rule wins reviewed (#538).
	MarkReviewed bool
	// AddTags are added to the flow rows the rule wins (#546).
	AddTags []string
	// AccountID narrows the rule to one of the user's accounts (#550).
	AccountID *int64
	// AmountMin / AmountMax bound |amount|, inclusive (#550).
	AmountMin *decimal.Decimal
	AmountMax *decimal.Decimal
	Priority  int
	IsActive  *bool
}

// UpdateRuleInput is a sparse patch. Nil pointer = leave alone.
// ClearAssetID drops asset binding without losing the difference between
// "leave alone" and "clear" the way a nil AssetID would.
type UpdateRuleInput struct {
	Pattern    *string
	MatchType  *string
	CategoryID *int64
	// ClearCategoryID makes the rule keep each matched row's category (#553).
	ClearCategoryID bool
	AssetID         *int64
	ClearAssetID    bool
	// RenameMerchant sets the rename; a blank string clears it (#534).
	RenameMerchant *string
	// HideMatches turns hiding on or off (#536). Turning it off leaves
	// already-hidden rows hidden.
	HideMatches *bool
	// MarkReviewed turns review marking on or off (#538). Turning it off
	// leaves already-reviewed rows reviewed.
	MarkReviewed *bool
	// AddTags replaces the rule's tags (#546); nil leaves them alone, an
	// empty list clears them. Rows keep tags the rule already added.
	AddTags *[]string
	// AccountID / AmountMin / AmountMax set a condition (#550); the Clear*
	// flags drop it. Nil and false leave it alone.
	AccountID      *int64
	ClearAccountID bool
	AmountMin      *decimal.Decimal
	ClearAmountMin bool
	AmountMax      *decimal.Decimal
	ClearAmountMax bool
	Priority       *int
	IsActive       *bool
}

// normRename trims a rename and maps blank to nil (no rename).
func normRename(p *string) *string {
	if p == nil {
		return nil
	}
	v := strings.TrimSpace(*p)
	if v == "" {
		return nil
	}
	return &v
}

// CategorizationRuleService owns rule validation and CRUD. It depends on
// CategoryRepository only to verify CategoryID points at a real row — rules
// have no cross-user visibility, so no further dependencies are needed.
//
// txRepo + db are optional dependencies used by Apply to bulk re-categorize
// existing transactions against the user's current rules. CRUD continues to
// work without them; if Apply is called and they're nil, it returns
// ErrInvalidApplyScope so the router can fail loudly during wiring.
type CategorizationRuleService struct {
	repo     repository.CategorizationRuleRepository
	catRepo  repository.CategoryRepository
	txRepo   repository.TransactionRepository
	acctRepo repository.AccountRepository
	db       *gorm.DB
}

func NewCategorizationRuleService(
	repo repository.CategorizationRuleRepository,
	catRepo repository.CategoryRepository,
) *CategorizationRuleService {
	return &CategorizationRuleService{repo: repo, catRepo: catRepo}
}

// WithBulkApply wires the dependencies needed for the Apply (bulk
// re-categorize) endpoint — a transaction repository for the scan and a
// *gorm.DB so each chunk runs in its own DB transaction. Returns the
// receiver for one-line construction in the router.
func (s *CategorizationRuleService) WithBulkApply(txRepo repository.TransactionRepository, db *gorm.DB) *CategorizationRuleService {
	s.txRepo = txRepo
	s.db = db
	return s
}

// WithAccounts wires the account repository used to check that a rule's
// account condition (#550) names one of the caller's own accounts.
func (s *CategorizationRuleService) WithAccounts(acctRepo repository.AccountRepository) *CategorizationRuleService {
	s.acctRepo = acctRepo
	return s
}

func (s *CategorizationRuleService) Create(ctx context.Context, userID int64, in CreateRuleInput) (*model.CategorizationRule, error) {
	r := &model.CategorizationRule{
		UserID:         userID,
		Pattern:        strings.TrimSpace(in.Pattern),
		MatchType:      strings.TrimSpace(in.MatchType),
		CategoryID:     in.CategoryID,
		AssetID:        in.AssetID,
		Priority:       in.Priority,
		IsActive:       true,
		RenameMerchant: normRename(in.RenameMerchant),
		HideMatches:    in.HideMatches,
		MarkReviewed:   in.MarkReviewed,
		AccountID:      in.AccountID,
		AmountMin:      in.AmountMin,
		AmountMax:      in.AmountMax,
	}
	if in.IsActive != nil {
		r.IsActive = *in.IsActive
	}
	if err := s.setAddTags(ctx, r, in.AddTags); err != nil {
		return nil, err
	}
	if err := s.validate(ctx, r); err != nil {
		return nil, err
	}
	if err := s.validateAccount(ctx, userID, r.AccountID); err != nil {
		return nil, err
	}
	if err := s.repo.Create(ctx, r); err != nil {
		return nil, fmt.Errorf("create rule: %w", err)
	}
	return r, nil
}

func (s *CategorizationRuleService) Get(ctx context.Context, userID, id int64) (*model.CategorizationRule, error) {
	r, err := s.repo.GetByID(ctx, userID, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrRuleNotFound
		}
		return nil, err
	}
	return r, nil
}

func (s *CategorizationRuleService) List(ctx context.Context, userID int64) ([]model.CategorizationRule, error) {
	return s.repo.List(ctx, userID)
}

func (s *CategorizationRuleService) Update(ctx context.Context, userID, id int64, in UpdateRuleInput) (*model.CategorizationRule, error) {
	r, err := s.repo.GetByID(ctx, userID, id)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrRuleNotFound
		}
		return nil, err
	}
	if in.Pattern != nil {
		r.Pattern = strings.TrimSpace(*in.Pattern)
	}
	if in.MatchType != nil {
		r.MatchType = strings.TrimSpace(*in.MatchType)
	}
	switch {
	case in.ClearCategoryID:
		r.CategoryID = nil
	case in.CategoryID != nil:
		r.CategoryID = in.CategoryID
	}
	switch {
	case in.ClearAssetID:
		r.AssetID = nil
	case in.AssetID != nil:
		r.AssetID = in.AssetID
	}
	if in.RenameMerchant != nil {
		r.RenameMerchant = normRename(in.RenameMerchant)
	}
	if in.HideMatches != nil {
		r.HideMatches = *in.HideMatches
	}
	if in.MarkReviewed != nil {
		r.MarkReviewed = *in.MarkReviewed
	}
	if in.AddTags != nil {
		if err := s.setAddTags(ctx, r, *in.AddTags); err != nil {
			return nil, err
		}
	}
	switch {
	case in.ClearAccountID:
		r.AccountID = nil
	case in.AccountID != nil:
		if r.AccountID == nil || *r.AccountID != *in.AccountID {
			if err := s.validateAccount(ctx, userID, in.AccountID); err != nil {
				return nil, err
			}
		}
		r.AccountID = in.AccountID
	}
	switch {
	case in.ClearAmountMin:
		r.AmountMin = nil
	case in.AmountMin != nil:
		r.AmountMin = in.AmountMin
	}
	switch {
	case in.ClearAmountMax:
		r.AmountMax = nil
	case in.AmountMax != nil:
		r.AmountMax = in.AmountMax
	}
	if in.Priority != nil {
		r.Priority = *in.Priority
	}
	if in.IsActive != nil {
		r.IsActive = *in.IsActive
	}
	if err := s.validate(ctx, r); err != nil {
		return nil, err
	}
	if err := s.repo.Update(ctx, r); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrRuleNotFound
		}
		return nil, fmt.Errorf("update rule: %w", err)
	}
	return r, nil
}

// setAddTags normalizes tags like transaction tags (#544) and, when the
// transaction repository is wired, reuses the user's existing spelling.
func (s *CategorizationRuleService) setAddTags(ctx context.Context, r *model.CategorizationRule, tags []string) error {
	norm, err := NormalizeTags(tags)
	if err != nil {
		return err
	}
	if s.txRepo != nil {
		if norm, err = canonicalizeTags(ctx, s.txRepo, r.UserID, norm); err != nil {
			return fmt.Errorf("canonical tags: %w", err)
		}
	}
	r.AddTags = norm
	return nil
}

func (s *CategorizationRuleService) SoftDelete(ctx context.Context, userID, id int64) error {
	if err := s.repo.SoftDelete(ctx, userID, id); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrRuleNotFound
		}
		return fmt.Errorf("soft delete rule: %w", err)
	}
	return nil
}

// rulePriorityStep spaces reordered priorities so a rule created later
// (max + 10, see RulesPage) still lands on top without renumbering.
const rulePriorityStep = 10

// Reorder sets the run order of all the user's rules: ids[0] runs first.
// ids must list every live rule of the user exactly once; otherwise
// ErrInvalidRuleOrder and nothing changes. Priorities are rewritten in one
// DB transaction so List returns exactly this order afterwards (#540).
func (s *CategorizationRuleService) Reorder(ctx context.Context, userID int64, ids []int64) ([]model.CategorizationRule, error) {
	if s.db == nil {
		return nil, errors.New("reorder: db not wired")
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		repo := repository.NewCategorizationRuleRepository(tx)
		current, err := repo.List(ctx, userID)
		if err != nil {
			return err
		}
		if len(ids) != len(current) {
			return ErrInvalidRuleOrder
		}
		owned := make(map[int64]bool, len(current))
		for _, r := range current {
			owned[r.ID] = true
		}
		seen := make(map[int64]bool, len(ids))
		for _, id := range ids {
			if !owned[id] || seen[id] {
				return ErrInvalidRuleOrder
			}
			seen[id] = true
		}
		for i, id := range ids {
			if err := repo.SetPriority(ctx, userID, id, (len(ids)-i)*rulePriorityStep); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrInvalidRuleOrder) {
			return nil, err
		}
		return nil, fmt.Errorf("reorder rules: %w", err)
	}
	return s.repo.List(ctx, userID)
}

// validateAccount checks that an account condition (#550) names one of the
// user's own live accounts. It runs when the condition is set or changed, so
// a rule whose account was later deleted can still be edited (it just never
// matches again).
func (s *CategorizationRuleService) validateAccount(ctx context.Context, userID int64, accountID *int64) error {
	if accountID == nil {
		return nil
	}
	if s.acctRepo == nil {
		return errors.New("validate account: account repository not wired")
	}
	// GetByID is user-scoped: another user's account reads as not found.
	if _, err := s.acctRepo.GetByID(ctx, userID, *accountID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrUnknownRuleAccount
		}
		return fmt.Errorf("validate account: %w", err)
	}
	return nil
}

func (s *CategorizationRuleService) validate(ctx context.Context, r *model.CategorizationRule) error {
	// A rule needs *something* to match on. Asset-only rules are valid
	// (e.g. "every AAPL leg → Investments"); pattern-only rules are the
	// original M4 shape. A rule with neither has nothing to match.
	if r.Pattern == "" && r.AssetID == nil {
		return ErrEmptyPattern
	}
	// MatchType is still required when there's a pattern; ignored when
	// the rule is purely asset-bound.
	if r.Pattern != "" {
		if _, ok := validMatchTypes[r.MatchType]; !ok {
			return ErrInvalidMatchType
		}
		if r.MatchType == "regex" {
			if _, err := regexp.Compile(r.Pattern); err != nil {
				return ErrInvalidRegex
			}
		}
	}
	if r.Priority < 0 {
		return ErrInvalidPriority
	}
	if r.RenameMerchant != nil && len([]rune(*r.RenameMerchant)) > maxRenameMerchant {
		return ErrRenameTooLong
	}
	if (r.AmountMin != nil && r.AmountMin.IsNegative()) ||
		(r.AmountMax != nil && r.AmountMax.IsNegative()) ||
		(r.AmountMin != nil && r.AmountMax != nil && r.AmountMin.GreaterThan(*r.AmountMax)) {
		return ErrInvalidAmountRange
	}

	if r.CategoryID == nil {
		if r.RenameMerchant == nil && !r.HideMatches && !r.MarkReviewed && len(r.AddTags) == 0 {
			return ErrRuleHasNoAction
		}
		return nil
	}
	if _, err := s.catRepo.GetVisible(ctx, &r.UserID, *r.CategoryID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrUnknownCategory
		}
		return fmt.Errorf("validate category: %w", err)
	}
	return nil
}
