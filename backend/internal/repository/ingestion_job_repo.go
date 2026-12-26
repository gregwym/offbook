package repository

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// IngestionJobRepository is the data-access contract for ingestion_jobs — the
// per-import audit trail and AI staging store (ADR-0019 §7). All reads are
// user-scoped: a job is only ever returned to the user that created it.
type IngestionJobRepository interface {
	Create(ctx context.Context, job *model.IngestionJob) error
	// GetForUser returns the job iff it belongs to userID, else ErrNotFound.
	GetForUser(ctx context.Context, userID, id int64) (*model.IngestionJob, error)
	// Update persists a full row (status, rows_imported, completed_at, …).
	Update(ctx context.Context, job *model.IngestionJob) error
	// TransitionStatus atomically moves the user's job from one status to
	// another and reports whether it did; false means the job was not in
	// status `from` (e.g. a concurrent commit already claimed it).
	TransitionStatus(ctx context.Context, userID, id int64, from, to string) (bool, error)
	// ListCompletedByAccount returns the user's completed imports into one
	// account, newest first, WITHOUT the staged extraction blob (history is a
	// read-only audit view; undone imports are included). Empty slice for a foreign/unknown account.
	ListCompletedByAccount(ctx context.Context, userID, accountID int64, limit int) ([]model.IngestionJob, error)
	// FindCompletedByHash returns the most recent completed import of a document
	// with this content hash into the account, or ErrNotFound.
	FindCompletedByHash(ctx context.Context, userID, accountID int64, hash string) (*model.IngestionJob, error)
	// FindActiveByHash returns an in-progress or awaiting-preview extraction for
	// the same user/account/file so duplicate requests resume it.
	FindActiveByHash(ctx context.Context, userID, accountID int64, hash string) (*model.IngestionJob, error)
	// ListActiveByAccount returns processing/extracted jobs separately from the
	// undoable completed history.
	ListActiveByAccount(ctx context.Context, userID, accountID int64) ([]model.IngestionJob, error)
	// ListFailedByAccount returns attempts that failed for a recorded reason,
	// newest first, and whether the same file was tried again later. Previews
	// that the user discarded or that a local reading replaced are left out.
	ListFailedByAccount(ctx context.Context, userID, accountID int64, limit int) ([]FailedImport, error)
	// SetProgress records how far a processing job is. It changes nothing on a
	// job that already ended.
	SetProgress(ctx context.Context, userID, id int64, meta json.RawMessage, now time.Time) error
	// MarkAnswered records that the recipient of a processing job answered, so
	// what follows is the check of its answer.
	MarkAnswered(ctx context.Context, userID, id int64, now time.Time) error
	// MarkProcessingInterrupted fails jobs left by an unclean process exit.
	MarkProcessingInterrupted(ctx context.Context, now time.Time) (int64, error)
	// BeginDispatch atomically claims the sending of the user's processing job.
	// It changes at most one row and only when the job is not discarded and has
	// never been dispatched.
	BeginDispatch(ctx context.Context, userID, id int64, provider string, now time.Time) (bool, error)
}

// FailedImport is a failed attempt. Retried is set when the same file was
// uploaded to the same account again after it.
type FailedImport struct {
	model.IngestionJob
	Retried bool
}

type ingestionJobRepo struct {
	db *gorm.DB
}

func NewIngestionJobRepository(db *gorm.DB) IngestionJobRepository {
	return &ingestionJobRepo{db: db}
}

func (r *ingestionJobRepo) Create(ctx context.Context, job *model.IngestionJob) error {
	return r.db.WithContext(ctx).Create(job).Error
}

func (r *ingestionJobRepo) GetForUser(ctx context.Context, userID, id int64) (*model.IngestionJob, error) {
	var j model.IngestionJob
	if err := r.db.WithContext(ctx).
		Where("user_id = ?", userID).
		First(&j, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &j, nil
}

func (r *ingestionJobRepo) Update(ctx context.Context, job *model.IngestionJob) error {
	return r.db.WithContext(ctx).Save(job).Error
}

func (r *ingestionJobRepo) TransitionStatus(ctx context.Context, userID, id int64, from, to string) (bool, error) {
	res := r.db.WithContext(ctx).Model(&model.IngestionJob{}).
		Where("id = ? AND user_id = ? AND status = ?", id, userID, from).
		Update("status", to)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

func (r *ingestionJobRepo) ListCompletedByAccount(ctx context.Context, userID, accountID int64, limit int) ([]model.IngestionJob, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	jobs := []model.IngestionJob{}
	err := r.db.WithContext(ctx).
		Omit("extraction").
		Where("user_id = ? AND account_id = ? AND status = ?", userID, accountID, "completed").
		Order("created_at DESC, id DESC").
		Limit(limit).
		Find(&jobs).Error
	return jobs, err
}

func (r *ingestionJobRepo) FindActiveByHash(ctx context.Context, userID, accountID int64, hash string) (*model.IngestionJob, error) {
	var j model.IngestionJob
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND account_id = ? AND content_hash = ? AND discarded_at IS NULL AND status IN ('processing', 'extracted')", userID, accountID, hash).
		Order("created_at DESC, id DESC").
		First(&j).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &j, nil
}

func (r *ingestionJobRepo) ListActiveByAccount(ctx context.Context, userID, accountID int64) ([]model.IngestionJob, error) {
	jobs := []model.IngestionJob{}
	err := r.db.WithContext(ctx).
		Omit("reconciliation").
		Where("user_id = ? AND account_id = ? AND discarded_at IS NULL AND status IN ('processing', 'extracted')", userID, accountID).
		Order("created_at DESC, id DESC").
		Find(&jobs).Error
	return jobs, err
}

func (r *ingestionJobRepo) ListFailedByAccount(ctx context.Context, userID, accountID int64, limit int) ([]FailedImport, error) {
	jobs := []FailedImport{}
	err := r.db.WithContext(ctx).Table("ingestion_jobs AS j").
		Select(`j.*, EXISTS (SELECT 1 FROM ingestion_jobs later
			WHERE later.user_id = j.user_id AND later.account_id = j.account_id
			  AND later.content_hash = j.content_hash AND later.id > j.id) AS retried`).
		Where("j.user_id = ? AND j.account_id = ? AND j.status = 'failed' AND j.error_code NOT IN ('discarded', 'superseded')", userID, accountID).
		Order("j.created_at DESC, j.id DESC").
		Limit(limit).
		Scan(&jobs).Error
	return jobs, err
}

func (r *ingestionJobRepo) SetProgress(ctx context.Context, userID, id int64, meta json.RawMessage, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.IngestionJob{}).
		Where("id = ? AND user_id = ? AND status = ?", id, userID, "processing").
		Updates(map[string]any{"statement_meta": meta, "updated_at": now}).Error
}

func (r *ingestionJobRepo) MarkAnswered(ctx context.Context, userID, id int64, now time.Time) error {
	return r.db.WithContext(ctx).Model(&model.IngestionJob{}).
		Where("id = ? AND user_id = ? AND status = ?", id, userID, "processing").
		Updates(map[string]any{"dispatch_state": "received", "updated_at": now}).Error
}

func (r *ingestionJobRepo) MarkProcessingInterrupted(ctx context.Context, now time.Time) (int64, error) {
	res := r.db.WithContext(ctx).Model(&model.IngestionJob{}).
		Where("status = ?", "processing").
		Updates(map[string]any{
			"status":        "failed",
			"error_code":    "interrupted",
			"error_message": "Offbook restarted before this reading finished. Nothing was posted to your ledger.",
			"updated_at":    now,
		})
	return res.RowsAffected, res.Error
}

func (r *ingestionJobRepo) BeginDispatch(ctx context.Context, userID, id int64, provider string, now time.Time) (bool, error) {
	updates := map[string]any{
		"dispatch_state": "may_have_sent",
		"updated_at":     now,
	}
	if provider != "" {
		updates["provider"] = provider
	}
	res := r.db.WithContext(ctx).Model(&model.IngestionJob{}).
		Where("id = ? AND user_id = ? AND status = ? AND discarded_at IS NULL AND dispatch_state = ?", id, userID, "processing", "not_sent").
		Updates(updates)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

func (r *ingestionJobRepo) FindCompletedByHash(ctx context.Context, userID, accountID int64, hash string) (*model.IngestionJob, error) {
	var j model.IngestionJob
	err := r.db.WithContext(ctx).
		Omit("extraction").
		Where("user_id = ? AND account_id = ? AND status = ? AND undone_at IS NULL AND content_hash = ?", userID, accountID, "completed", hash).
		Order("created_at DESC, id DESC").
		First(&j).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &j, nil
}
