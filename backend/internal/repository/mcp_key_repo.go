package repository

import (
	"context"
	"fmt"
	"slices"
	"strings"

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

// IsAdmin reports whether the user is an administrator.
func (r *MCPKeyRepository) IsAdmin(ctx context.Context, userID int64) (bool, error) {
	return NewCategoryRepository(r.db).IsAdmin(ctx, userID)
}

// List returns the user's keys, oldest first.
func (r *MCPKeyRepository) List(ctx context.Context, userID int64) ([]model.MCPKey, error) {
	keys := []model.MCPKey{}
	err := r.db.WithContext(ctx).Where("user_id = ?", userID).Order("id").Find(&keys).Error
	return keys, err
}

// Find returns one of the user's keys. It returns ErrNotFound when the user has
// no key with this ID.
func (r *MCPKeyRepository) Find(ctx context.Context, userID, id int64) (model.MCPKey, error) {
	var key model.MCPKey
	err := r.db.WithContext(ctx).Where("id = ? AND user_id = ?", id, userID).First(&key).Error
	if err == gorm.ErrRecordNotFound {
		return model.MCPKey{}, ErrNotFound
	}
	return key, err
}

// UpdateScopes replaces the scopes of one of the user's keys. An empty list
// makes it full access. It returns ErrNotFound when the user has no key with
// this ID.
func (r *MCPKeyRepository) UpdateScopes(ctx context.Context, userID, id int64, scopes []string) error {
	var value any
	if len(scopes) > 0 {
		value = model.Scopes(scopes)
	}
	result := r.db.WithContext(ctx).Model(&model.MCPKey{}).
		Where("id = ? AND user_id = ?", id, userID).
		Update("scopes", value)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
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

// Use records a use of the key with this digest and returns its user and
// scopes. It returns ErrNotFound when no key has it.
func (r *MCPKeyRepository) Use(ctx context.Context, hash string) (int64, []string, error) {
	var rows []struct {
		UserID int64
		Scopes string
	}
	err := r.db.WithContext(ctx).
		Raw("UPDATE mcp_keys SET last_used_at = now() WHERE key_hash = ? RETURNING user_id, COALESCE(array_to_string(scopes, ','), '') AS scopes", hash).
		Scan(&rows).Error
	if err != nil {
		return 0, nil, err
	}
	if len(rows) == 0 {
		return 0, nil, ErrNotFound
	}
	var scopes []string
	if rows[0].Scopes != "" {
		scopes = strings.Split(rows[0].Scopes, ",")
	}
	return rows[0].UserID, scopes, nil
}
