package service

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

// ApplyResult summarizes a bulk-apply run.
type ApplyResult struct {
	Scanned       int `json:"scanned"`
	Updated       int `json:"updated"`
	SkippedManual int `json:"skipped_manual"`
	// Per-action subsets of Updated (#552), so the UI can say what changed
	// rather than calling every update a re-categorization. A row counts
	// once per action it gets; a row whose only change is the rule
	// provenance counts in none.
	Recategorized int `json:"recategorized"`
	Renamed       int `json:"renamed"`
	Hidden        int `json:"hidden"`
	Tagged        int `json:"tagged"`
	// DryRun is true when nothing was written; Updated and the per-action
	// counts then describe the rows that would change.
	DryRun bool `json:"dry_run"`
	// ReceiptID undoes the run. It is left out on a dry run and when nothing
	// changed.
	ReceiptID int64 `json:"receipt_id,omitempty"`
}

// count adds the actions d takes on t to the per-action counters. Call it
// before d is written to t.
func (r *ApplyResult) count(d categorization.Decision, t *model.Transaction) {
	if d.CategoryChanged(t) {
		r.Recategorized++
	}
	if d.MerchantChanged(t) {
		r.Renamed++
	}
	if d.HideChanged(t) {
		r.Hidden++
	}
	if d.TagsChanged(t) {
		r.Tagged++
	}
}

// Apply re-runs the rules over the owner's transactions as one change that can
// be undone. The scope says which rows are scanned (see the
// repository.CategorizationScope constants). What the owner picked by hand
// stays. A row changes only when a rule matches and decides something else
// than it has, so applying again changes nothing.
func (s *CategorizationRuleService) Apply(ctx context.Context, userID int64, scope string) (ApplyResult, error) {
	var out ApplyResult
	if s.db == nil {
		return out, ErrInvalidApplyScope
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		receipt := model.ChangeReceipt{UserID: userID, Origin: model.OriginRules}
		if err := repository.OpenReceipt(ctx, tx, &receipt); err != nil {
			return err
		}
		var err error
		if out, err = s.apply(ctx, repository.NewTransactionRepository(tx), userID, scope, false); err != nil {
			return err
		}
		_, err = repository.CloseReceipt(ctx, tx, &receipt)
		out.ReceiptID = receipt.ID
		return err
	})
	return out, err
}

// Preview is Apply without writes: it reports how many rows the current rule
// set would re-categorize so the user can see the impact before committing.
func (s *CategorizationRuleService) Preview(ctx context.Context, userID int64, scope string) (ApplyResult, error) {
	if s.txRepo == nil {
		return ApplyResult{}, ErrInvalidApplyScope
	}
	return s.apply(ctx, s.txRepo, userID, scope, true)
}

func (s *CategorizationRuleService) apply(ctx context.Context, rows repository.TransactionRepository, userID int64, scope string, dryRun bool) (ApplyResult, error) {
	result := ApplyResult{DryRun: dryRun}
	switch scope {
	case "", repository.CategorizationScopeAll,
		repository.CategorizationScopeUncategorized,
		repository.CategorizationScopePlaidDefault:
	default:
		return result, ErrInvalidApplyScope
	}
	stored, err := s.repo.List(ctx, userID)
	if err != nil {
		return result, fmt.Errorf("load rules: %w", err)
	}
	rules := categorization.Compile(stored)
	scanned, err := rows.ListForCategorizationScope(ctx, repository.AccountsWithHidden(userID), scope)
	if err != nil {
		return result, fmt.Errorf("scan transactions: %w", err)
	}
	for i := range scanned {
		row := &scanned[i]
		result.Scanned++
		if row.CategorizationMethod != nil && *row.CategorizationMethod == "manual" {
			result.SkippedManual++
			continue
		}
		d, ok := categorization.Match(rules, row)
		if !ok || d.SameAs(row) {
			continue
		}
		result.count(d, row)
		result.Updated++
		if dryRun {
			continue
		}
		d.SetActions(row)
		if err := rows.Update(ctx, row); err != nil {
			return result, fmt.Errorf("update transaction %d: %w", row.ID, err)
		}
	}
	return result, nil
}
