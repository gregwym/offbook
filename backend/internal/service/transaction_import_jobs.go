package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/apierror"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

const MaxStatementUploadBytes = 16 << 20

var (
	ErrImportTargetChanged  = errors.New("the statement extraction target changed; review the new destination before sending")
	ErrImportFileTooLarge   = errors.New("the uploaded statement exceeds the 16 MiB whole-request limit")
	ErrImportNotConfigured  = errors.New("statement extraction is not configured")
	ErrImportConsentMissing = errors.New("explicit consent for the shown destination and document scope is required")
)

// ImportJobView is what the modal polls and resumes. Processing has no preview.
// Extracted has one, or else the columns that the owner has to choose first. A
// list says that a preview waits, without the preview.
type ImportJobView struct {
	ID            int64                        `json:"id"`
	AccountID     int64                        `json:"account_id,omitempty"`
	Status        string                       `json:"status"`
	Phase         string                       `json:"phase"`
	Source        string                       `json:"source"`
	FileName      string                       `json:"file_name,omitempty"`
	ErrorCode     string                       `json:"error_code,omitempty"`
	ErrorMessage  string                       `json:"error_message,omitempty"`
	DispatchState string                       `json:"dispatch_state"`
	RowsTotal     int                          `json:"rows_total"`
	ContentHash   string                       `json:"content_hash,omitempty"`
	Preview       *ImportResult                `json:"preview,omitempty"`
	Columns       *OpenColumns                 `json:"columns,omitempty"`
	Statement     *ingestion.StatementMetadata `json:"statement,omitempty"`
	// Summary is the list view of a pending job: its Ready/Needs a look state,
	// statement date and the few figures the statement list shows.
	Summary     *ImportSummary `json:"summary,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	UpdatedAt   time.Time      `json:"updated_at"`
	DiscardedAt *time.Time     `json:"discarded_at,omitempty"`
}

// OpenColumns is a CSV whose columns are not known yet. AIFailure says why AI
// could not help, if it was asked and gave no answer.
type OpenColumns struct {
	*ingestion.UnmappableError
	AskedAI   bool   `json:"asked_ai,omitempty"`
	AIFailure string `json:"ai_failure,omitempty"`
}

func jobErrorCode(j *model.IngestionJob) string {
	if j.ErrorCode != nil {
		return *j.ErrorCode
	}
	return ""
}

func jobPhase(j *model.IngestionJob) string {
	switch j.Status {
	case "processing":
		if j.DispatchState == "received" {
			return "checking"
		}
		return "extracting"
	case "extracted":
		return "preview"
	case "failed":
		return jobErrorCode(j)
	case "completed":
		return "completed"
	default:
		return j.Status
	}
}

func (s *TransactionService) jobView(ctx context.Context, userID int64, job *model.IngestionJob, includePreview bool) (*ImportJobView, error) {
	v := &ImportJobView{
		ID: job.ID, Status: job.Status, Phase: jobPhase(job), Source: job.Source,
		DispatchState: job.DispatchState, CreatedAt: job.CreatedAt, UpdatedAt: job.UpdatedAt,
		DiscardedAt: job.DiscardedAt,
	}
	if job.AccountID != nil {
		v.AccountID = *job.AccountID
	}
	if job.FileName != nil {
		v.FileName = *job.FileName
	}
	if job.ErrorMessage != nil {
		v.ErrorMessage = *job.ErrorMessage
	}
	v.ErrorCode = jobErrorCode(job)
	if job.RowsTotal != nil {
		v.RowsTotal = *job.RowsTotal
	}
	if job.ContentHash != nil {
		v.ContentHash = *job.ContentHash
	}
	if len(job.StatementMeta) > 0 {
		var meta ingestion.StatementMetadata
		if json.Unmarshal(job.StatementMeta, &meta) == nil {
			v.Statement = &meta
		}
	}
	switch job.Status {
	case "processing":
		v.Summary = &ImportSummary{State: ImportStateReading}
	case "failed":
		v.Summary = &ImportSummary{State: ImportStateFailed}
	}
	if job.Status == "extracted" && job.AccountID != nil && len(job.Extraction) > 0 {
		// A list only needs the summary, so one preview that cannot be worked
		// out stays in the list as Needs a look without taking the others down.
		// Opening that statement still reports the error.
		unavailable := func(err error) (*ImportJobView, error) {
			if includePreview {
				return nil, err
			}
			apierror.Log(fmt.Sprintf("import: preview of job %d", job.ID), err)
			v.Summary = &ImportSummary{State: ImportStateNeedsLook, Reason: apierror.InternalMessage}
			return v, nil
		}
		src, err := stagedCSV(job)
		if err != nil {
			return unavailable(err)
		}
		if src != nil && src.Open != nil {
			v.Phase = "columns"
			v.Columns = &OpenColumns{UnmappableError: src.Open, AskedAI: job.DispatchState != "not_sent", AIFailure: src.AIFailure}
			v.Summary = &ImportSummary{State: ImportStateNeedsLook, Reason: openColumnsReason(v.Columns)}
			return v, nil
		}
		opener := s
		if !includePreview {
			cp := *s
			cp.omitImportVersion, cp.summaryOnly = true, true
			opener = &cp
		}
		o, err := opener.open(ctx, job, nil)
		if err != nil {
			return unavailable(err)
		}
		preview := o.preview
		if preview.Statement == nil {
			preview.Statement = v.Statement
		} else {
			v.Statement = preview.Statement
		}
		account, err := s.shownAccount(ctx, userID, *job.AccountID)
		if err != nil {
			return unavailable(err)
		}
		v.Summary = summaryForPreview(preview, account, s.accountCurrency(ctx, account))
		if includePreview {
			v.Preview = preview
		}
	}
	return v, nil
}

// stagedCSV is the file of a job that waits with a CSV, or else nil.
func stagedCSV(job *model.IngestionJob) (*ingestion.CSVSource, error) {
	if job.Source != "csv" {
		return nil, nil
	}
	var staged struct {
		CSV *ingestion.CSVSource `json:"csv"`
	}
	err := json.Unmarshal(job.Extraction, &staged)
	return staged.CSV, err
}

// StartStatementExtraction validates ownership, target version and local
// duplicate state, then creates a processing job. No model request happens
// here; the caller runs the returned job with the frozen target. Only a CSV can be
// read without AI, and so without a consent.
func (s *TransactionService) StartStatementExtraction(
	ctx context.Context,
	userID, accountID, connectionID int64,
	doc ingestion.Document,
	consentedAt *time.Time,
	targetVersion string,
	allowDuplicate bool,
) (*ImportJobView, bool, error) {
	if s.jobRepo == nil {
		return nil, false, ErrImportStagingUnavailable
	}
	if len(doc.Data) > MaxStatementUploadBytes {
		return nil, false, ErrImportFileTooLarge
	}
	if _, err := s.shownAccount(ctx, userID, accountID); err != nil {
		return nil, false, err
	}
	source, err := ingestion.StatementKind(doc)
	if err != nil {
		return nil, false, err
	}
	if consentedAt == nil && source != "csv" {
		return nil, false, ErrImportConsentMissing
	}
	hash := contentHash(doc.Data)
	if active, err := s.jobRepo.FindActiveByHash(ctx, userID, accountID, hash); err == nil && active != nil {
		// Same user/account/file in progress or awaiting preview resumes the
		// existing job and never sends a second request, even if an older
		// import of the same bytes also exists.
		v, verr := s.withReads().jobView(ctx, userID, active, true)
		return v, false, verr
	} else if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return nil, false, err
	}
	prior, err := s.findPrior(ctx, userID, accountID, hash)
	if err != nil {
		return nil, false, err
	}
	if prior != nil && !allowDuplicate {
		return nil, false, &DuplicateStatementError{Prior: *prior}
	}

	extractorKind, provider := "ai", ""
	if source == "csv" {
		extractorKind = "deterministic" // AI only explains it
	}
	total := 0
	fn := doc.Filename
	job := &model.IngestionJob{
		UserID: userID, Source: source, Extractor: &extractorKind, Provider: &provider,
		ConsentedAt: consentedAt, AccountID: &accountID, FileName: &fn,
		Status: "processing", DispatchState: "not_sent", RowsTotal: &total,
		ContentHash: &hash, TargetConfigHash: &targetVersion,
	}
	if connectionID > 0 {
		cid := connectionID
		job.TargetConnection = &cid
	}
	if err := s.jobRepo.Create(ctx, job); err != nil {
		if active, findErr := s.jobRepo.FindActiveByHash(ctx, userID, accountID, hash); findErr == nil && active != nil {
			v, verr := s.withReads().jobView(ctx, userID, active, true)
			return v, false, verr
		}
		return nil, false, fmt.Errorf("create extraction job: %w", err)
	}
	v, err := s.jobView(ctx, userID, job, false)
	return v, true, err
}

// ReadCSVAgain takes the file of a waiting CSV back to be read once more. columns
// are what the owner chooses now; without them an earlier choice stays. The job holds nothing
// while the caller reads the returned document.
func (s *TransactionService) ReadCSVAgain(ctx context.Context, userID, jobID, connectionID int64, columns *ingestion.ColumnMapping, consentedAt *time.Time, targetVersion string) (*ImportJobView, ingestion.Document, error) {
	var doc ingestion.Document
	if s.jobRepo == nil {
		return nil, doc, ErrImportStagingUnavailable
	}
	job, err := s.shownJob(ctx, userID, jobID)
	if err != nil {
		return nil, doc, err
	}
	if job.DiscardedAt != nil {
		return nil, doc, ErrImportJobDiscarded
	}
	if job.Status != "extracted" {
		return nil, doc, ErrImportJobNotPending
	}
	src, err := stagedCSV(job)
	if err != nil {
		return nil, doc, err
	}
	if src == nil {
		return nil, doc, ErrImportJobNotPending
	}
	doc = ingestion.Document{MIME: "text/csv", Data: src.Data, ChosenAt: src.ChosenAt, CSVMapping: src.Chosen}
	if job.FileName != nil {
		doc.Filename = *job.FileName
	}
	if columns != nil {
		doc.CSVMapping = *columns
	}
	err = s.inTx(ctx, func(ts *TransactionService) error {
		ok, err := ts.jobRepo.TransitionStatus(ctx, userID, jobID, "extracted", "processing")
		if err != nil {
			return err
		}
		if !ok {
			return ErrImportJobNotPending
		}
		job.Status, job.Extraction, job.StatementMeta, job.UpdatedAt = "processing", nil, nil, time.Now().UTC()
		if consentedAt != nil {
			job.DispatchState, job.ConsentedAt, job.TargetConnection, job.TargetConfigHash = "not_sent", consentedAt, &connectionID, &targetVersion
		}
		return ts.jobRepo.Update(ctx, job)
	})
	if err != nil {
		return nil, doc, err
	}
	v, err := s.jobView(ctx, userID, job, false)
	return v, doc, err
}

func (s *TransactionService) GetImportJob(ctx context.Context, userID, jobID int64) (*ImportJobView, error) {
	if s.jobRepo == nil {
		return nil, ErrImportStagingUnavailable
	}
	svc := s.withReads()
	job, err := svc.shownJob(ctx, userID, jobID)
	if err != nil {
		return nil, err
	}
	v, err := svc.jobView(ctx, userID, job, true)
	if err != nil {
		return nil, err
	}
	svc.applyPendingCoverage(ctx, userID, job, v)
	return v, nil
}

// applyPendingCoverage marks missing-month differences that other waiting
// statements of the same account cover, in both the summary and the preview.
func (s *TransactionService) applyPendingCoverage(ctx context.Context, userID int64, job *model.IngestionJob, v *ImportJobView) {
	if job == nil || job.AccountID == nil || v == nil {
		return
	}
	if v.Summary == nil && (v.Preview == nil || v.Preview.Balance == nil) {
		return
	}
	jobs, err := s.jobRepo.ListActiveByAccount(ctx, userID, *job.AccountID)
	if err != nil {
		return
	}
	periods := pendingStatementPeriods(jobs)
	if v.Summary != nil {
		deferCoveredDifferences(v.Summary.Differences, periods)
	}
	if v.Preview != nil && v.Preview.Balance != nil {
		deferCoveredDifferences(v.Preview.Balance.Differences, periods)
	}
}

// shownJob is an import into an account the owner can see. The preview of a
// hidden one waits until it is shown again.
func (s *TransactionService) shownJob(ctx context.Context, userID, jobID int64) (*model.IngestionJob, error) {
	job, err := s.jobRepo.GetForUser(ctx, userID, jobID)
	if err == nil && job.AccountID != nil {
		if _, err = s.shownAccount(ctx, userID, *job.AccountID); errors.Is(err, ErrAccountNotFound) {
			err = repository.ErrNotFound
		}
	}
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrImportJobNotFound
	}
	return job, err
}

// ListActiveImportJobs returns what is being read and what waits for the owner,
// with each one's summary state. The previews themselves are left out: each
// summary is worked out against the whole ledger, and GetImportJob returns the
// preview that the owner opens. A statement whose preview cannot be worked out
// is still listed as Needs a look with the reason; the others are unaffected.
func (s *TransactionService) ListActiveImportJobs(ctx context.Context, userID, accountID int64) ([]ImportJobView, error) {
	if s.jobRepo == nil {
		return nil, ErrImportStagingUnavailable
	}
	svc := s.withReads()
	if _, err := svc.shownAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	jobs, err := svc.jobRepo.ListActiveByAccount(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	periods := pendingStatementPeriods(jobs)
	out := make([]ImportJobView, 0, len(jobs))
	for i := range jobs {
		v, err := svc.jobView(ctx, userID, &jobs[i], false)
		if err != nil {
			return nil, err
		}
		if v.Summary != nil {
			deferCoveredDifferences(v.Summary.Differences, periods)
		}
		out = append(out, *v)
	}
	return out, nil
}

// failureAttention is how long an unanswered failure stays in view.
const failureAttention = DefaultAIStagingRetention

// ListFailedImports returns the failed attempts that still need the owner,
// newest first: not dismissed, not followed by another attempt at the same
// file, and less than seven days old. The rows themselves stay in the database.
func (s *TransactionService) ListFailedImports(ctx context.Context, userID, accountID int64) ([]ImportJobView, error) {
	if s.jobRepo == nil {
		return nil, ErrImportStagingUnavailable
	}
	if _, err := s.shownAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	jobs, err := s.jobRepo.ListFailedByAccount(ctx, userID, accountID, time.Now().UTC().Add(-failureAttention), 20)
	if err != nil {
		return nil, err
	}
	out := make([]ImportJobView, 0, len(jobs))
	for i := range jobs {
		v, err := s.jobView(ctx, userID, &jobs[i], false)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, nil
}

// RecordImportProgress stores how many pages of a running extraction were read,
// or how many lines of a CSV.
func (s *TransactionService) RecordImportProgress(ctx context.Context, userID, jobID int64, done, total int) error {
	meta, err := json.Marshal(ingestion.StatementMetadata{PageCount: total, ProcessedPages: done})
	if err != nil {
		return err
	}
	return s.jobRepo.SetProgress(ctx, userID, jobID, meta, time.Now().UTC())
}

// BeginExtractionDispatch atomically claims the reading of this user's
// processing job. Only the caller whose update changed exactly one row
// may send; every other caller exits with no side effect. A crash or transport
// timeout after this remains "may_have_sent" and is never interpreted as a
// free retry.
func (s *TransactionService) BeginExtractionDispatch(ctx context.Context, userID, jobID int64, provider string) (*model.IngestionJob, error) {
	if s.jobRepo == nil {
		return nil, ErrImportStagingUnavailable
	}
	ok, err := s.jobRepo.BeginDispatch(ctx, userID, jobID, provider, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if !ok {
		if _, gerr := s.jobRepo.GetForUser(ctx, userID, jobID); gerr != nil {
			if errors.Is(gerr, repository.ErrNotFound) {
				return nil, ErrImportJobNotFound
			}
			return nil, gerr
		}
		return nil, ErrImportJobNotPending
	}
	job, err := s.jobRepo.GetForUser(ctx, userID, jobID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrImportJobNotFound
	}
	return job, err
}

// ImportJobTarget returns the persisted configuration version and connection
// captured when the user confirmed this extraction. ok is false when the job
// is no longer an undispatched processing job, so the caller must not send.
func (s *TransactionService) ImportJobTarget(ctx context.Context, userID, jobID int64) (version string, connectionID int64, ok bool, err error) {
	if s.jobRepo == nil {
		return "", 0, false, ErrImportStagingUnavailable
	}
	job, err := s.jobRepo.GetForUser(ctx, userID, jobID)
	if errors.Is(err, repository.ErrNotFound) {
		return "", 0, false, ErrImportJobNotFound
	}
	if err != nil {
		return "", 0, false, err
	}
	if job.Status != "processing" || job.DiscardedAt != nil || job.DispatchState != "not_sent" {
		return "", 0, false, nil
	}
	if job.TargetConfigHash != nil {
		version = *job.TargetConfigHash
	}
	if job.TargetConnection != nil {
		connectionID = *job.TargetConnection
	}
	return version, connectionID, true, nil
}

// CompleteExtraction runs the already-selected extractor and
// stages a deterministic preview on the existing job. Callers map provider
// failures with FailImportJob.
func (s *TransactionService) CompleteExtraction(ctx context.Context, userID, jobID int64, doc ingestion.Document, extractor ingestion.Extractor) (*model.IngestionJob, error) {
	job, err := s.jobRepo.GetForUser(ctx, userID, jobID)
	if err != nil {
		return nil, err
	}
	if job.Status != "processing" || job.DiscardedAt != nil || job.AccountID == nil {
		return nil, ErrImportJobNotPending
	}
	// The owner sees that the answer is being checked. The check goes on when
	// that cannot be stored.
	doc.Answered = func() {
		if err := s.jobRepo.MarkAnswered(ctx, userID, jobID, time.Now().UTC()); err != nil {
			log.Printf("import: store the check of job %d: %v", jobID, err)
		}
	}
	claim := doc.BeforeSend
	doc.BeforeSend = func(ctx context.Context) error {
		_, err := s.shownAccount(ctx, userID, *job.AccountID)
		if errors.Is(err, ErrAccountNotFound) {
			return ErrImportAccountHidden
		}
		if err == nil && claim != nil {
			err = claim(ctx)
		}
		return err
	}
	ext, err := extractor.Extract(ctx, doc)
	if err != nil {
		return nil, err
	}
	if ext.CSV != nil {
		return s.stageCSV(ctx, userID, jobID, ext.CSV)
	}
	job.DispatchState = "received"
	account, err := s.accountWithHidden(ctx, userID, *job.AccountID)
	if err != nil {
		return nil, err
	}
	if ext.Statement != nil {
		if account.LastFour != nil && *account.LastFour != "" && ext.Statement.AccountLastFour != "" && *account.LastFour != ext.Statement.AccountLastFour {
			ext.Statement.Issues = append(ext.Statement.Issues, ingestion.StatementIssue{
				Code:    "account_mismatch",
				Message: fmt.Sprintf("The statement ends in %s, but the selected account ends in %s.", ext.Statement.AccountLastFour, *account.LastFour),
			})
		}
		accountCurrency := account.Currency
		if accountCurrency == "" && s.assetRepo != nil {
			if quote, qerr := s.assetRepo.GetByID(ctx, account.PrimaryQuoteAssetID); qerr == nil && quote != nil {
				accountCurrency = quote.Symbol
			}
		}
		if accountCurrency != "" && ext.Statement.Currency != "" && !strings.EqualFold(accountCurrency, ext.Statement.Currency) {
			ext.Statement.Issues = append(ext.Statement.Issues, ingestion.StatementIssue{
				Code:    "currency_mismatch",
				Message: fmt.Sprintf("The statement is in %s, but the selected account uses %s.", ext.Statement.Currency, accountCurrency),
			})
		}
	}
	job.StatementMeta, _ = json.Marshal(ext.Statement)
	job.Provider = new(extractor.Name())
	return job, s.stage(ctx, job, ext)
}

// stageCSV keeps a CSV that was read. AI can have been asked about it or not, so
// the job already says what was sent.
func (s *TransactionService) stageCSV(ctx context.Context, userID, jobID int64, src *ingestion.CSVSource) (*model.IngestionJob, error) {
	job, err := s.jobRepo.GetForUser(ctx, userID, jobID)
	if err != nil {
		return nil, err
	}
	job.StatementMeta = nil // it only held the progress
	return job, s.stage(ctx, job, &ingestion.Extraction{Source: job.Source, CSV: src})
}

// stage stores what was read, for the owner to review.
func (s *TransactionService) stage(ctx context.Context, job *model.IngestionJob, ext *ingestion.Extraction) error {
	var err error
	if job.Extraction, err = json.Marshal(ext); err != nil {
		return err
	}
	if ext.CSV == nil || ext.CSV.Open == nil {
		o, err := s.open(ctx, job, nil)
		if err != nil {
			return err
		}
		applyResultToJob(job, o.preview)
		job.RowsImported = nil
	}
	job.Status = "extracted"
	job.ErrorCode, job.ErrorMessage = nil, nil
	job.UpdatedAt = time.Now().UTC()
	return s.jobRepo.Update(ctx, job)
}

// FailImportJob records a fixed, non-sensitive diagnosis. Until the dispatch
// marker is set, errors remain "not_sent"; ambiguous transport failures stay
// "may_have_sent".
func (s *TransactionService) FailImportJob(ctx context.Context, userID, jobID int64, code, message, dispatchState string) error {
	job, err := s.jobRepo.GetForUser(ctx, userID, jobID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if job.Status != "processing" {
		return nil
	}
	if dispatchState == "" {
		if job.DispatchState == "may_have_sent" {
			dispatchState = "may_have_sent"
		} else {
			dispatchState = "not_sent"
		}
	}
	job.Status = "failed"
	job.ErrorCode = &code
	job.ErrorMessage = &message
	job.DispatchState = dispatchState
	job.StatementMeta = nil // it only held the progress
	job.UpdatedAt = time.Now().UTC()
	return s.jobRepo.Update(ctx, job)
}

// DiscardImportJob discards the waiting preview; committed rows are never
// touched and the job remains as failed with an explicit reason. On a failed
// job it only puts the notice away: the reason stays on the row, which is then
// no longer listed.
func (s *TransactionService) DiscardImportJob(ctx context.Context, userID, jobID int64) (*ImportJobView, error) {
	job, err := s.jobRepo.GetForUser(ctx, userID, jobID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrImportJobNotFound
	}
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if job.Status == "failed" && job.DiscardedAt == nil {
		job.DiscardedAt = &now
		if err := s.jobRepo.Update(ctx, job); err != nil {
			return nil, err
		}
	}
	if job.Status != "extracted" {
		return s.jobView(ctx, userID, job, false)
	}
	code, msg := "discarded", "Preview discarded by the user. Nothing was posted to the ledger."
	job.Status = "failed"
	job.ErrorCode, job.ErrorMessage = &code, &msg
	job.DiscardedAt = &now
	job.Extraction = nil
	job.StatementMeta = nil
	job.UpdatedAt = now
	if err := s.jobRepo.Update(ctx, job); err != nil {
		return nil, err
	}
	return s.jobView(ctx, userID, job, false)
}

// RecoverInterruptedImports is called at boot. Leftover processing jobs from a
// previous process become failed/interrupted and are never automatically sent.
func RecoverInterruptedImports(ctx context.Context, jobRepo repository.IngestionJobRepository, now time.Time) (int64, error) {
	return jobRepo.MarkProcessingInterrupted(ctx, now)
}
