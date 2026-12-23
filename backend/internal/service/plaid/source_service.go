package plaid

import (
	"context"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
)

// SourceService only reads what earlier syncs and imports saved.
// It is usable when a connection has been disconnected or needs reauthorization.
type SourceService struct {
	db       *gorm.DB
	accounts repository.AccountRepository
	sources  *sources.Repository
}

func NewSourceService(db *gorm.DB) *SourceService {
	return &SourceService{db: db, accounts: repository.NewAccountRepository(db), sources: sources.New(db)}
}

func (s *SourceService) List(ctx context.Context, userID, accountID int64, f sources.Filter) ([]sources.Listed, int64, error) {
	if _, err := s.accounts.GetByID(ctx, userID, accountID); err != nil {
		return nil, 0, err
	}
	return s.sources.List(ctx, userID, accountID, f)
}

func (s *SourceService) Find(ctx context.Context, userID, accountID, rowID int64) (sources.Detail, error) {
	if _, err := s.accounts.GetByID(ctx, userID, accountID); err != nil {
		return sources.Detail{}, err
	}
	return s.sources.Find(ctx, userID, accountID, rowID)
}
