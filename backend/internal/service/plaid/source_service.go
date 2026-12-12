package plaid

import (
	"context"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

// SourceService uses the local evidence already saved by normal syncs.
// It is usable when a connection has been disconnected or needs reauthorization.
type SourceService struct {
	db          *gorm.DB
	accounts    repository.AccountRepository
	sources     *plaidsource.Repository
	replayScope string
}

func NewSourceService(db *gorm.DB, replayScope string) *SourceService {
	return &SourceService{db: db, accounts: repository.NewAccountRepository(db), sources: plaidsource.New(db), replayScope: replayScope}
}

func (s *SourceService) List(ctx context.Context, userID, accountID int64, f plaidsource.Filter) ([]plaidsource.Row, int64, error) {
	if _, err := s.accounts.GetByID(ctx, userID, accountID); err != nil {
		return nil, 0, err
	}
	return s.sources.List(ctx, userID, accountID, f)
}

func (s *SourceService) Find(ctx context.Context, userID, accountID, rowID int64) (plaidsource.Detail, error) {
	if _, err := s.accounts.GetByID(ctx, userID, accountID); err != nil {
		return plaidsource.Detail{}, err
	}
	return s.sources.Find(ctx, userID, accountID, rowID)
}
