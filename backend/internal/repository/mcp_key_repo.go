package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
)

type MCPReadGrant struct {
	KeyHash     string `json:"-"`
	UserID      int64
	HouseholdID *int64
	Debug       bool
}

type MCPKeyRepository struct{ db *gorm.DB }

func NewMCPKeyRepository(db *gorm.DB) *MCPKeyRepository {
	return &MCPKeyRepository{db: db}
}

// eligibleHousehold selects the live household of the user in the outer query.
func (r *MCPKeyRepository) eligibleHousehold() *gorm.DB {
	return r.db.Model(&model.Household{}).Select("households.id").
		Joins("JOIN household_members m ON m.household_id = households.id").
		Where("m.user_id = users.id AND m.left_at IS NULL AND m.purged_at IS NULL")
}

func (r *MCPKeyRepository) Set(ctx context.Context, userID int64, hash *string, household bool) error {
	user := r.db.WithContext(ctx).Model(&model.User{}).Where("id = ?", userID)
	values := map[string]any{"mcp_key_hash": hash, "mcp_household_id": nil}
	if household {
		eligible := r.eligibleHousehold()
		user = user.Where("EXISTS (?)", eligible)
		values["mcp_household_id"] = gorm.Expr("(?)", eligible)
	}
	result := user.UpdateColumns(values)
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

func (r *MCPKeyRepository) SetDebug(ctx context.Context, userID int64, hash *string) error {
	result := r.db.WithContext(logging.WithPrivateLogs(ctx)).Model(&model.User{}).Where("id = ?", userID).
		UpdateColumn("mcp_debug_key_hash", hash)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *MCPKeyRepository) DebugFor(ctx context.Context, userID int64) (MCPReadGrant, error) {
	return r.findDebug(ctx, "id = ?", userID)
}

func (r *MCPKeyRepository) FindDebug(ctx context.Context, hash string) (MCPReadGrant, error) {
	return r.findDebug(ctx, "mcp_debug_key_hash = ?", hash)
}

func (r *MCPKeyRepository) findDebug(ctx context.Context, condition string, arg any) (MCPReadGrant, error) {
	var grant MCPReadGrant
	err := r.db.WithContext(logging.WithPrivateLogs(ctx)).Model(&model.User{}).Select("id AS user_id, mcp_debug_key_hash AS key_hash, TRUE AS debug").
		Where("mcp_debug_key_hash IS NOT NULL").Where(condition, arg).Take(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ErrNotFound
	}
	return grant, err
}

func (r *MCPKeyRepository) find(ctx context.Context, condition string, arg any) (MCPReadGrant, error) {
	var grant MCPReadGrant
	err := r.db.WithContext(ctx).Model(&model.User{}).
		Select("id AS user_id, mcp_key_hash AS key_hash, mcp_household_id AS household_id").
		Where("mcp_key_hash IS NOT NULL").Where(condition, arg).
		Where("mcp_household_id IS NULL OR mcp_household_id IN (?)", r.eligibleHousehold()).
		Take(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ErrNotFound
	}
	return grant, err
}
