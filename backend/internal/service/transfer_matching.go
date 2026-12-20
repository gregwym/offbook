package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/gregwym/offbook/backend/internal/repository"
)

// TransferMatchingService keeps the retained transfer-link action.
type TransferMatchingService struct {
	repo repository.TransactionRepository
}

func NewTransferMatchingService(repo repository.TransactionRepository) *TransferMatchingService {
	return &TransferMatchingService{repo: repo}
}

// Unlink clears the selected flow’s link and any reciprocal link.
func (s *TransferMatchingService) Unlink(ctx context.Context, userID, transactionID int64) error {
	if err := s.repo.UnlinkTransferPair(ctx, userID, transactionID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrTransactionNotFound
		}
		return fmt.Errorf("unlink transfer pair: %w", err)
	}
	return nil
}
