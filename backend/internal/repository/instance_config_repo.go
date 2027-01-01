package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

type InstanceConfigRepository interface {
	Get(ctx context.Context) (*model.InstanceConfig, error)
	Upsert(ctx context.Context, c *model.InstanceConfig) error
	// Update writes only the named columns, so that two administrators changing
	// different settings at once both keep theirs.
	Update(ctx context.Context, set map[string]any) error
	// ListPriceRefreshUserIDs returns everyone whose prices the background
	// refresh keeps up to date: all users, or nobody while it is off.
	ListPriceRefreshUserIDs(ctx context.Context) ([]int64, error)
}

type instanceConfigRepo struct{ db *gorm.DB }

func NewInstanceConfigRepository(db *gorm.DB) InstanceConfigRepository {
	return &instanceConfigRepo{db: db}
}

func (r *instanceConfigRepo) Get(ctx context.Context) (*model.InstanceConfig, error) {
	var c model.InstanceConfig
	if err := r.db.WithContext(ctx).First(&c, 1).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &c, nil
}

func (r *instanceConfigRepo) Upsert(ctx context.Context, c *model.InstanceConfig) error {
	c.ID = 1
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"signup_mode", "updated_at"}),
	}).Create(c).Error
}

func (r *instanceConfigRepo) Update(ctx context.Context, set map[string]any) error {
	return r.db.WithContext(ctx).Model(&model.InstanceConfig{ID: 1}).Updates(set).Error
}

func (r *instanceConfigRepo) ListPriceRefreshUserIDs(ctx context.Context) ([]int64, error) {
	var ids []int64
	err := r.db.WithContext(ctx).
		Model(&model.User{}).
		Where("EXISTS (SELECT 1 FROM instance_config WHERE auto_price_refresh)").
		Order("id").
		Pluck("id", &ids).Error
	return ids, err
}
