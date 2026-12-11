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
	keys    *repository.MCPKeyRepository
	members repository.HouseholdMemberRepository
	secret  string
}

func NewMCPKeyService(keys *repository.MCPKeyRepository, members repository.HouseholdMemberRepository, secret string) *MCPKeyService {
	return &MCPKeyService{keys: keys, members: members, secret: secret}
}

// Status returns the book selected for the current key. An empty scope means
// the user has no key.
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
	var householdID *int64
	switch scope {
	case model.ScopePersonal:
	case model.ScopeHousehold:
		m, err := s.members.GetMembershipForUser(ctx, userID)
		if errors.Is(err, repository.ErrNotFound) {
			return "", ErrMCPHouseholdUnavailable
		}
		if err != nil {
			return "", err
		}
		if m.LeftAt != nil {
			return "", ErrMCPHouseholdUnavailable
		}
		householdID = &m.HouseholdID
	default:
		return "", ErrInvalidScope
	}

	raw, err := NewToken()
	if err != nil {
		return "", err
	}
	token := mcpKeyPrefix + raw
	hash := HashToken(token, s.secret)
	if err := s.keys.Set(ctx, userID, &hash, householdID); err != nil {
		return "", err
	}
	return token, nil
}

func (s *MCPKeyService) Revoke(ctx context.Context, userID int64) error {
	return s.keys.Set(ctx, userID, nil, nil)
}

func (s *MCPKeyService) Authenticate(ctx context.Context, token string) (repository.MCPReadGrant, error) {
	if len(token) != len(mcpKeyPrefix)+64 || !strings.HasPrefix(token, mcpKeyPrefix) {
		return repository.MCPReadGrant{}, ErrInvalidCredentials
	}
	grant, err := s.keys.Find(ctx, HashToken(token, s.secret))
	if errors.Is(err, repository.ErrNotFound) {
		return repository.MCPReadGrant{}, ErrInvalidCredentials
	}
	if err != nil {
		return repository.MCPReadGrant{}, err
	}
	if err := s.checkMembership(ctx, grant); err != nil {
		return repository.MCPReadGrant{}, err
	}
	return grant, nil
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
	return s.checkMembership(ctx, grant)
}

func (s *MCPKeyService) checkMembership(ctx context.Context, grant repository.MCPReadGrant) error {
	if grant.HouseholdID == nil {
		return nil
	}
	_, err := s.members.GetActive(ctx, *grant.HouseholdID, grant.UserID)
	if errors.Is(err, repository.ErrNotFound) {
		return ErrInvalidCredentials
	}
	return err
}
