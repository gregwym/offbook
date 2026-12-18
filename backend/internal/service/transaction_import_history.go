package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// PriorImport identifies an earlier committed import of byte-identical
// document content into the same account (#376 duplicate-statement guard).
type PriorImport struct {
	JobID      int64      `json:"job_id"`
	FileName   string     `json:"file_name,omitempty"`
	ImportedAt *time.Time `json:"imported_at,omitempty"`
}

// DuplicateStatementError is returned by the AI extract path, before any
// provider egress, when the same document was already committed. Row-level
// external_id dedup remains the backstop if the caller overrides it.
type DuplicateStatementError struct{ Prior PriorImport }

func (e *DuplicateStatementError) Error() string {
	return "this statement was already imported into this account"
}

// ImportHistoryEntry is one committed import in an account's history — an
// append-only read of ingestion_jobs (no staged rows, no PII).
type ImportHistoryEntry struct {
	PreviewAvailable bool            `json:"preview_available,omitempty"`
	Version          string          `json:"version,omitempty"`
	Changes          []OpeningChange `json:"changes,omitempty"`
	Preserved        int             `json:"preserved,omitempty"`
	JobID            int64           `json:"job_id"`
	Source           string          `json:"source"`
	Extractor        string          `json:"extractor,omitempty"`
	FileName         string          `json:"file_name,omitempty"`
	ImportedAt       time.Time       `json:"imported_at"`
	RowsTotal        int             `json:"rows_total"`
	RowsImported     int             `json:"rows_imported"`
	RowsDuplicate    int             `json:"rows_duplicate"`
	RowsError        int             `json:"rows_error"`
	RowSum           string          `json:"row_sum,omitempty"`
	DocTotals        []string        `json:"doc_totals,omitempty"`
	// Reconciled is nil when the document had no total to compare. When false,
	// Difference is the smallest magnitude gap to any detected total.
	Reconciled  *bool      `json:"reconciled"`
	Difference  string     `json:"difference,omitempty"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
	// UndoneAt is set once the import was undone; RowsUndone is how many rows
	// that removed. Legacy imports (no row linkage) have CanUndo false.
	UndoneAt   *time.Time `json:"undone_at,omitempty"`
	RowsUndone int        `json:"rows_undone,omitempty"`
	CanUndo    bool       `json:"can_undo"`
	// UndoBlockedBy is the newest still-standing import that recorded a
	// balance after this one; it must be undone first (#489, #522).
	UndoBlockedBy *int64 `json:"undo_blocked_by,omitempty"`
}

// contentHash is the hex SHA-256 of the uploaded document bytes.
func contentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// findPrior looks up an earlier committed import of the same bytes. Returns nil
// when there is none (or history is not wired).
func (s *TransactionService) findPrior(ctx context.Context, userID, accountID int64, hash string) (*PriorImport, error) {
	if s.jobRepo == nil || hash == "" {
		return nil, nil
	}
	j, err := s.jobRepo.FindCompletedByHash(ctx, userID, accountID, hash)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, nil
		}
		return nil, fmt.Errorf("duplicate-statement lookup: %w", err)
	}
	p := &PriorImport{JobID: j.ID, ImportedAt: j.CompletedAt}
	if p.ImportedAt == nil {
		t := j.CreatedAt
		p.ImportedAt = &t
	}
	if j.FileName != nil {
		p.FileName = *j.FileName
	}
	return p, nil
}

// ImportDocument is ImportStatement plus the #376 audit behaviour: it flags a
// byte-identical earlier import (DuplicateOf, non-blocking — row dedup still
// guarantees idempotence), surfaces statement-total reconciliation, and on
// commit records a completed ingestion_jobs row for the account's history.
func (s *TransactionService) ImportDocument(
	ctx context.Context,
	userID, accountID int64,
	doc ingestion.Document,
	ext *ingestion.Extraction,
	commit bool,
) (*ImportResult, error) {
	return s.ImportDocumentWithChoices(ctx, userID, accountID, doc, ext, commit, nil)
}

// ImportDocumentWithChoices applies optional request-only row category choices
// without putting them in ImportReview, the receipt or the staged extraction.
func (s *TransactionService) ImportDocumentWithChoices(
	ctx context.Context,
	userID, accountID int64,
	doc ingestion.Document,
	ext *ingestion.Extraction,
	commit bool,
	choices map[string]int64,
) (*ImportResult, error) {
	scoped := *s
	s = &scoped
	hash := contentHash(doc.Data)
	s.documentHash = hash
	prior, err := s.findPrior(ctx, userID, accountID, hash)
	if err != nil {
		return nil, err
	}
	if !commit || s.jobRepo == nil {
		res, err := s.importStatement(ctx, userID, accountID, ext, commit, nil, choices)
		if err != nil {
			return nil, err
		}
		reconcile(res, ext)
		res.DuplicateOf = prior
		return res, nil
	}

	if _, err := s.fetchOwnedAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	extractorKind := "deterministic"
	source := ext.Source
	if source == "" {
		source = "csv"
	}
	// The job exists before the rows so every row, adjustment and observation
	// is linked to it at insert time (#483); it only becomes "completed" once
	// the import succeeded. Job, rows, positions and the completion mark share
	// one DB transaction (#651), so a failed import leaves neither rows nor an
	// orphan job behind.
	job := &model.IngestionJob{
		UserID:      userID,
		Source:      source,
		Extractor:   &extractorKind,
		AccountID:   &accountID,
		Status:      "processing",
		ContentHash: &hash,
	}
	if doc.Filename != "" {
		fn := doc.Filename
		job.FileName = &fn
	}
	var res *ImportResult
	err = s.inTx(ctx, func(ts *TransactionService) error {
		if err := lockBook(ts.db, userID); err != nil {
			return err
		}
		if err := ts.jobRepo.Create(ctx, job); err != nil {
			return fmt.Errorf("record import job: %w", err)
		}
		r, err := ts.importStatement(ctx, userID, accountID, ext, true, &job.ID, choices)
		if err != nil {
			if ts.db == nil {
				// No transaction to roll back (unit wiring): keep the
				// audit trail honest instead.
				job.Status = "failed"
				_ = ts.jobRepo.Update(ctx, job)
			}
			return err
		}
		reconcile(r, ext)
		now := time.Now()
		job.Status, job.CompletedAt = "completed", &now
		applyResultToJob(job, r)
		if err := ts.jobRepo.Update(ctx, job); err != nil {
			return fmt.Errorf("record import job: %w", err)
		}
		res = r
		return nil
	})
	if err != nil {
		return nil, err
	}
	res.DuplicateOf = prior
	res.JobID = &job.ID
	if res.InsertedCount > 0 {
		NotifyClassificationWork()
	}
	return res, nil
}

// ErrImportNotUndoable is returned when the job is not a completed, not yet
// undone import owned by the caller.
var ErrImportNotUndoable = errors.New("this import cannot be undone")

// ErrImportNotLatest is returned when a newer, still-standing import exists
// for the account; it wraps ErrImportNotUndoable so handlers map it to 409.
var ErrImportNotLatest = fmt.Errorf("%w: undo the newer import into this account first", ErrImportNotUndoable)

// UndoImport retires this document and recomputes only its remaining effects.
func (s *TransactionService) UndoImport(ctx context.Context, userID, accountID, jobID int64) (*ImportHistoryEntry, error) {
	if s.jobRepo == nil {
		return nil, ErrImportStagingUnavailable
	}
	account, err := s.fetchOwnedAccount(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	job, err := s.jobRepo.GetForUser(ctx, userID, jobID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrImportJobNotFound
		}
		return nil, err
	}
	if job.AccountID == nil || *job.AccountID != accountID {
		return nil, ErrImportJobNotFound
	}
	if job.Status != "completed" || job.UndoneAt != nil {
		return nil, ErrImportNotUndoable
	}
	if s.db != nil && len(job.Reconciliation) > 0 {
		return s.withdraw(ctx, account, jobID)
	}
	if s.db != nil {
		return nil, ErrImportNotUndoable
	}
	jobs, err := s.jobRepo.ListCompletedByAccount(ctx, userID, accountID, 200)
	if err != nil {
		return nil, err
	}
	claims, err := s.balanceClaims(ctx, userID, jobs)
	if err != nil {
		return nil, err
	}
	if undoBlocker(jobs, claims, *job) != nil {
		return nil, ErrImportNotLatest
	}

	if s.review.Preview {
		return nil, ErrImportNotUndoable
	}
	n, err := s.repo.SoftDeleteByImportJob(ctx, userID, jobID)
	if err != nil {
		return nil, err
	}
	if s.db != nil {
		_ = repository.RemoveClassificationTransactions(ctx, s.db, userID, func() []int64 {
			var ids []int64
			_ = s.db.WithContext(ctx).Unscoped().Model(&model.Transaction{}).
				Where("user_id = ? AND import_job_id = ?", userID, jobID).Pluck("id", &ids).Error
			return ids
		}())
	}
	now, count := time.Now(), int(n)
	job.UndoneAt, job.RowsUndone = &now, &count
	if err := s.jobRepo.Update(ctx, job); err != nil {
		return nil, err
	}
	e := historyEntry(*job)
	return &e, nil
}

// applyResultToJob copies counts and reconciliation from an ImportResult onto
// the audit row.
func applyResultToJob(job *model.IngestionJob, res *ImportResult) {
	if res.Committed && res.receipt.Version != "" {
		job.Reconciliation, _ = json.Marshal(res.receipt)
	}
	total, imported, dup, errs := res.TotalRows, res.InsertedCount, res.DuplicateCount, res.ErrorCount
	job.RowsTotal, job.RowsImported, job.RowsDuplicate, job.RowsError = &total, &imported, &dup, &errs
	job.Reconciled = res.Reconciled
	if d, err := decimal.NewFromString(res.RowSum); err == nil {
		job.RowSum = &d
	}
	if len(res.DocTotals) > 0 {
		if b, err := json.Marshal(res.DocTotals); err == nil {
			job.DocTotals = b
		}
	}
}

// ListImportHistory returns the account's committed imports, newest first.
func (s *TransactionService) ListImportHistory(ctx context.Context, userID, accountID int64) ([]ImportHistoryEntry, error) {
	if s.jobRepo == nil {
		return nil, ErrImportStagingUnavailable
	}
	if _, err := s.fetchOwnedAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	jobs, err := s.jobRepo.ListCompletedByAccount(ctx, userID, accountID, 50)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(jobs))
	for _, j := range jobs {
		ids = append(ids, j.ID)
	}
	live, err := s.repo.CountLiveByImportJobs(ctx, userID, ids)
	if err != nil {
		return nil, err
	}
	claims, err := s.balanceClaims(ctx, userID, jobs)
	if err != nil {
		return nil, err
	}
	out := make([]ImportHistoryEntry, 0, len(jobs))
	for _, j := range jobs {
		e := historyEntry(j)
		// An import that only recorded a balance (every row a duplicate) is
		// still undoable: undo removes its observation.
		e.CanUndo = j.UndoneAt == nil && (live[j.ID] > 0 || claims[j.ID])
		if s.db != nil {
			e.CanUndo = j.UndoneAt == nil && len(j.Reconciliation) > 0
		}
		if e.CanUndo {
			if b := undoBlocker(jobs, claims, j); b != nil && live[j.ID] > 0 {
				e.CanUndo, e.UndoBlockedBy = false, &b.ID
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// balanceClaims reports which of the jobs recorded a balance observation.
// Nil db (unit wiring without observations) means none did.
func (s *TransactionService) balanceClaims(ctx context.Context, userID int64, jobs []model.IngestionJob) (map[int64]bool, error) {
	claims := map[int64]bool{}
	if s.db == nil || len(jobs) == 0 {
		return claims, nil
	}
	ids := make([]int64, 0, len(jobs))
	for _, j := range jobs {
		ids = append(ids, j.ID)
	}
	var claimed []int64
	if err := s.db.WithContext(ctx).Model(&model.AccountBalanceObservation{}).
		Where("user_id = ? AND import_job_id IN ?", userID, ids).
		Distinct().Pluck("import_job_id", &claimed).Error; err != nil {
		return nil, fmt.Errorf("check import balance claims: %w", err)
	}
	for _, id := range claimed {
		claims[id] = true
	}
	return claims, nil
}

// undoBlocker is the newest-first rule (#489): undoing an older statement
// while a newer one that recorded a closing balance still stands would leave
// that observation contradicting the ledger. It returns the newest such
// standing import, or nil. Imports without a balance claim (plain CSV rows)
// are independent and never block. jobs must be ordered newest first.
func undoBlocker(jobs []model.IngestionJob, claims map[int64]bool, job model.IngestionJob) *model.IngestionJob {
	for i := range jobs {
		j := &jobs[i]
		newer := j.CreatedAt.After(job.CreatedAt) || (j.CreatedAt.Equal(job.CreatedAt) && j.ID > job.ID)
		if j.ID != job.ID && j.UndoneAt == nil && newer && claims[j.ID] {
			return j
		}
	}
	return nil
}

func historyEntry(j model.IngestionJob) ImportHistoryEntry {
	e := ImportHistoryEntry{
		JobID: j.ID, Source: j.Source, ImportedAt: j.CreatedAt,
		Reconciled: j.Reconciled, CompletedAt: j.CompletedAt,
		UndoneAt: j.UndoneAt, PreviewAvailable: len(j.Reconciliation) > 0,
	}
	if j.RowsUndone != nil {
		e.RowsUndone = *j.RowsUndone
	}
	if j.CompletedAt != nil {
		e.ImportedAt = *j.CompletedAt
	}
	if j.Extractor != nil {
		e.Extractor = *j.Extractor
	}
	if j.FileName != nil {
		e.FileName = *j.FileName
	}
	if j.RowsTotal != nil {
		e.RowsTotal = *j.RowsTotal
	}
	if j.RowsImported != nil {
		e.RowsImported = *j.RowsImported
	}
	if j.RowsDuplicate != nil {
		e.RowsDuplicate = *j.RowsDuplicate
	}
	if j.RowsError != nil {
		e.RowsError = *j.RowsError
	}
	if j.RowSum != nil {
		e.RowSum = j.RowSum.String()
	}
	if len(j.DocTotals) > 0 {
		_ = json.Unmarshal(j.DocTotals, &e.DocTotals)
	}
	if j.Reconciled != nil && !*j.Reconciled && j.RowSum != nil {
		e.Difference = totalsDifference(j.RowSum.Abs(), e.DocTotals)
	}
	return e
}

// totalsDifference is the smallest |sum| gap to any parsable detected total
// (sign conventions vary, so magnitudes are compared, as reconcile does).
func totalsDifference(absSum decimal.Decimal, totals []string) string {
	var best *decimal.Decimal
	for _, t := range totals {
		dt, err := decimal.NewFromString(strings.TrimSpace(t))
		if err != nil {
			continue
		}
		d := dt.Abs().Sub(absSum).Abs()
		if best == nil || d.LessThan(*best) {
			best = &d
		}
	}
	if best == nil {
		return ""
	}
	return best.String()
}
