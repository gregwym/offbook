package repository

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// GlobalAISettingsRepository is the storage boundary for the instance-wide AI
// connection and use-case tables. Neither table has a user or household key.
type GlobalAISettingsRepository interface {
	ListConnections(ctx context.Context) ([]model.AIConnection, error)
	GetConnection(ctx context.Context, id int64) (*model.AIConnection, error)
	CreateConnection(ctx context.Context, c *model.AIConnection) error
	UpdateConnection(ctx context.Context, id, expectedRevision int64, name string, token []byte, touched time.Time) (*model.AIConnection, bool, error)
	DeleteConnection(ctx context.Context, id int64) (bool, error)
	CountConnectionReferences(ctx context.Context, id int64) (int64, error)
	ListUseCases(ctx context.Context) ([]model.AIUseCaseConfig, error)
	GetUseCase(ctx context.Context, key string) (*model.AIUseCaseConfig, error)
	SaveUseCase(ctx context.Context, cfg *model.AIUseCaseConfig, expectedRevision int64) (*model.AIUseCaseConfig, bool, error)
	Configured(ctx context.Context) (bool, error)
	Transaction(ctx context.Context, fn func(GlobalAISettingsRepository) error) error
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
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

func (r *globalAISettingsRepo) CreateConnection(ctx context.Context, c *model.AIConnection) error {
	return r.db.WithContext(ctx).Create(c).Error
}

func (r *globalAISettingsRepo) UpdateConnection(ctx context.Context, id, expectedRevision int64, name string, token []byte, touched time.Time) (*model.AIConnection, bool, error) {
	var c model.AIConnection
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&c, id).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if c.Revision != expectedRevision {
			return nil
		}
		c.Name = name
		if token != nil {
			c.TokenEnc = token
		}
		c.Revision++
		c.UpdatedAt = touched
		return tx.Save(&c).Error
	})
	if err != nil {
		return nil, false, err
	}
	if c.Revision == expectedRevision {
		return nil, false, nil
	}
	return &c, true, nil
}

func (r *globalAISettingsRepo) DeleteConnection(ctx context.Context, id int64) (bool, error) {
	res := r.db.WithContext(ctx).Delete(&model.AIConnection{}, id)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

func (r *globalAISettingsRepo) CountConnectionReferences(ctx context.Context, id int64) (int64, error) {
	var n int64
	err := r.db.WithContext(ctx).Model(&model.AIUseCaseConfig{}).Where("connection_id = ?", id).Count(&n).Error
	return n, err
}

func (r *globalAISettingsRepo) ListUseCases(ctx context.Context) ([]model.AIUseCaseConfig, error) {
	var rows []model.AIUseCaseConfig
	err := r.db.WithContext(ctx).Order("key").Find(&rows).Error
	return rows, err
}

func (r *globalAISettingsRepo) GetUseCase(ctx context.Context, key string) (*model.AIUseCaseConfig, error) {
	var c model.AIUseCaseConfig
	if err := r.db.WithContext(ctx).First(&c, "key = ?", key).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

func (r *globalAISettingsRepo) SaveUseCase(ctx context.Context, cfg *model.AIUseCaseConfig, expectedRevision int64) (*model.AIUseCaseConfig, bool, error) {
	if expectedRevision == 0 {
		cfg.Revision = 1
		res := r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(cfg)
		if res.Error != nil {
			return nil, false, res.Error
		}
		return cfg, res.RowsAffected == 1, nil
	}
	res := r.db.WithContext(ctx).Model(&model.AIUseCaseConfig{}).
		Where("key = ? AND revision = ?", cfg.Key, expectedRevision).
		Updates(map[string]any{
			"connection_id":          cfg.ConnectionID,
			"model":                  cfg.Model,
			"effort":                 cfg.Effort,
			"active_since":           cfg.ActiveSince,
			"categorization_license": cfg.CategorizationLicense,
			"revision":               gorm.Expr("revision + 1"),
			"updated_at":             cfg.UpdatedAt,
		})
	if res.Error != nil {
		return nil, false, res.Error
	}
	if res.RowsAffected != 1 {
		return nil, false, nil
	}
	cfg.Revision = expectedRevision + 1
	return cfg, true, nil
}

func (r *globalAISettingsRepo) Configured(ctx context.Context) (bool, error) {
	var connections, bindings int64
	if err := r.db.WithContext(ctx).Model(&model.AIConnection{}).Count(&connections).Error; err != nil {
		return false, err
	}
	if err := r.db.WithContext(ctx).Model(&model.AIUseCaseConfig{}).Count(&bindings).Error; err != nil {
		return false, err
	}
	return connections > 0 || bindings > 0, nil
}

func (r *globalAISettingsRepo) Transaction(ctx context.Context, fn func(GlobalAISettingsRepository) error) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return fn(&globalAISettingsRepo{db: tx})
	})
}
