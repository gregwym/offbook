package repository

import (
	"context"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
)

// MCPKeyRepository stores one hashed MCP key per user.
type MCPKeyRepository struct{ db *gorm.DB }

func NewMCPKeyRepository(db *gorm.DB) *MCPKeyRepository { return &MCPKeyRepository{db: db} }

func (r *MCPKeyRepository) users(ctx context.Context) *gorm.DB {
	return r.db.WithContext(logging.WithPrivateLogs(ctx)).Model(&model.User{})
}

// Set replaces the user's key; nil removes it.
func (r *MCPKeyRepository) Set(ctx context.Context, userID int64, hash *string) error {
	result := r.users(ctx).Where("id = ?", userID).UpdateColumn("mcp_key_hash", hash)
	if result.Error == nil && result.RowsAffected == 0 {
		return ErrNotFound
	}
	return result.Error
}

func (r *MCPKeyRepository) Active(ctx context.Context, userID int64) (bool, error) {
	var n int64
	err := r.users(ctx).Where("id = ? AND mcp_key_hash IS NOT NULL", userID).Count(&n).Error
	return n > 0, err
}

// UserFor returns ErrNotFound when no user has this key.
func (r *MCPKeyRepository) UserFor(ctx context.Context, hash string) (int64, error) {
	var ids []int64
	if err := r.users(ctx).Where("mcp_key_hash = ?", hash).Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, ErrNotFound
	}
	return ids[0], nil
}
