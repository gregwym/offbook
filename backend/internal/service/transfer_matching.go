package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// defaultTransferMatchWindowDays bounds how many days apart two opposite-
// amount transactions can fall and still be proposed as the same transfer.
// Same-day ACH/wire transfers are the common case; a few days covers the
// "initiated Friday, posted Monday" lag some institutions have.
const defaultTransferMatchWindowDays = 3

// Domain errors for #371 transfer matching. ErrTransactionNotFound (shared
// with transaction_service.go) covers the "doesn't exist / not yours" case.
var (
	ErrTransferSameAccount    = model.ErrTransferSameAccount
	ErrTransferNotFlow        = model.ErrTransferNotFlow
	ErrTransferAlreadyLinked  = model.ErrTransferAlreadyLinked
	ErrTransferAmountMismatch = model.ErrTransferAmountMismatch
)

// TransferMatchingService implements #371: a deterministic pass proposing
// is_transfer pairs across a user's own accounts, plus the confirm/unlink
// actions that actually link or unlink them, and Dismiss for a wrong guess
// (#510). Nothing is linked silently — ProposeMatches is a pure read.
type TransferMatchingService struct {
	repo repository.TransactionRepository
}

func NewTransferMatchingService(repo repository.TransactionRepository) *TransferMatchingService {
	return &TransferMatchingService{repo: repo}
}

// ProposeMatches returns the current set of candidate transfer pairs for the
// user. Recomputed fresh on every call — safe to call after any import
// (Plaid sync, CSV, statement) or on demand from the Transactions page.
func (s *TransferMatchingService) ProposeMatches(ctx context.Context, userID int64) ([]repository.TransferCandidate, error) {
	return s.repo.ListTransferCandidates(ctx, userID, defaultTransferMatchWindowDays)
}

// Confirm checks the current pair under the same locks that protect the write.
func (s *TransferMatchingService) Confirm(ctx context.Context, userID, idA, idB int64) (*model.Transaction, *model.Transaction, error) {
	if idA == idB {
		return nil, nil, ErrTransferSameAccount
	}
	linkedA, linkedB, err := s.repo.LinkTransferPair(ctx, userID, idA, idB)
	if errors.Is(err, repository.ErrNotFound) {
		return nil, nil, ErrTransactionNotFound
	}
	return linkedA, linkedB, err
}

// Dismiss records that a proposed pair is "not a transfer" (#510). The
// matcher stops proposing it and both rows count normally again in income,
// spending and budgets. Only ownership is checked: dismissing a pair that is
// no longer proposed is harmless and keeps the call idempotent.
func (s *TransferMatchingService) Dismiss(ctx context.Context, userID, idA, idB int64) error {
	if idA == idB {
		return ErrTransferSameAccount
	}
	if err := s.repo.DismissTransferPair(ctx, userID, idA, idB); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrTransactionNotFound
		}
		return fmt.Errorf("dismiss transfer pair: %w", err)
	}
	return nil
}

// Unlink clears is_transfer+transfer_pair_id on transactionID and its
// linked partner, restoring both rows to ordinary flow transactions.
func (s *TransferMatchingService) Unlink(ctx context.Context, userID, transactionID int64) error {
	if err := s.repo.UnlinkTransferPair(ctx, userID, transactionID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrTransactionNotFound
		}
		return fmt.Errorf("unlink transfer pair: %w", err)
	}
	return nil
}
