package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// MCPKeyService manages the keys that let AI clients act as a user.
type MCPKeyService struct {
	keys   *repository.MCPKeyRepository
	secret string
}

func NewMCPKeyService(keys *repository.MCPKeyRepository, secret string) *MCPKeyService {
	return &MCPKeyService{keys: keys, secret: secret}
}

func (s *MCPKeyService) List(ctx context.Context, userID int64) ([]model.MCPKey, error) {
	return s.keys.List(ctx, userID)
}

// Create adds a key for the user. The returned secret is not stored.
func (s *MCPKeyService) Create(ctx context.Context, userID int64, name string) (string, model.MCPKey, error) {
	raw, err := NewToken()
	if err != nil {
		return "", model.MCPKey{}, err
	}
	secret := "offbook_" + raw
	key := model.MCPKey{UserID: userID, Name: strings.TrimSpace(name), KeyHash: HashToken(secret, s.secret)}
	if err := s.keys.Create(ctx, &key); err != nil {
		return "", model.MCPKey{}, err
	}
	return secret, key, nil
}

// Revoke removes one of the user's keys. It returns repository.ErrNotFound when
// the user has no key with this ID.
func (s *MCPKeyService) Revoke(ctx context.Context, userID, id int64) error {
	return s.keys.Delete(ctx, userID, id)
}

// Authenticate finds the user a key belongs to and records the key's use.
// Unknown and revoked keys report false.
func (s *MCPKeyService) Authenticate(ctx context.Context, key string) (int64, bool, error) {
	userID, err := s.keys.Use(ctx, HashToken(key, s.secret))
	if errors.Is(err, repository.ErrNotFound) {
		return 0, false, nil
	}
	return userID, err == nil, err
}
