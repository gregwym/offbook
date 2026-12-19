package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// AICategorizationVerdictRepository is the data-access contract for the AI
// merchant→category verdict cache (ADR-0022 §6). All reads/writes are
// scoped by user_id.
type AICategorizationVerdictRepository interface {
	// Get returns the cached verdict for (userID, merchantKey), or
	// ErrNotFound on a cache miss.
	Get(ctx context.Context, userID int64, merchantKey string) (*model.AICategorizationVerdict, error)
	// Upsert writes a verdict, overwriting any existing row for the same
	// (user_id, merchant_key) — a merchant's category guess can improve
	// across calls (better model, more context), so the latest verdict wins.
	Upsert(ctx context.Context, v *model.AICategorizationVerdict) error
	// ListByUser returns every cached verdict for userID, newest first —
	// the source list for the frontend's "promote to rule" affordance.
	ListByUser(ctx context.Context, userID int64) ([]model.AICategorizationVerdict, error)
}

type aiCategorizationVerdictRepo struct {
	db *gorm.DB
}

func NewAICategorizationVerdictRepository(db *gorm.DB) AICategorizationVerdictRepository {
	return &aiCategorizationVerdictRepo{db: db}
}

func (r *aiCategorizationVerdictRepo) Get(ctx context.Context, userID int64, merchantKey string) (*model.AICategorizationVerdict, error) {
	var v model.AICategorizationVerdict
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND merchant_key = ?", userID, merchantKey).
		First(&v).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &v, nil
}

func (r *aiCategorizationVerdictRepo) Upsert(ctx context.Context, v *model.AICategorizationVerdict) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}, {Name: "merchant_key"}},
		DoUpdates: clause.AssignmentColumns([]string{"pattern", "category_id", "confidence", "provider", "updated_at"}),
	}).Create(v).Error
}

func (r *aiCategorizationVerdictRepo) ListByUser(ctx context.Context, userID int64) ([]model.AICategorizationVerdict, error) {
	var out []model.AICategorizationVerdict
	if err := r.db.WithContext(ctx).
		Where("pattern IS NULL").Preload("Category").
		Where("user_id = ?", userID).
		Order("updated_at DESC").
		Find(&out).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func PatternVerdicts(ctx context.Context, db *gorm.DB, uid int64) (map[string]model.AICategorizationVerdict, error) {
	var rows []model.AICategorizationVerdict
	err := db.WithContext(ctx).Where("user_id=? AND pattern IS NOT NULL", uid).Find(&rows).Error
	out := make(map[string]model.AICategorizationVerdict, len(rows))
	for _, v := range rows {
		out[v.MerchantKey] = v
	}
	if err != nil {
		return out, err
	}
	var roundRows []struct {
		JobID       int64
		MerchantKey string
		Pattern     *string
		CategoryID  sql.NullInt64
		Confidence  float64
		Provider    string
		UpdatedAt   time.Time
	}
	err = db.WithContext(ctx).Raw(`
		SELECT DISTINCT ON (v.merchant_key)
		       v.job_id, v.merchant_key, v.pattern, v.category_id,
		       v.confidence, v.provider, v.updated_at
		FROM classification_analysis_verdicts v
		JOIN classification_analysis_jobs j
		  ON j.id = v.job_id AND j.user_id = v.user_id
		WHERE v.user_id = ? AND j.state <> 'discarded'
		ORDER BY v.merchant_key, v.updated_at DESC, v.id DESC`, uid).Scan(&roundRows).Error
	if err != nil {
		return out, err
	}
	for _, row := range roundRows {
		candidate := model.AICategorizationVerdict{
			UserID: uid, MerchantKey: row.MerchantKey, Pattern: row.Pattern,
			Confidence: row.Confidence, Provider: row.Provider, UpdatedAt: row.UpdatedAt,
		}
		if row.CategoryID.Valid {
			candidate.CategoryID = row.CategoryID.Int64
		}
		if existing, ok := out[row.MerchantKey]; !ok || !row.UpdatedAt.Before(existing.UpdatedAt) {
			out[row.MerchantKey] = candidate
		}
	}
	return out, nil
}
