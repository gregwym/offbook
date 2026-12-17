package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// AI-import domain errors (ADR-0019 §7). Handlers map each to an HTTP code.
var (
	ErrImportStagingUnavailable = errors.New("ai import staging not configured")
	ErrImportJobNotFound        = errors.New("import job not found")
	ErrImportJobNotPending      = errors.New("import job is not awaiting commit")
	ErrImportBlocked            = errors.New("this preview has unresolved blocking checks and cannot be committed")
	ErrImportJobDiscarded       = errors.New("this preview was discarded")
)

// ExtractAndStage runs a document extractor over a raw statement (the extractor
// re-validates every proposed row through ingestion's deterministic parsers),
// classifies the rows as a preview (writes no transactions), reconciles the row
// sum against any detected statement total, and STAGES the validated rows in an
// ingestion_jobs row. It returns the preview plus the staged JobID; the user
// reviews, then calls CommitJob — the extractor is never invoked twice
// (ADR-0019 §7). consentedAt records the user's consent to the (possibly cloud)
// egress and is non-nil whenever the extractor performed one.
func (s *TransactionService) ExtractAndStage(
	ctx context.Context,
	userID, accountID int64,
	doc ingestion.Document,
	extractor ingestion.Extractor,
	consentedAt *time.Time,
) (*ImportResult, error) {
	return s.ExtractAndStageWith(ctx, userID, accountID, doc, extractor, consentedAt, false)
}

// ExtractAndStageWith is ExtractAndStage with an explicit duplicate override.
// Unless allowDuplicate is set, a byte-identical document already committed
// into the account returns *DuplicateStatementError BEFORE any provider egress
// (#376); row-level external_id dedup remains the backstop either way.
func (s *TransactionService) ExtractAndStageWith(
	ctx context.Context,
	userID, accountID int64,
	doc ingestion.Document,
	extractor ingestion.Extractor,
	consentedAt *time.Time,
	allowDuplicate bool,
) (*ImportResult, error) {
	if s.jobRepo == nil {
		return nil, ErrImportStagingUnavailable
	}
	// Reject a foreign account before spending an extraction call.
	if _, err := s.fetchOwnedAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	hash := contentHash(doc.Data)
	if active, aerr := s.jobRepo.FindActiveByHash(ctx, userID, accountID, hash); aerr == nil && active != nil {
		// Same user/account/file already processing or awaiting preview: resume
		// that staged job instead of paying for another extraction.
		var old ingestion.Extraction
		if len(active.Extraction) > 0 && json.Unmarshal(active.Extraction, &old) == nil {
			scoped := *s
			scoped.documentHash = hash
			preview, err := scoped.ImportStatement(ctx, userID, accountID, &old, false)
			if err != nil {
				return nil, err
			}
			reconcile(preview, &old)
			id := active.ID
			preview.JobID = &id
			return preview, nil
		}
	}
	prior, err := s.findPrior(ctx, userID, accountID, hash)
	if err != nil {
		return nil, err
	}
	if prior != nil && !allowDuplicate {
		return nil, &DuplicateStatementError{Prior: *prior}
	}

	ext, err := extractor.Extract(ctx, doc)
	if err != nil {
		return nil, err
	}

	// Classify as a preview (commit=false → writes nothing). Reuses the exact
	// dedup/categorize/needs-review pipeline CSV import uses.
	scoped := *s
	scoped.documentHash = hash
	preview, err := scoped.ImportStatement(ctx, userID, accountID, ext, false)
	if err != nil {
		return nil, err
	}
	reconcile(preview, ext)
	preview.DuplicateOf = prior

	// Stage the validated extraction so commit applies it verbatim.
	staged, err := json.Marshal(ext)
	if err != nil {
		return nil, fmt.Errorf("stage extraction: %w", err)
	}
	providerName := extractor.Name()
	extractorKind := "ai"
	total := len(ext.Rows)
	job := &model.IngestionJob{
		UserID:        userID,
		Source:        ext.Source,
		Extractor:     &extractorKind,
		Provider:      &providerName,
		ConsentedAt:   consentedAt,
		AccountID:     &accountID,
		Status:        "extracted",
		DispatchState: "received",
		RowsTotal:     &total,
		Extraction:    staged,
		ContentHash:   &hash,
	}
	if ext.Statement != nil {
		job.StatementMeta, _ = json.Marshal(ext.Statement)
	}
	applyResultToJob(job, preview)
	job.RowsImported = nil // set at commit
	if doc.Filename != "" {
		fn := doc.Filename
		job.FileName = &fn
	}
	if err := s.jobRepo.Create(ctx, job); err != nil {
		return nil, fmt.Errorf("stage import job: %w", err)
	}
	preview.JobID = &job.ID
	return preview, nil
}

// CommitJob applies the rows staged by a prior ExtractAndStage. It re-validates
// and dedups exactly like any import, inserts the new rows, and marks the job
// completed. No second extractor call — deterministic and idempotent.
func (s *TransactionService) CommitJob(ctx context.Context, userID, jobID int64) (*ImportResult, error) {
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
	if jobBlocked(job) {
		return nil, ErrImportBlocked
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
		r, err := s.ImportStatement(ctx, userID, *job.AccountID, &ext, false)
		if err != nil {
			return nil, err
		}
		reconcile(r, &ext)
		r.JobID = &jobID
		return r, nil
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
		r, err := ts.importStatement(ctx, userID, *job.AccountID, &ext, true, &jobID)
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
	return res, nil
}

func jobBlocked(job *model.IngestionJob) bool {
	if job == nil {
		return false
	}
	var meta ingestion.StatementMetadata
	if len(job.StatementMeta) > 0 && json.Unmarshal(job.StatementMeta, &meta) == nil {
		return meta.HasBlockingIssue()
	}
	if len(job.Extraction) > 0 {
		var ext ingestion.Extraction
		if json.Unmarshal(job.Extraction, &ext) == nil && ext.Statement != nil {
			return ext.Statement.HasBlockingIssue()
		}
	}
	return false
}

// reconcile compares the signed sum of valid (importable) rows to any statement
// total the extractor detected, and records the result on the preview for the
// UI. With no detected total, Reconciled stays nil (not applicable) — we fall
// back to per-row confidence + mandatory review (ADR-0019 §3). A match (in
// magnitude, since totals' sign conventions vary) sets Reconciled true.
func reconcile(res *ImportResult, ext *ingestion.Extraction) {
	sum := decimal.Zero
	for _, r := range ext.Rows {
		if r.Valid() && !r.Report() && r.Symbol == "" {
			sum = sum.Add(r.Amount)
		}
	}
	res.RowSum = sum.String()
	res.DocTotals = ext.DocTotals
	if len(ext.DocTotals) == 0 {
		return // not applicable
	}
	absSum := sum.Abs()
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
