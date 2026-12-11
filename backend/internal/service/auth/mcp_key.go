package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

var ErrMCPHouseholdUnavailable = errors.New("an active household membership is required")

const mcpKeyPrefix = "offbook_read_"

type MCPKeyService struct {
	keys   *repository.MCPKeyRepository
	secret string
}

func NewMCPKeyService(keys *repository.MCPKeyRepository, secret string) *MCPKeyService {
	return &MCPKeyService{keys: keys, secret: secret}
}

// Status returns the book selected for the current key. An empty scope means
// the user has no usable key.
func (s *MCPKeyService) Status(ctx context.Context, userID int64) (string, error) {
	grant, err := s.keys.ActiveFor(ctx, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if grant.HouseholdID != nil {
		return model.ScopeHousehold, nil
	}
	return model.ScopePersonal, nil
}

func (s *MCPKeyService) Issue(ctx context.Context, userID int64, scope string) (string, error) {
	if scope != model.ScopePersonal && scope != model.ScopeHousehold {
		return "", ErrInvalidScope
	}

	raw, err := NewToken()
	if err != nil {
		return "", err
	}
	token := mcpKeyPrefix + raw
	hash := HashToken(token, s.secret)
	if err := s.keys.Set(ctx, userID, &hash, scope == model.ScopeHousehold); err != nil {
		if scope == model.ScopeHousehold && errors.Is(err, repository.ErrNotFound) {
			return "", ErrMCPHouseholdUnavailable
		}
		return "", err
	}
	return token, nil
}

func (s *MCPKeyService) Revoke(ctx context.Context, userID int64) error {
	return s.keys.Set(ctx, userID, nil, false)
}

func (s *MCPKeyService) Authenticate(ctx context.Context, token string) (repository.MCPReadGrant, error) {
	if len(token) != len(mcpKeyPrefix)+64 || !strings.HasPrefix(token, mcpKeyPrefix) {
		return repository.MCPReadGrant{}, ErrInvalidCredentials
	}
	grant, err := s.keys.Find(ctx, HashToken(token, s.secret))
	if errors.Is(err, repository.ErrNotFound) {
		return repository.MCPReadGrant{}, ErrInvalidCredentials
	}
	return grant, err
}

// CheckReadBook rechecks eligibility immediately before reading a report.
func (s *MCPKeyService) CheckReadBook(ctx context.Context, userID, householdID int64, keyHash string) error {
	grant, err := s.keys.ActiveFor(ctx, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return ErrInvalidCredentials
	}
	if err != nil {
		return err
	}
	var activeHousehold int64
	if grant.HouseholdID != nil {
		activeHousehold = *grant.HouseholdID
	}
	if activeHousehold != householdID || grant.KeyHash != keyHash {
		return ErrInvalidCredentials
	}
	return nil
}
