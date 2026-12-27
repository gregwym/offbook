package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// AI-import domain errors (ADR-0019 §7). Handlers map each to an HTTP code.
var (
	ErrImportStagingUnavailable = errors.New("ai import staging not configured")
	ErrImportJobNotFound        = errors.New("import job not found")
	ErrImportJobNotPending      = errors.New("import job is not awaiting commit")
	ErrImportJobDiscarded       = errors.New("this preview was discarded")
)

// CommitJob applies the rows staged by an extraction. It re-validates and
// dedups exactly like any import, inserts the new rows, and marks the job
// completed without a second extractor call. choices are this request's
// per-row categories; they are never stored with the job.
func (s *TransactionService) CommitJob(ctx context.Context, userID, jobID int64, choices map[string]int64) (*ImportResult, error) {
	if s.jobRepo == nil {
		return nil, ErrImportStagingUnavailable
	}
	job, err := s.jobRepo.GetForUser(ctx, userID, jobID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrImportJobNotFound
		}
		return nil, err
	}
	if job.DiscardedAt != nil {
		return nil, ErrImportJobDiscarded
	}
	if job.Status != "extracted" {
		return nil, ErrImportJobNotPending
	}
	if job.AccountID == nil {
		return nil, fmt.Errorf("staged job %d has no account", jobID)
	}

	// The claim, every ledger/position/observation write and the job's
	// "completed" mark share one DB transaction (#651): a commit that fails at
	// any step — or a process that dies mid-commit — leaves no rows behind and
	// the job still "extracted", so the same preview can be committed again.
	//
	// Claiming first (#649) makes a concurrent commit of the same job block on
	// the row lock and then see it no longer "extracted", so it is refused
	// instead of re-running the import and overwriting the audit row.
	scoped := *s
	if job.ContentHash != nil {
		scoped.documentHash = *job.ContentHash
	}
	s = &scoped
	if s.review.Preview {
		var ext ingestion.Extraction
		if err := json.Unmarshal(job.Extraction, &ext); err != nil {
			return nil, err
		}
		r, err := s.importStatement(ctx, userID, *job.AccountID, &ext, false, nil, choices)
		if err != nil {
			return nil, err
		}
		reconcile(r, &ext)
		r.JobID = &jobID
		return r, nil
	}
	// The commit applies exactly the preview the owner saw.
	if s.review.Version == "" {
		return nil, ErrDifferenceChanged
	}
	var res *ImportResult
	claimed := false
	err = s.inTx(ctx, func(ts *TransactionService) error {
		if err := lockBook(ts.db, userID); err != nil {
			return err
		}
		ok, err := ts.jobRepo.TransitionStatus(ctx, userID, jobID, "extracted", "processing")
		if err != nil {
			return fmt.Errorf("claim import job: %w", err)
		}
		if !ok {
			return ErrImportJobNotPending
		}
		claimed = true
		job.Status = "processing"

		var ext ingestion.Extraction
		if err := json.Unmarshal(job.Extraction, &ext); err != nil {
			return fmt.Errorf("rehydrate staged extraction: %w", err)
		}
		r, err := ts.importStatement(ctx, userID, *job.AccountID, &ext, true, &jobID, choices)
		if err != nil {
			return err
		}
		// Carry statement-total reconciliation onto the commit result and the
		// audit row; ImportStatement alone doesn't compute it.
		reconcile(r, &ext)

		now := time.Now()
		job.Status = "completed"
		applyResultToJob(job, r)
		job.CompletedAt = &now
		if err := ts.jobRepo.Update(ctx, job); err != nil {
			return fmt.Errorf("finalize import job: %w", err)
		}
		res = r
		return nil
	})
	if err != nil {
		if claimed && s.db == nil {
			// No transaction to roll the claim back (unit wiring): hand the
			// job back explicitly so the preview can be retried.
			_, _ = s.jobRepo.TransitionStatus(context.WithoutCancel(ctx), userID, jobID, "processing", "extracted")
		}
		return nil, err
	}
	res.JobID = &jobID
	if res.InsertedCount > 0 {
		NotifyClassificationWork()
	}
	return res, nil
}

// reconcile compares the signed sum of valid (importable) rows to statement
// evidence and records the result on the preview for the UI. Structured AI
// statements use their signed opening/closing, breakdown, counts and running
// balances; arbitrary absolute totals never count as a match. Legacy
// non-structured imports (CSV and older jobs) keep the existing behaviour.
func reconcile(res *ImportResult, ext *ingestion.Extraction) {
	net := ingestion.CashMovement(ext.Rows).Net
	res.RowSum = net.String()
	res.DocTotals = ext.DocTotals
	if ext.Statement != nil {
		res.Checks = ingestion.CheckAssets(ext)
		unknown := slices.ContainsFunc(res.Checks, func(c ingestion.AssetCheck) bool { return c.State == ingestion.AssetUnchecked && c.Rows > 0 })
		// Rows without a basis to check them never count as a match.
		if checked, differences := ingestion.CheckTotals(ext); checked && (len(differences) > 0 || !unknown) {
			res.Reconciled = new(len(differences) == 0)
		}
		return
	}
	if len(ext.DocTotals) == 0 {
		return // not applicable
	}
	absSum := net.Abs()
	matched := false
	for _, t := range ext.DocTotals {
		dt, err := decimal.NewFromString(strings.TrimSpace(t))
		if err != nil {
			continue
		}
		if dt.Abs().Equal(absSum) {
			matched = true
			break
		}
	}
	res.Reconciled = &matched
}
