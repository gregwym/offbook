package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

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

// ImportJobView is what the modal polls and resumes. Processing has no preview;
// extracted has the same deterministic preview shape as a synchronous import.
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
	Statement     *ingestion.StatementMetadata `json:"statement,omitempty"`
	CreatedAt     time.Time                    `json:"created_at"`
	UpdatedAt     time.Time                    `json:"updated_at"`
	DiscardedAt   *time.Time                   `json:"discarded_at,omitempty"`
	// Attention is set on a recent failure that the owner has neither
	// dismissed nor followed with another attempt at the same file.
	Attention bool `json:"attention,omitempty"`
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
	if includePreview && job.Status == "extracted" && job.AccountID != nil && len(job.Extraction) > 0 {
		var ext ingestion.Extraction
		if err := json.Unmarshal(job.Extraction, &ext); err != nil {
			return nil, err
		}
		scoped := *s
		if job.ContentHash != nil {
			scoped.documentHash = *job.ContentHash
		}
		preview, err := scoped.ImportStatement(ctx, userID, *job.AccountID, &ext, false)
		if err != nil {
			return nil, err
		}
		reconcile(preview, &ext)
		id := job.ID
		preview.JobID = &id
		v.Preview = preview
		if preview.Statement == nil {
			preview.Statement = v.Statement
		} else {
			v.Statement = preview.Statement
		}
	}
	return v, nil
}

// StartStatementExtraction validates ownership, target version and local
// duplicate state, then creates a processing job. No model request happens
// here; the caller runs the returned job with the frozen target.
func (s *TransactionService) StartStatementExtraction(
	ctx context.Context,
	userID, accountID, connectionID int64,
	doc ingestion.Document,
	consentedAt *time.Time,
	targetVersion string,
	allowDuplicate bool,
) (*ImportJobView, bool, error) {
	return s.startStatementExtraction(ctx, userID, accountID, connectionID, doc, consentedAt, targetVersion, allowDuplicate, "ai")
}

func (s *TransactionService) startStatementExtraction(
	ctx context.Context,
	userID, accountID, connectionID int64,
	doc ingestion.Document,
	consentedAt *time.Time,
	targetVersion string,
	allowDuplicate bool,
	extractorKind string,
) (*ImportJobView, bool, error) {
	if s.jobRepo == nil {
		return nil, false, ErrImportStagingUnavailable
	}
	if len(doc.Data) > MaxStatementUploadBytes {
		return nil, false, ErrImportFileTooLarge
	}
	if extractorKind == "ai" && consentedAt == nil {
		return nil, false, ErrImportConsentMissing
	}
	if _, err := s.fetchOwnedAccount(ctx, userID, accountID); err != nil {
		return nil, false, err
	}
	source, err := ingestion.StatementKind(doc)
	if err != nil {
		return nil, false, err
	}
	hash := contentHash(doc.Data)
	if active, err := s.jobRepo.FindActiveByHash(ctx, userID, accountID, hash); err == nil && active != nil {
		// Same user/account/file in progress or awaiting preview resumes the
		// existing job and never sends a second request, even if an older
		// import of the same bytes also exists.
		v, verr := s.jobView(ctx, userID, active, true)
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

	provider := ""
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
			v, verr := s.jobView(ctx, userID, active, true)
			return v, false, verr
		}
		return nil, false, fmt.Errorf("create extraction job: %w", err)
	}
	v, err := s.jobView(ctx, userID, job, false)
	return v, true, err
}

// localStatementExtractor stages rows read deterministically from a PDF; it
// never calls a model or another service.
type localStatementExtractor struct{ ext *ingestion.Extraction }

func (e localStatementExtractor) Extract(context.Context, ingestion.Document) (*ingestion.Extraction, error) {
	return e.ext, nil
}
func (localStatementExtractor) Handles(string) bool { return true }
func (localStatementExtractor) Name() string        { return "local" }

// StartLocalStatementExtraction reads a recognizable equity-plan Account
// Summary from the PDF's own text layer and stages its preview without any AI
// connection, consent or model call. ok is false when the file is another kind
// of document; the caller then runs the AI extraction path.
//
// When the file is such a statement but could not be read, the attempt is kept
// as a failed job that says at which step it stopped. Nothing is sent until
// the owner chooses that with readWithAI.
func (s *TransactionService) StartLocalStatementExtraction(
	ctx context.Context,
	userID, accountID int64,
	doc ingestion.Document,
	allowDuplicate, readWithAI bool,
) (*ImportJobView, bool, error) {
	if s.jobRepo == nil || s.accountRepo == nil {
		return nil, false, nil
	}
	if ingestion.MediaType(doc.MIME, doc.Filename) != "application/pdf" {
		return nil, false, nil
	}
	if _, err := s.fetchOwnedAccount(ctx, userID, accountID); err != nil {
		return nil, false, err
	}
	if doc.PDF == nil {
		if err := doc.Prepare(false); err != nil {
			return nil, false, nil
		}
	}
	ext, problem := ingestion.ReadEquityStatement(doc.PDF)
	if ext == nil {
		if problem == nil || readWithAI {
			return nil, false, nil
		}
		view, created, err := s.startStatementExtraction(ctx, userID, accountID, 0, doc, nil, "", allowDuplicate, "deterministic")
		if err != nil || !created {
			return view, err == nil, err
		}
		message := "Offbook could not read this equity plan statement on its own: " + problem.Reason() + ". Nothing was sent to AI and nothing was saved."
		if err := s.FailImportJob(ctx, userID, view.ID, problem.Code, message, "not_sent"); err != nil {
			return nil, false, err
		}
		view, err = s.GetImportJob(ctx, userID, view.ID)
		return view, err == nil, err
	}
	// A preview read earlier by the AI extractor is superseded by this local
	// reading of the same document; only an earlier local preview resumes.
	hash := contentHash(doc.Data)
	if active, aerr := s.jobRepo.FindActiveByHash(ctx, userID, accountID, hash); aerr == nil && active != nil {
		if active.Extractor == nil || *active.Extractor != "deterministic" {
			t := time.Now().UTC()
			code, msg := "superseded", "Superseded by the local reading of this statement. Nothing from this preview was saved."
			active.Status = "failed"
			active.ErrorCode, active.ErrorMessage = &code, &msg
			active.DiscardedAt, active.UpdatedAt = &t, t
			active.Extraction, active.StatementMeta = nil, nil
			if err := s.jobRepo.Update(ctx, active); err != nil {
				return nil, false, err
			}
		}
	} else if aerr != nil && !errors.Is(aerr, repository.ErrNotFound) {
		return nil, false, aerr
	}
	view, created, err := s.startStatementExtraction(ctx, userID, accountID, 0, doc, nil, "", allowDuplicate, "deterministic")
	if err != nil {
		return nil, false, err
	}
	if !created {
		return view, true, nil
	}
	if _, err := s.CompleteExtraction(ctx, userID, view.ID, doc, localStatementExtractor{ext: ext}); err != nil {
		return nil, false, err
	}
	job, err := s.GetImportJob(ctx, userID, view.ID)
	if err != nil {
		return nil, false, err
	}
	return job, true, nil
}

func (s *TransactionService) GetImportJob(ctx context.Context, userID, jobID int64) (*ImportJobView, error) {
	if s.jobRepo == nil {
		return nil, ErrImportStagingUnavailable
	}
	job, err := s.jobRepo.GetForUser(ctx, userID, jobID)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, ErrImportJobNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.jobView(ctx, userID, job, true)
}

func (s *TransactionService) ListActiveImportJobs(ctx context.Context, userID, accountID int64) ([]ImportJobView, error) {
	if s.jobRepo == nil {
		return nil, ErrImportStagingUnavailable
	}
	if _, err := s.fetchOwnedAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	jobs, err := s.jobRepo.ListActiveByAccount(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	out := make([]ImportJobView, 0, len(jobs))
	for i := range jobs {
		v, err := s.jobView(ctx, userID, &jobs[i], true)
		if err != nil {
			return nil, err
		}
		out = append(out, *v)
	}
	return out, nil
}

// failureAttention is how long an unanswered failure stays in view. It then
// remains in the import history only, like a preview that expired.
const failureAttention = DefaultAIStagingRetention

// ListFailedImports returns the attempts that ended without a preview, newest
// first. Previews that the owner discarded are not failures.
func (s *TransactionService) ListFailedImports(ctx context.Context, userID, accountID int64) ([]ImportJobView, error) {
	if s.jobRepo == nil {
		return nil, ErrImportStagingUnavailable
	}
	if _, err := s.fetchOwnedAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	jobs, err := s.jobRepo.ListFailedByAccount(ctx, userID, accountID, 20)
	if err != nil {
		return nil, err
	}
	out := make([]ImportJobView, 0, len(jobs))
	for i := range jobs {
		v, err := s.jobView(ctx, userID, &jobs[i].IngestionJob, false)
		if err != nil {
			return nil, err
		}
		v.Attention = v.DiscardedAt == nil && !jobs[i].Retried && time.Since(v.UpdatedAt) < failureAttention
		out = append(out, *v)
	}
	return out, nil
}

// RecordImportProgress stores how many pages of a running extraction were read.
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
	ext, err := extractor.Extract(ctx, doc)
	if err != nil {
		return nil, err
	}
	// From this point the recipient answered. Record it even if local staging
	// fails, because a retry must not call the provider again. A local reader
	// has no recipient to record.
	if extractor.Name() != "local" {
		job.DispatchState = "received"
	}
	account, err := s.fetchOwnedAccount(ctx, userID, *job.AccountID)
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
	scoped := *s
	if job.ContentHash != nil {
		scoped.documentHash = *job.ContentHash
	}
	preview, err := scoped.ImportStatement(ctx, userID, *job.AccountID, ext, false)
	if err != nil {
		return nil, err
	}
	reconcile(preview, ext)
	staged, err := json.Marshal(ext)
	if err != nil {
		return nil, err
	}
	metaJSON, _ := json.Marshal(ext.Statement)
	providerName := extractor.Name()
	now := time.Now().UTC()
	job.Provider = &providerName
	job.Status = "extracted"
	job.Extraction = staged
	job.StatementMeta = metaJSON
	job.ErrorCode, job.ErrorMessage = nil, nil
	job.UpdatedAt = now
	applyResultToJob(job, preview)
	job.RowsImported = nil
	if err := s.jobRepo.Update(ctx, job); err != nil {
		return nil, err
	}
	return job, nil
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
// touched and the job remains in history as failed with an explicit reason. On
// a failed job it only puts the notice away: the reason stays in the history.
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
