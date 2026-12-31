package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// AI-import domain errors (ADR-0019 §7). Handlers map each to an HTTP code.
var (
	ErrImportStagingUnavailable = errors.New("ai import staging not configured")
	ErrImportJobNotFound        = errors.New("import job not found")
	ErrImportJobNotPending      = errors.New("import job is not awaiting commit")
	ErrImportJobDiscarded       = errors.New("this preview was discarded")
	ErrImportAccountHidden      = errors.New("the account was hidden while its file was read")
)

// opened is a staged import as this request reviews it: the service that saves
// it, what the file says and what importing that would do.
type opened struct {
	svc     *TransactionService
	ext     *ingestion.Extraction
	preview *ImportResult
}

// open reads what a job has staged. choices are this request's per-row
// categories; they are never stored with the job.
func (s *TransactionService) open(ctx context.Context, job *model.IngestionJob, choices map[string]int64) (*opened, error) {
	scoped := *s
	if job.ContentHash != nil {
		scoped.documentHash = *job.ContentHash
	}
	var ext ingestion.Extraction
	if err := json.Unmarshal(job.Extraction, &ext); err != nil {
		return nil, fmt.Errorf("rehydrate staged extraction: %w", err)
	}
	o := &opened{svc: &scoped, ext: &ext}
	var err error
	if ext.CSV != nil {
		o, err = scoped.openCSV(ctx, job.UserID, *job.AccountID, ext.CSV, choices)
	} else {
		o.preview, err = scoped.importStatement(ctx, job.UserID, *job.AccountID, &ext, false, nil, choices)
	}
	if err != nil {
		return nil, err
	}
	if scoped.summaryOnly {
		reconcileSummary(o.preview, o.ext)
	} else {
		reconcile(o.preview, o.ext)
	}
	o.preview.JobID = &job.ID
	return o, nil
}

// PreviewCSV shows what importing a CSV would do, and what its lines say.
func (s *TransactionService) PreviewCSV(ctx context.Context, userID, accountID int64, src *ingestion.CSVSource) (*ImportResult, *ingestion.Extraction, error) {
	scoped := *s.withReads()
	scoped.documentHash = contentHash(src.Data)
	o, err := scoped.openCSV(ctx, userID, accountID, src, nil)
	if err != nil {
		return nil, nil, err
	}
	return o.preview, o.ext, nil
}

// openCSV reads the original values again with what AI and the owner say about
// them. The owner's word goes first.
func (s *TransactionService) openCSV(ctx context.Context, userID, accountID int64, src *ingestion.CSVSource, choices map[string]int64) (*opened, error) {
	if src.Open != nil {
		return nil, ErrImportJobNotPending
	}
	review := s.review
	mapping := src.Mapping
	if mapping.HasColumns() {
		mapping.FlipSign = mapping.FlipSign != review.FlipSigns
	}
	owners := review.Activities
	review.Activities = maps.Clone(src.Activities)
	for line, activity := range owners {
		review.Activities = with(review.Activities, line, activity)
	}
	ext, err := ingestion.CSVExtractor{}.Extract(ctx, ingestion.Document{Data: src.Data, ChosenAt: src.ChosenAt, CSVMapping: mapping, CSVActivities: review.Activities})
	if err != nil {
		return nil, err
	}
	res, review, err := s.Reviewing(review).previewSymbols(ctx, userID, accountID, ext, choices, src.Kinds, src.Same)
	if err != nil {
		return nil, err
	}
	for i, row := range res.Rows {
		_, chosen := owners[row.Line]
		_, read := src.Activities[row.Line]
		res.Rows[i].ActivityFromAI = read && !chosen && row.Status != ImportError && row.Status != ImportReport
	}
	res.AIFailed, res.AIFailure = src.AIFailed, src.AIFailure
	return &opened{svc: s.Reviewing(review), ext: ext, preview: res}, nil
}

// CommitJob applies the rows staged by an extraction. It re-validates and
// dedups, inserts the new rows, and marks the job completed without a second
// extractor call.
func (s *TransactionService) CommitJob(ctx context.Context, userID, jobID int64, choices map[string]int64) (*ImportResult, error) {
	if s.jobRepo == nil {
		return nil, ErrImportStagingUnavailable
	}
	svc := s.withReads()
	job, err := svc.shownJob(ctx, userID, jobID)
	if err != nil {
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
	// The commit applies exactly the preview the owner saw.
	if !s.review.Preview && s.review.Version == "" {
		return nil, ErrDifferenceChanged
	}
	if s.review.Preview {
		o, err := svc.open(ctx, job, choices)
		if err != nil {
			return nil, err
		}
		return o.preview, nil
	}
	// A save recomputes inside its transaction only. The staged extraction is
	// read once here; the ledger is read inside the transaction, after the
	// lock, so the save the owner confirmed is checked against what is there
	// now.
	var staged ingestion.Extraction
	if err := json.Unmarshal(job.Extraction, &staged); err != nil {
		return nil, fmt.Errorf("rehydrate staged extraction: %w", err)
	}

	// The claim, every ledger/position/observation write and the job's
	// "completed" mark share one DB transaction (#651): a commit that fails at
	// any step — or a process that dies mid-commit — leaves no rows behind and
	// the job still "extracted", so the same preview can be committed again.
	//
	// Claiming first (#649) makes a concurrent commit of the same job block on
	// the row lock and then see it no longer "extracted", so it is refused
	// instead of re-running the import and overwriting the audit row.
	var res *ImportResult
	claimed := false
	err = svc.inTx(ctx, func(ts *TransactionService) error {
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

		scoped := *ts
		if job.ContentHash != nil {
			scoped.documentHash = *job.ContentHash
		}
		current := &scoped
		ext := &staged
		if staged.CSV != nil {
			o, err := current.openCSV(ctx, userID, *job.AccountID, staged.CSV, choices)
			if err != nil {
				return err
			}
			current = o.svc
			ext = o.ext
		}
		r, err := current.importStatement(ctx, userID, *job.AccountID, ext, true, &jobID, choices)
		if err != nil {
			return err
		}
		// Carry statement-total reconciliation onto the commit result and the
		// audit row; importStatement alone doesn't compute it.
		reconcile(r, ext)

		now := time.Now()
		job.Status = "completed"
		if job.Source == "csv" {
			job.Extraction = nil // the file is needed no longer
		}
		applyResultToJob(job, r)
		job.CompletedAt = &now
		if err := current.jobRepo.Update(ctx, job); err != nil {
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
// balances; arbitrary absolute totals never count as a match. A CSV has only
// absolute totals.
func reconcile(res *ImportResult, ext *ingestion.Extraction) {
	if res.prepared != nil {
		ext = res.prepared
	}
	net := ingestion.CashMovement(ext.Rows).Net
	res.RowSum = net.String()
	res.DocTotals = ext.DocTotals
	if ext.Statement != nil {
		res.TotalsProveRows = ingestion.RowsAddUp(ext)
		res.Checks = ingestion.CheckAssets(ext)
		unknown := slices.ContainsFunc(res.Checks, func(c ingestion.AssetCheck) bool { return c.State == ingestion.AssetUnchecked && c.Rows > 0 })
		// Rows without a basis to check them never count as a match.
		if checked, differences := ingestion.CheckTotals(ext); checked && (len(differences) > 0 || !unknown) {
			res.Reconciled = new(len(differences) == 0)
		}
		reconcileLoan(res, ext)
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
	res.TotalsProveRows = matched
	if !matched {
		res.ReconcileDifference = totalsDifference(absSum, ext.DocTotals)
	}
}

// reconcileSummary sets what a waiting-file summary and its Ready state read,
// without working out row totals the list does not show.
func reconcileSummary(res *ImportResult, ext *ingestion.Extraction) {
	if res.prepared != nil {
		ext = res.prepared
	}
	if ext.Statement == nil {
		reconcile(res, ext)
		return
	}
	res.TotalsProveRows = ingestion.RowsAddUp(ext)
	res.Checks = ingestion.CheckAssets(ext)
	unknown := slices.ContainsFunc(res.Checks, func(c ingestion.AssetCheck) bool { return c.State == ingestion.AssetUnchecked && c.Rows > 0 })
	if checked, differences := ingestion.CheckTotals(ext); checked && (len(differences) > 0 || !unknown) {
		res.Reconciled = new(len(differences) == 0)
	}
	reconcileLoan(res, ext)
}

// reconcileLoan keeps a payment whose principal was not printed from showing a
// match. The printed principal, period totals and balance change are checked in
// ingestion.CheckTotals and ingestion.RowsAddUp (#1258).
func reconcileLoan(res *ImportResult, ext *ingestion.Extraction) {
	loan := ext.Loan
	if loan == nil {
		return
	}
	blocking := func(issue ingestion.StatementIssue) bool {
		switch issue.Code {
		case "loan_payment_mismatch", "loan_principal_mismatch", "loan_payment_missing_principal":
			return true
		}
		return false
	}
	if res.Reconciled != nil && *res.Reconciled && ext.Statement != nil && slices.ContainsFunc(ext.Statement.Issues, blocking) {
		res.Reconciled = new(false)
		res.TotalsProveRows = false
	}
	if loan.PaidInPeriod != nil && loan.PaidInPeriod.Principal != nil {
		return
	}
	missing := slices.ContainsFunc(loan.Payments, func(p ingestion.LoanPayment) bool { return p.Principal == nil })
	if missing && res.Reconciled != nil && *res.Reconciled {
		res.Reconciled = new(false)
		res.TotalsProveRows = false
	}
}
