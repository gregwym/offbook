package service

import (
	"context"
	"errors"
	"fmt"
	"time"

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
	Recategorized  int `json:"recategorized"`
	Renamed        int `json:"renamed"`
	Hidden         int `json:"hidden"`
	MarkedReviewed int `json:"marked_reviewed"`
	Tagged         int `json:"tagged"`
	// DryRun is true when nothing was written; Updated and the per-action
	// counts then describe the rows that would change.
	DryRun bool `json:"dry_run"`
	// RunID identifies the committed run so it can be undone (#565). Nil on
	// a dry run and when nothing changed.
	RunID *int64 `json:"run_id,omitempty"`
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
	if d.ReviewChanged(t) {
		r.MarkedReviewed++
	}
	if d.TagsChanged(t) {
		r.Tagged++
	}
}

// Apply walks the user's transactions in chunks and re-runs the categorization
// engine against the current rule set. The scope filters which rows are
// scanned (see repository.CategorizationScope* constants); within the scanned
// set, rows whose categorization_method is 'manual' are always skipped (user
// picks are sacred). A row is updated only when a rule matches AND the
// resulting decision differs from the row's current state — re-runs are
// effectively idempotent.
func (s *CategorizationRuleService) Apply(ctx context.Context, userID int64, scope string) (ApplyResult, error) {
	return s.apply(ctx, userID, scope, false)
}

// Preview is Apply without writes: it reports how many rows the current rule
// set would re-categorize so the user can see the impact before committing.
func (s *CategorizationRuleService) Preview(ctx context.Context, userID int64, scope string) (ApplyResult, error) {
	return s.apply(ctx, userID, scope, true)
}

func (s *CategorizationRuleService) apply(ctx context.Context, userID int64, scope string, dryRun bool) (ApplyResult, error) {
	if scope == "" {
		scope = repository.CategorizationScopeAll
	}
	switch scope {
	case repository.CategorizationScopeAll,
		repository.CategorizationScopeUncategorized,
		repository.CategorizationScopePlaidDefault:
	default:
		return ApplyResult{}, ErrInvalidApplyScope
	}
	if s.txRepo == nil || s.db == nil {
		// Wiring bug — Apply was called on a service without WithBulkApply.
		// Return ErrInvalidApplyScope rather than panicking so the handler maps
		// it to a 400; the router should always call WithBulkApply.
		return ApplyResult{}, ErrInvalidApplyScope
	}

	stored, err := s.repo.List(ctx, userID)
	if err != nil {
		return ApplyResult{}, fmt.Errorf("load rules: %w", err)
	}
	rules := categorization.Compile(stored)

	result := ApplyResult{DryRun: dryRun}
	const chunkSize = 1000
	afterID := int64(0)

	for {
		batch, err := s.txRepo.ListForCategorizationScope(ctx, userID, scope, afterID, chunkSize)
		if err != nil {
			return result, fmt.Errorf("scan transactions: %w", err)
		}
		if len(batch) == 0 {
			break
		}
		// Wrap each chunk in its own DB transaction so a mid-chunk failure
		// commits prior chunks' progress. Per-row Update lives behind a
		// tx-bound repo so all writes hit the same Postgres transaction.
		err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			txRepo := repository.NewTransactionRepository(tx)
			// Prior state of each row this chunk changes, recorded in the
			// same transaction as the writes so the run can be undone (#565).
			var changes []model.RuleApplyChange
			for i := range batch {
				row := &batch[i]
				result.Scanned++
				afterID = row.ID

				if row.CategorizationMethod != nil && *row.CategorizationMethod == "manual" {
					result.SkippedManual++
					continue
				}
				d, ok := categorization.Match(rules, row)
				if !ok || d.SameAs(row) {
					continue
				}
				result.count(d, row)
				if dryRun {
					result.Updated++
					continue
				}
				change := model.ChangeFromTransaction(row)
				d.SetActions(row)
				if err := txRepo.Update(ctx, row); err != nil {
					return fmt.Errorf("update transaction %d: %w", row.ID, err)
				}
				change.AppliedUpdatedAt = row.UpdatedAt
				changes = append(changes, change)
				result.Updated++
			}
			if len(changes) == 0 {
				return nil
			}
			runRepo := repository.NewRuleApplyRunRepository(tx)
			if result.RunID == nil {
				run := &model.RuleApplyRun{UserID: userID, Scope: scope}
				if err := runRepo.Create(ctx, run); err != nil {
					return fmt.Errorf("record apply run: %w", err)
				}
				result.RunID = &run.ID
			}
			if err := runRepo.AddChanges(ctx, *result.RunID, changes); err != nil {
				return fmt.Errorf("record apply changes: %w", err)
			}
			return nil
		})
		if err != nil {
			return result, err
		}
		if len(batch) < chunkSize {
			break
		}
	}
	return result, nil
}

// LatestApplyRun returns the user's most recent committed apply run (#565),
// or ErrRuleApplyRunNotFound when there is none.
func (s *CategorizationRuleService) LatestApplyRun(ctx context.Context, userID int64) (*model.RuleApplyRun, error) {
	if s.db == nil {
		return nil, ErrRuleApplyRunNotFound
	}
	run, err := repository.NewRuleApplyRunRepository(s.db).Latest(ctx, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrRuleApplyRunNotFound
	}
	return run, err
}

// UndoApply reverts the user's latest apply run (#565): every row it changed
// gets its prior category, provenance, merchant, hidden, review and tag state
// back, in one DB transaction. A row modified since the run (a manual edit, a
// sync merge, a later rule at import) is kept as it is and counted in
// RowsKept. Amounts and balances are never touched — a rule run doesn't
// change them. Undoing twice, or undoing a run that isn't the latest, is
// ErrRuleApplyNotUndoable.
func (s *CategorizationRuleService) UndoApply(ctx context.Context, userID, runID int64) (*model.RuleApplyRun, error) {
	if s.db == nil {
		return nil, ErrRuleApplyRunNotFound
	}
	var out *model.RuleApplyRun
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		runRepo := repository.NewRuleApplyRunRepository(tx)
		run, err := runRepo.GetForUpdate(ctx, userID, runID)
		if errors.Is(err, repository.ErrNotFound) {
			return ErrRuleApplyRunNotFound
		}
		if err != nil {
			return err
		}
		if run.UndoneAt != nil {
			return ErrRuleApplyNotUndoable
		}
		latest, err := runRepo.Latest(ctx, userID)
		if err != nil {
			return err
		}
		if latest.ID != run.ID {
			return ErrRuleApplyNotUndoable
		}
		restored, err := runRepo.Restore(ctx, userID, run.ID)
		if err != nil {
			return fmt.Errorf("restore transactions: %w", err)
		}
		categories := repository.NewCategoryRepository(tx)
		// Delete children before parents so an unused proposed parent+child
		// pair is removed completely on undo.
		for i := len(run.CreatedCategories) - 1; i >= 0; i-- {
			id := run.CreatedCategories[i]
			usage, e := categories.Usage(ctx, userID, id)
			if e != nil {
				return e
			}
			if usage == (repository.CategoryUsage{}) {
				deleted := tx.Where("user_id=? AND id=? AND updated_at=created_at", userID, id).Delete(&model.Category{})
				if deleted.Error != nil {
					return deleted.Error
				}
				if deleted.RowsAffected == 0 {
					run.RetainedCategories++
				}
			} else {
				run.RetainedCategories++
			}
		}
		if err := runRepo.MarkUndone(ctx, run, time.Now().UTC(), restored, run.RowsChanged-restored); err != nil {
			return fmt.Errorf("mark run undone: %w", err)
		}
		out = run
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
