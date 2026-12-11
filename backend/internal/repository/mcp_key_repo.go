package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

type MCPReadGrant struct {
	KeyHash     string `json:"-"`
	UserID      int64
	HouseholdID *int64
}

type MCPKeyRepository struct{ db *gorm.DB }

func NewMCPKeyRepository(db *gorm.DB) *MCPKeyRepository {
	return &MCPKeyRepository{db: db}
}

func (r *MCPKeyRepository) Set(ctx context.Context, userID int64, hash *string, householdID *int64) error {
	result := r.db.WithContext(ctx).Model(&model.User{}).
		Where("id = ?", userID).
		UpdateColumns(map[string]any{"mcp_key_hash": hash, "mcp_household_id": householdID})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *MCPKeyRepository) ActiveFor(ctx context.Context, userID int64) (MCPReadGrant, error) {
	return r.find(ctx, "id = ?", userID)
}

func (r *MCPKeyRepository) Find(ctx context.Context, hash string) (MCPReadGrant, error) {
	return r.find(ctx, "mcp_key_hash = ?", hash)
}

func (r *MCPKeyRepository) find(ctx context.Context, condition string, arg any) (MCPReadGrant, error) {
	var grant MCPReadGrant
	err := r.db.WithContext(ctx).Model(&model.User{}).
		Select("id AS user_id, mcp_key_hash AS key_hash, mcp_household_id AS household_id").
		Where("mcp_key_hash IS NOT NULL").Where(condition, arg).
		Take(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ErrNotFound
	}
	return grant, err
}
