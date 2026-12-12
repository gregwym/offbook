package service

import (
	"context"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// ReconcilePosition records a report in the caller's transaction. Only the
// first observation can establish an opening, even when it matched exactly.
// All subsequent differences are read from the ledger (ADR-0023).
func ReconcilePosition(
	ctx context.Context,
	txRepo repository.TransactionRepository,
	obsRepo repository.BalanceObservationRepository,
	userID, accountID, assetID int64,
	reported decimal.Decimal,
	asOf time.Time,
	source string,
) (*model.Transaction, error) {
	return reconcilePositionForJob(ctx, txRepo, obsRepo, userID, accountID, assetID, reported, asOf, source, nil)
}

func reconcilePositionForJob(
	ctx context.Context,
	txRepo repository.TransactionRepository,
	obsRepo repository.BalanceObservationRepository,
	userID, accountID, assetID int64,
	reported decimal.Decimal,
	asOf time.Time,
	source string,
	jobID *int64,
) (*model.Transaction, error) {
	// Lock the position before testing for history or appending an observation.
	fold, err := txRepo.FoldQuantityThrough(ctx, userID, accountID, assetID, asOf)
	if err != nil {
		return nil, err
	}
	anchored, err := txRepo.HasBalanceHistory(ctx, userID, accountID, assetID)
	if err != nil {
		return nil, err
	}
	obs := &model.AccountBalanceObservation{
		UserID:           userID,
		AccountID:        accountID,
		AssetID:          assetID,
		ObservedQuantity: reported,
		AsOf:             asOf,
		Source:           source,
		ImportJobID:      jobID,
	}
	if err := obsRepo.Insert(ctx, obs); err != nil {
		return nil, fmt.Errorf("reconcile: record observation: %w", err)
	}

	delta := reported.Sub(fold)
	if anchored || delta.IsZero() {
		return nil, nil
	}
	date := asOf
	if source == "plaid" {
		rows, err := txRepo.ListByAccountAndAsset(ctx, userID, accountID, assetID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if !row.Pending && row.Source == "plaid" && row.PlaidTransactionID != nil && row.TransactionDate.Before(date) {
				date = row.TransactionDate
				break
			}
		}
	}
	desc := "Opening balance"
	recTx := &model.Transaction{
		UserID:                userID,
		AccountID:             accountID,
		AssetID:               assetID,
		Kind:                  model.KindOpeningBalance,
		Amount:                delta,
		Description:           &desc,
		TransactionDate:       date,
		Source:                "system",
		CausedByObservationID: &obs.ID,
		ImportJobID:           jobID,
	}
	if err := txRepo.Create(ctx, recTx); err != nil {
		return nil, fmt.Errorf("reconcile: opening: %w", err)
	}
	return recTx, nil
}
