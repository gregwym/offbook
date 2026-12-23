package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// UserSettingsRepository is the data-access contract for user_settings.
// One row per user, written with the first change; until then Get returns
// ErrNotFound.
type UserSettingsRepository interface {
	Get(ctx context.Context, userID int64) (*model.UserSettings, error)
	Update(ctx context.Context, userID int64, set map[string]any) error
	// ListAutoRefreshUserIDs returns the ids of every user who opted in to
	// the scheduled price refresh (#338 Phase 3). Ordered by user_id so the
	// scheduler's pass order is deterministic.
	ListAutoRefreshUserIDs(ctx context.Context) ([]int64, error)
}

type userSettingsRepo struct {
	db *gorm.DB
}

func NewUserSettingsRepository(db *gorm.DB) UserSettingsRepository {
	return &userSettingsRepo{db: db}
}

func (r *userSettingsRepo) Get(ctx context.Context, userID int64) (*model.UserSettings, error) {
	var s model.UserSettings
	if err := r.db.WithContext(ctx).First(&s, "user_id = ?", userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &s, nil
}

func (r *userSettingsRepo) ListAutoRefreshUserIDs(ctx context.Context) ([]int64, error) {
	var ids []int64
	err := r.db.WithContext(ctx).
		Model(&model.UserSettings{}).
		Where("auto_price_refresh = TRUE").
		Order("user_id").
		Pluck("user_id", &ids).Error
	return ids, err
}

// Update writes only the named columns, so that two devices changing different
// preferences at once both keep theirs. A first change creates the row.
func (r *userSettingsRepo) Update(ctx context.Context, userID int64, set map[string]any) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.UserSettings{UserID: userID}).Error; err != nil {
			return err
		}
		return tx.Model(&model.UserSettings{UserID: userID}).Updates(set).Error
	})
}
