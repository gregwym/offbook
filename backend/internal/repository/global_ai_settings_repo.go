package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// GlobalAISettingsRepository stores the instance-wide AI connections and the
// use cases that point at them. Neither table has a user or household key.
type GlobalAISettingsRepository interface {
	ListConnections(ctx context.Context) ([]model.AIConnection, error)
	GetConnection(ctx context.Context, id int64) (*model.AIConnection, error)
	// SaveConnection inserts a connection without an ID and updates one with it.
	SaveConnection(ctx context.Context, c *model.AIConnection) error
	DeleteConnection(ctx context.Context, id int64) error
	ListUseCases(ctx context.Context) ([]model.AIUseCaseConfig, error)
	GetUseCase(ctx context.Context, key string) (*model.AIUseCaseConfig, error)
	SaveUseCase(ctx context.Context, cfg *model.AIUseCaseConfig) error
}

type globalAISettingsRepo struct{ db *gorm.DB }

func NewGlobalAISettingsRepository(db *gorm.DB) GlobalAISettingsRepository {
	return &globalAISettingsRepo{db: db}
}

func (r *globalAISettingsRepo) ListConnections(ctx context.Context) ([]model.AIConnection, error) {
	var rows []model.AIConnection
	err := r.db.WithContext(ctx).Order("id").Find(&rows).Error
	return rows, err
}

func (r *globalAISettingsRepo) GetConnection(ctx context.Context, id int64) (*model.AIConnection, error) {
	var c model.AIConnection
	if err := r.db.WithContext(ctx).First(&c, id).Error; err != nil {
		return nil, notFound(err)
	}
	return &c, nil
}

func (r *globalAISettingsRepo) SaveConnection(ctx context.Context, c *model.AIConnection) error {
	return r.db.WithContext(ctx).Save(c).Error
}

func (r *globalAISettingsRepo) DeleteConnection(ctx context.Context, id int64) error {
	res := r.db.WithContext(ctx).Delete(&model.AIConnection{}, id)
	if res.Error == nil && res.RowsAffected == 0 {
		return ErrNotFound
	}
	return res.Error
}

func (r *globalAISettingsRepo) ListUseCases(ctx context.Context) ([]model.AIUseCaseConfig, error) {
	var rows []model.AIUseCaseConfig
	err := r.db.WithContext(ctx).Order("key").Find(&rows).Error
	return rows, err
}

func (r *globalAISettingsRepo) GetUseCase(ctx context.Context, key string) (*model.AIUseCaseConfig, error) {
	var c model.AIUseCaseConfig
	if err := r.db.WithContext(ctx).First(&c, "key = ?", key).Error; err != nil {
		return nil, notFound(err)
	}
	return &c, nil
}

func (r *globalAISettingsRepo) SaveUseCase(ctx context.Context, cfg *model.AIUseCaseConfig) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{UpdateAll: true}).Create(cfg).Error
}

func notFound(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrNotFound
	}
	return err
}
