package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/gregwym/offbook/backend/internal/mcpscope"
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

// ErrDebugAdmin refuses a Debug key to someone who is not an administrator.
var ErrDebugAdmin = errors.New("only an administrator can give a key Debug access")

// access turns a requested access into stored scopes. Every request must say
// whether the key is full access or not; an empty or unknown scope is refused.
func (s *MCPKeyService) access(ctx context.Context, userID int64, fullAccess *bool, scopes []string) (model.Scopes, error) {
	switch {
	case fullAccess == nil && scopes == nil:
		return nil, fmt.Errorf("%w: say full_access or scopes", mcpscope.ErrInvalid)
	case fullAccess != nil && *fullAccess:
		if len(scopes) > 0 {
			return nil, fmt.Errorf("%w: full_access takes no scopes", mcpscope.ErrInvalid)
		}
		return nil, nil
	case len(scopes) == 0:
		return nil, fmt.Errorf("%w: a limited key needs at least one scope", mcpscope.ErrInvalid)
	}
	normalized, err := mcpscope.Normalize(scopes)
	if err != nil {
		return nil, err
	}
	if mcpscope.New(normalized).Debug() {
		admin, err := s.keys.IsAdmin(ctx, userID)
		if err != nil {
			return nil, err
		}
		if !admin {
			return nil, ErrDebugAdmin
		}
	}
	return model.Scopes(normalized), nil
}

// Create adds a key for the user. The returned secret is not stored.
func (s *MCPKeyService) Create(ctx context.Context, userID int64, name string, fullAccess *bool, scopes []string) (string, model.MCPKey, error) {
	stored, err := s.access(ctx, userID, fullAccess, scopes)
	if err != nil {
		return "", model.MCPKey{}, err
	}
	raw, err := NewToken()
	if err != nil {
		return "", model.MCPKey{}, err
	}
	secret := "offbook_" + raw
	key := model.MCPKey{UserID: userID, Name: strings.TrimSpace(name), KeyHash: HashToken(secret, s.secret), Scopes: stored}
	if err := s.keys.Create(ctx, &key); err != nil {
		return "", model.MCPKey{}, err
	}
	return secret, key, nil
}

// UpdateScopes changes what a key may read without replacing the key itself.
func (s *MCPKeyService) UpdateScopes(ctx context.Context, userID, id int64, fullAccess *bool, scopes []string) (model.MCPKey, error) {
	stored, err := s.access(ctx, userID, fullAccess, scopes)
	if err != nil {
		return model.MCPKey{}, err
	}
	if err := s.keys.UpdateScopes(ctx, userID, id, stored); err != nil {
		return model.MCPKey{}, err
	}
	return s.keys.Find(ctx, userID, id)
}

// Revoke removes one of the user's keys. It returns repository.ErrNotFound when
// the user has no key with this ID.
func (s *MCPKeyService) Revoke(ctx context.Context, userID, id int64) error {
	return s.keys.Delete(ctx, userID, id)
}

// Authenticate finds the user a key belongs to, the key's scopes, and records
// the key's use. Unknown and revoked keys report false.
func (s *MCPKeyService) Authenticate(ctx context.Context, key string) (int64, []string, bool, error) {
	userID, scopes, err := s.keys.Use(ctx, HashToken(key, s.secret))
	if errors.Is(err, repository.ErrNotFound) {
		return 0, nil, false, nil
	}
	return userID, scopes, err == nil, err
}
