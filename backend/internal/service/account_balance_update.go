package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

var (
	// ErrBalanceAsOfInFuture rejects a balance dated after today.
	ErrBalanceAsOfInFuture = errors.New("as_of must not be in the future")
	// ErrBalanceNeedsHoldings: an investment account is worth its holdings at
	// today's prices, so one number has no place in its ledger.
	ErrBalanceNeedsHoldings = errors.New("an investment account's balance comes from its holdings")
)

// UpdateBalanceInput is a balance the owner reports. Balance
// is signed the same way the account's balance is shown (liabilities
// negative). AsOf is a calendar date; nil or today means now.
type UpdateBalanceInput struct {
	Balance decimal.Decimal
	AsOf    *time.Time
}

// RecordedBalanceTxn is the ledger row a balance update wrote, if any.
type RecordedBalanceTxn struct {
	ID     int64           `json:"id"`
	Kind   string          `json:"kind"`
	Amount decimal.Decimal `json:"amount"`
}

// UpdateBalanceResult carries the refreshed account and what the update
// recorded. Only the first report can record an opening.
type UpdateBalanceResult struct {
	Account  *AccountResponse    `json:"account"`
	Recorded *RecordedBalanceTxn `json:"recorded"`
}

// UpdateBalance records a balance the owner reports, on a manual or a linked
// account, and refreshes the ledger position without adjusting to later
// reports. Bank sync keeps recording its own reports beside it.
func (s *AccountService) UpdateBalance(ctx context.Context, userID, accountID int64, in UpdateBalanceInput) (*UpdateBalanceResult, error) {
	a, err := s.Get(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	if _, ok := brokerageAccountTypes[a.AccountType]; ok {
		return nil, ErrBalanceNeedsHoldings
	}
	// A balance "as of today" is observed now, so it reads "just now" rather
	// than as of midnight; an earlier date is pinned to that calendar day.
	now := time.Now().UTC()
	today := now.Truncate(24 * time.Hour)
	asOf := now
	if in.AsOf != nil {
		day := time.Date(in.AsOf.Year(), in.AsOf.Month(), in.AsOf.Day(), 0, 0, 0, 0, time.UTC)
		// One day of slack: the user's local "today" can be ahead of UTC.
		if day.After(today.AddDate(0, 0, 1)) {
			return nil, ErrBalanceAsOfInFuture
		}
		if day.Before(today) {
			asOf = day
		}
	}

	var recorded *RecordedBalanceTxn
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		txRepo := repository.NewTransactionRepository(tx)
		rec, err := ReconcilePosition(ctx, txRepo, repository.NewBalanceObservationRepository(tx),
			userID, a.ID, a.PrimaryQuoteAssetID, in.Balance, asOf, "manual")
		if err != nil {
			return err
		}
		if rec != nil {
			recorded = &RecordedBalanceTxn{ID: rec.ID, Kind: rec.Kind, Amount: rec.Amount}
		}
		qty, err := txRepo.FoldQuantity(ctx, userID, a.ID, a.PrimaryQuoteAssetID)
		if err != nil {
			return fmt.Errorf("fold position: %w", err)
		}
		return repository.NewPositionRepository(tx).Upsert(ctx, &model.Position{
			UserID: userID, AccountID: a.ID, AssetID: a.PrimaryQuoteAssetID, Quantity: qty,
		})
	}); err != nil {
		return nil, fmt.Errorf("update balance: %w", err)
	}

	resp, err := s.GetResponse(ctx, userID, a.ID)
	if err != nil {
		return nil, err
	}
	return &UpdateBalanceResult{Account: resp, Recorded: recorded}, nil
}
