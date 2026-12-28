package repository

import (
	"context"
	"fmt"
	"slices"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// MCPKeyRepository stores each user's hashed MCP keys.
type MCPKeyRepository struct{ db *gorm.DB }

func NewMCPKeyRepository(db *gorm.DB) *MCPKeyRepository { return &MCPKeyRepository{db: db} }

// Create stores a key. One without a name gets a default that none of the
// user's other keys has.
func (r *MCPKeyRepository) Create(ctx context.Context, key *model.MCPKey) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if key.Name == "" {
			// Two keys created at once must not pick the same default.
			var id int64
			if err := tx.Model(&model.User{}).Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).
				Where("id = ?", key.UserID).Pluck("id", &id).Error; err != nil {
				return err
			}
			var names []string
			if err := tx.Model(&model.MCPKey{}).Where("user_id = ?", key.UserID).Pluck("name", &names).Error; err != nil {
				return err
			}
			for n := 1; key.Name == "" || slices.Contains(names, key.Name); n++ {
				key.Name = fmt.Sprintf("Assistant %d", n)
			}
		}
		return tx.Create(key).Error
	})
}

// List returns the user's keys, oldest first.
func (r *MCPKeyRepository) List(ctx context.Context, userID int64) ([]model.MCPKey, error) {
	keys := []model.MCPKey{}
	err := r.db.WithContext(ctx).Where("user_id = ?", userID).Order("id").Find(&keys).Error
	return keys, err
}

// Delete removes one of the user's keys. It returns ErrNotFound when the user
// has no key with this ID.
func (r *MCPKeyRepository) Delete(ctx context.Context, userID, id int64) error {
	result := r.db.WithContext(ctx).Where("id = ? AND user_id = ?", id, userID).Delete(&model.MCPKey{})
	if result.Error == nil && result.RowsAffected == 0 {
		return ErrNotFound
	}
	return result.Error
}

// Use records a use of the key with this digest and returns its user. It
// returns ErrNotFound when no key has it.
func (r *MCPKeyRepository) Use(ctx context.Context, hash string) (int64, error) {
	var ids []int64
	err := r.db.WithContext(ctx).
		Raw("UPDATE mcp_keys SET last_used_at = now() WHERE key_hash = ? RETURNING user_id", hash).
		Scan(&ids).Error
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, ErrNotFound
	}
	return ids[0], nil
}
