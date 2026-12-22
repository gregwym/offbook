package auth

import (
	"context"
	"errors"

	"github.com/gregwym/offbook/backend/internal/repository"
)

// MCPKeyService manages the one key that lets an AI client act as a user.
type MCPKeyService struct {
	keys   *repository.MCPKeyRepository
	secret string
}

func NewMCPKeyService(keys *repository.MCPKeyRepository, secret string) *MCPKeyService {
	return &MCPKeyService{keys: keys, secret: secret}
}

func (s *MCPKeyService) Active(ctx context.Context, userID int64) (bool, error) {
	return s.keys.Active(ctx, userID)
}

// Issue replaces the user's key and returns the new one, which is not stored.
func (s *MCPKeyService) Issue(ctx context.Context, userID int64) (string, error) {
	raw, err := NewToken()
	if err != nil {
		return "", err
	}
	key := "offbook_" + raw
	hash := HashToken(key, s.secret)
	return key, s.keys.Set(ctx, userID, &hash)
}

func (s *MCPKeyService) Revoke(ctx context.Context, userID int64) error {
	return s.keys.Set(ctx, userID, nil)
}

// Authenticate finds the user a key belongs to. Unknown and replaced keys
// report false.
func (s *MCPKeyService) Authenticate(ctx context.Context, key string) (int64, bool, error) {
	userID, err := s.keys.UserFor(ctx, HashToken(key, s.secret))
	if errors.Is(err, repository.ErrNotFound) {
		return 0, false, nil
	}
	return userID, err == nil, err
}
