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
	ErrImportAckRequired        = errors.New("confirm viewing the low-confidence or unverified rows before importing")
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
	return s.CommitJobWithChoices(ctx, userID, jobID, nil)
}

// CommitJobWithChoices is CommitJob plus optional request-only per-row
// category choices. The choices stay in this call, never in the job's stored
// Extraction, ImportReceipt or ImportReview.
func (s *TransactionService) CommitJobWithChoices(ctx context.Context, userID, jobID int64, choices map[string]int64) (*ImportResult, error) {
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
		r, err := s.importStatement(ctx, userID, *job.AccountID, &ext, false, nil, choices)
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
		if ext.Statement.HasBlockingIssue() {
			return ErrImportBlocked
		}
		// Recompute the preview under the ledger lock so the commit decision
		// (version, known problems and acknowledgements) is bound to the exact
		// preview the user saw, not to a stale UI flag.
		preview, err := ts.importStatement(ctx, userID, *job.AccountID, &ext, false, nil, choices)
		if err != nil {
			return err
		}
		reconcile(preview, &ext)
		if preview.ErrorCount > 0 || (ext.Statement != nil && preview.Reconciled != nil && !*preview.Reconciled) {
			return ErrImportBlocked
		}
		if s.review.Version == "" || preview.Version != s.review.Version {
			return ErrDifferenceChanged
		}
		if previewNeedsAck(&ext, preview) && !s.review.Reviewed {
			return ErrImportAckRequired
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

func decimalFrom(s string) (decimal.Decimal, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return decimal.Zero, false
	}
	d, err := decimal.NewFromString(strings.ReplaceAll(s, ",", ""))
	return d, err == nil
}

func previewNeedsAck(ext *ingestion.Extraction, preview *ImportResult) bool {
	if preview != nil && preview.ReviewCount > 0 {
		return true
	}
	if ext != nil && ext.Statement != nil {
		for _, issue := range ext.Statement.Issues {
			if issue.Severity != "blocking" {
				return true
			}
		}
	}
	return false
}

func structuredMovement(rows []ingestion.ParsedRow) (net, debits, credits decimal.Decimal, debitCount, creditCount int, included []ingestion.ParsedRow) {
	for _, r := range rows {
		if !r.Valid() || r.Report() || r.Symbol != "" {
			continue
		}
		included = append(included, r)
		net = net.Add(r.Amount)
		if r.Amount.IsNegative() {
			debits = debits.Add(r.Amount.Abs())
			debitCount++
		} else if r.Amount.IsPositive() {
			credits = credits.Add(r.Amount)
			creditCount++
		}
	}
	return
}

func statementLiability(accountType string) bool {
	switch strings.ToLower(strings.TrimSpace(accountType)) {
	case "credit_card", "loan":
		return true
	default:
		return false
	}
}

func statementBrokerage(accountType string, hasPositions bool) bool {
	if hasPositions {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(accountType)) {
	case "brokerage", "investment", "crypto":
		return true
	default:
		return false
	}
}

func structuredReconciled(ext *ingestion.Extraction, net, debits, credits decimal.Decimal, debitCount, creditCount int, included []ingestion.ParsedRow) *bool {
	st := ext.Statement
	if st == nil {
		return nil
	}
	evidence, matched := false, true
	liability := statementLiability(st.AccountType)
	brokerage := statementBrokerage(st.AccountType, len(ext.Positions) > 0)
	s := st.Summary
	if strings.TrimSpace(s.Net) != "" {
		evidence = true
		listed, ok := decimalFrom(s.Net)
		if !ok || !statementNetMatches(net, listed, liability) {
			matched = false
		}
	}
	if strings.TrimSpace(s.Opening) != "" && strings.TrimSpace(s.Closing) != "" {
		evidence = true
		opening, okO := decimalFrom(s.Opening)
		closing, okC := decimalFrom(s.Closing)
		if !okO || !okC || !statementOpeningClosingMatches(opening, net, closing, liability) {
			matched = false
		}
	}
	if strings.TrimSpace(s.Debits) != "" {
		evidence = true
		listed, ok := decimalFrom(s.Debits)
		if !ok || !listed.Abs().Equal(debits) {
			matched = false
		}
	}
	if strings.TrimSpace(s.Credits) != "" {
		evidence = true
		listed, ok := decimalFrom(s.Credits)
		if !ok || !listed.Abs().Equal(credits) {
			matched = false
		}
	}
	if s.DebitCount > 0 {
		evidence = true
		if s.DebitCount != debitCount {
			matched = false
		}
	}
	if s.CreditCount > 0 {
		evidence = true
		if s.CreditCount != creditCount {
			matched = false
		}
	}
	hasBalance := false
	for _, r := range included {
		if r.BalanceAfter != "" {
			hasBalance = true
			break
		}
	}
	if hasBalance {
		evidence = true
		var running *decimal.Decimal
		if op, ok := decimalFrom(s.Opening); ok {
			copy := op
			running = &copy
		}
		for _, r := range included {
			var expected *decimal.Decimal
			if running != nil {
				v := running.Add(r.Amount)
				expected = &v
			}
			if r.BalanceAfter != "" {
				after, ok := decimalFrom(r.BalanceAfter)
				if !ok {
					matched = false
					continue
				}
				if expected != nil && !expected.Equal(after) {
					matched = false
				}
				copy := after
				running = &copy
			} else if expected != nil {
				running = expected
			}
		}
	}
	if ext.ClosingBalance != nil && strings.TrimSpace(s.Closing) != "" && !brokerage {
		evidence = true
		closing, ok := decimalFrom(s.Closing)
		matches := ok && (ext.ClosingBalance.Equal(closing) || (liability && ext.ClosingBalance.Equal(closing.Neg())))
		if !matches {
			matched = false
		}
	}
	if !evidence {
		// No signed structural evidence: arbitrary model totals (doc_totals)
		// are not enough to claim a match.
		return nil
	}
	return &matched
}

func statementNetMatches(rowNet, listed decimal.Decimal, liability bool) bool {
	if rowNet.Equal(listed) {
		return true
	}
	return liability && rowNet.Neg().Equal(listed)
}

func statementOpeningClosingMatches(opening, rowNet, closing decimal.Decimal, liability bool) bool {
	if opening.Add(rowNet).Equal(closing) {
		return true
	}
	return liability && opening.Sub(rowNet).Equal(closing)
}

// reconcile compares the signed sum of valid (importable) rows to statement
// evidence and records the result on the preview for the UI. Structured AI
// statements use their signed opening/closing, breakdown, counts and running
// balances; arbitrary absolute totals never count as a match. Legacy
// non-structured imports (CSV and older jobs) keep the existing behaviour.
func reconcile(res *ImportResult, ext *ingestion.Extraction) {
	net, debits, credits, debitCount, creditCount, included := structuredMovement(ext.Rows)
	res.RowSum = net.String()
	res.DocTotals = ext.DocTotals
	if ext.Statement != nil {
		res.Reconciled = structuredReconciled(ext, net, debits, credits, debitCount, creditCount, included)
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
