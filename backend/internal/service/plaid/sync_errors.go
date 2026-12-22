package plaid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

// Sync-error management domain errors.
var (
	// ErrSyncErrorNotFound is returned for missing or already-resolved DLQ
	// rows. Handlers map to 404.
	ErrSyncErrorNotFound = errors.New("plaid sync error not found")

	// ErrSyncErrorReplay is returned when the raw_payload can't be replayed
	// (e.g., its account_id no longer maps to a local account). Handlers
	// surface this as 422 — the row stays unresolved so the owner can
	// dismiss or try again after fixing the underlying cause.
	ErrSyncErrorReplay = errors.New("plaid sync error cannot be retried")
)

// ListSyncErrors returns DLQ rows for the given item. unresolvedOnly = true
// hides retried/dismissed rows. Item ownership is verified before the
// listing — a 404 here means "not your item" or "no such item".
func (s *Service) ListSyncErrors(ctx context.Context, userID int64, plaidItemID string, unresolvedOnly bool) ([]model.PlaidSyncError, error) {
	if s == nil || s.itemRepo == nil || s.syncErrRepo == nil {
		return nil, ErrNotConfigured
	}
	item, err := s.itemRepo.GetByPlaidItemID(ctx, userID, plaidItemID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrItemNotFound
		}
		return nil, err
	}
	rows, err := s.syncErrRepo.ListByItem(ctx, userID, item.ID, unresolvedOnly)
	if err != nil {
		return nil, fmt.Errorf("plaid: list sync errors: %w", err)
	}
	if rows == nil {
		rows = []model.PlaidSyncError{}
	}
	return rows, nil
}

// DismissSyncError marks a DLQ row resolved without retrying it. Idempotent
// at the repo layer — a second click returns ErrSyncErrorNotFound rather
// than reaping the prior resolution timestamp.
func (s *Service) DismissSyncError(ctx context.Context, userID, errorID int64) error {
	if s == nil || s.syncErrRepo == nil {
		return ErrNotConfigured
	}
	err := s.syncErrRepo.MarkResolved(ctx, userID, errorID, model.ResolutionDismissed, time.Now().UTC())
	if errors.Is(err, repository.ErrNotFound) {
		return ErrSyncErrorNotFound
	}
	return err
}

type syncErrorPayload struct {
	PlaidTransaction
	SourceProviderID string `json:"source_provider_id,omitempty"`
	SourceDigest     string `json:"source_digest,omitempty"`
}

// RetrySyncError books a failed record again, the way a sync would, and marks
// it resolved. On failure the record stays as it was.
func (s *Service) RetrySyncError(ctx context.Context, userID, errorID int64) error {
	if s == nil || s.itemRepo == nil || s.syncErrRepo == nil || s.db == nil {
		return ErrNotConfigured
	}
	row, err := s.syncErrRepo.Get(ctx, userID, errorID)
	if errors.Is(err, repository.ErrNotFound) || (err == nil && row.ResolvedAt != nil) {
		return ErrSyncErrorNotFound
	}
	if err != nil {
		return err
	}
	var payload syncErrorPayload
	if err := json.Unmarshal(row.RawPayload, &payload); err != nil {
		return fmt.Errorf("%w: bad raw_payload: %v", ErrSyncErrorReplay, err)
	}
	rules, err := s.loadUserRules(ctx, userID)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
			return err
		}
		item, err := repository.NewPlaidItemRepository(tx).GetByID(ctx, userID, row.PlaidItemID)
		if err != nil {
			return err
		}
		accounts, err := loadItemAccounts(tx, item)
		if err != nil {
			return err
		}
		pt := payload.PlaidTransaction
		if !accounts.open(pt.PlaidAccountID) {
			return ErrSyncErrorReplay
		}
		pt.source = &sourceCapture{row: plaidsource.Row{
			UserID: userID, PlaidItemID: item.ID, Product: "bank",
			ProviderAccountID: pt.PlaidAccountID, ProviderID: payload.SourceProviderID, PayloadDigest: payload.SourceDigest,
		}}
		undone, err := loadBankUndos(tx, item, []PlaidTransaction{pt})
		if err != nil {
			return err
		}
		if undone.ignore(pt) {
			return ErrSyncErrorReplay
		}
		// Apply it to an existing entry only if nothing newer came since.
		correction, err := plaidsource.New(tx).IsLatest(ctx, pt.source.row)
		if err != nil {
			return err
		}
		b := s.newBankImport(ctx, tx, item, accounts, rules, &transactionSyncLog{})
		if err := b.book(pt, correction); err != nil {
			return fmt.Errorf("%w: %v", ErrSyncErrorReplay, err)
		}
		if pt.source.row.Outcome == "booked" && payload.SourceDigest != "" {
			if err := plaidsource.New(tx).LinkRetry(ctx, pt.source.row, *pt.source.row.AccountID, pt.PlaidTransactionID); err != nil {
				return fmt.Errorf("plaid: link retried source record: %w", err)
			}
		}
		err = repository.NewPlaidSyncErrorRepository(tx).MarkResolved(ctx, userID, errorID, model.ResolutionRetriedOK, time.Now().UTC())
		if errors.Is(err, repository.ErrNotFound) {
			return ErrSyncErrorNotFound
		}
		return err
	})
}
