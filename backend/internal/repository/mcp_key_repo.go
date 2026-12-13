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
	Kind        model.MCPKeyKind `gorm:"-"`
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
	user := r.db.WithContext(logging.WithPrivateLogs(ctx)).Model(&model.User{}).Where("id = ?", userID)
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

func userKeyColumn(kind model.MCPKeyKind) string {
	switch kind {
	case model.MCPDebug:
		return "mcp_debug_key_hash"
	case model.MCPUnified:
		return "mcp_unified_key_hash"
	default:
		panic("expected a user-scoped MCP key")
	}
}

func (r *MCPKeyRepository) SetUserKey(ctx context.Context, kind model.MCPKeyKind, userID int64, hash *string) error {
	result := r.db.WithContext(logging.WithPrivateLogs(ctx)).Model(&model.User{}).Where("id = ?", userID).
		UpdateColumn(userKeyColumn(kind), hash)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}

func (r *MCPKeyRepository) UserKeyFor(ctx context.Context, kind model.MCPKeyKind, userID int64) (MCPReadGrant, error) {
	return r.userKey(ctx, kind, "id = ?", userID)
}

func (r *MCPKeyRepository) FindUserKey(ctx context.Context, kind model.MCPKeyKind, hash string) (MCPReadGrant, error) {
	return r.userKey(ctx, kind, userKeyColumn(kind)+" = ?", hash)
}

func (r *MCPKeyRepository) userKey(ctx context.Context, kind model.MCPKeyKind, condition string, arg any) (MCPReadGrant, error) {
	col := userKeyColumn(kind)
	grant := MCPReadGrant{Kind: kind}
	q := r.db.WithContext(logging.WithPrivateLogs(ctx)).Model(&model.User{}).
		Where(col+" IS NOT NULL").Where(condition, arg)
	fields := "id AS user_id, " + col + " AS key_hash"
	if kind == model.MCPUnified {
		q = q.Select(fields+", (?) AS household_id", r.eligibleHousehold())
	} else {
		q = q.Select(fields)
	}
	err := q.Take(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ErrNotFound
	}
	return grant, err
}

func (r *MCPKeyRepository) find(ctx context.Context, condition string, arg any) (MCPReadGrant, error) {
	var grant MCPReadGrant
	err := r.db.WithContext(logging.WithPrivateLogs(ctx)).Model(&model.User{}).
		Select("id AS user_id, mcp_key_hash AS key_hash, mcp_household_id AS household_id").
		Where("mcp_key_hash IS NOT NULL").Where(condition, arg).
		Where("mcp_household_id IS NULL OR mcp_household_id IN (?)", r.eligibleHousehold()).
		Take(&grant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = ErrNotFound
	}
	return grant, err
}
