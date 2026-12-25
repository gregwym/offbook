package service

import (
	"context"
	"fmt"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// ReportKindHolding marks a Plaid investment holdings observation whose
// opening used the report's local calendar day because there was no own
// activity to date it.
const ReportKindHolding = "holding"

// ReportKindBank marks a quantity that a Plaid response contained. Older rows
// have no kind: some of them repeat a cached cash balance (#740). In a
// portfolio it never marks an opening made without earlier activity: late
// history is matched against that opening by its kind.
const ReportKindBank = "bank"

// ReconcilePosition records a report in the caller's transaction. Only the
// first observation can establish an opening, even when it matched exactly.
// All subsequent differences are read from the ledger (ADR-0023).
//
// An optional fallback date (DATE semantics, UTC midnight) is used only for a
// Plaid report without its own booked activity. It never moves the observation
// timestamp or the UTC fold cutoff.
func ReconcilePosition(
	ctx context.Context,
	txRepo repository.TransactionRepository,
	obsRepo repository.BalanceObservationRepository,
	userID, accountID, assetID int64,
	reported decimal.Decimal,
	asOf time.Time,
	source string,
	fallbackDate ...time.Time,
) (*model.Transaction, error) {
	return recordReport(ctx, txRepo, obsRepo, userID, accountID, assetID, reported, asOf, source, "", fallbackDate...)
}

// ReconcileBankBalance records the cash a bank connection reported for an
// account outside a portfolio.
func ReconcileBankBalance(ctx context.Context, txRepo repository.TransactionRepository, obsRepo repository.BalanceObservationRepository,
	userID, accountID, assetID int64, reported decimal.Decimal, asOf time.Time,
) (*model.Transaction, error) {
	return recordReport(ctx, txRepo, obsRepo, userID, accountID, assetID, reported, asOf, "plaid", ReportKindBank)
}

func recordReport(
	ctx context.Context,
	txRepo repository.TransactionRepository,
	obsRepo repository.BalanceObservationRepository,
	userID, accountID, assetID int64,
	reported decimal.Decimal,
	asOf time.Time,
	source, kind string,
	fallbackDate ...time.Time,
) (*model.Transaction, error) {
	fold, err := txRepo.FoldQuantityThrough(ctx, userID, accountID, assetID, asOf)
	if err != nil {
		return nil, err
	}
	anchored, err := txRepo.HasBalanceHistory(ctx, userID, accountID, assetID)
	if err != nil {
		return nil, err
	}
	delta := reported.Sub(fold)
	date := asOf
	usedActivity := false
	var fallback time.Time
	if len(fallbackDate) != 0 {
		fallback = fallbackDate[0]
	}
	if source == "plaid" && !anchored && !delta.IsZero() {
		rows, err := txRepo.ListByAccountAndAsset(ctx, userID, accountID, assetID)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if !row.Pending && row.Source == "plaid" && (row.Kind == model.KindFlow || row.Kind == model.KindTradeLeg) && row.TransactionDate.Before(date) {
				date = row.TransactionDate
				usedActivity = true
				break
			}
		}
		if !usedActivity && !fallback.IsZero() {
			date = fallback
		}
	}
	obs := &model.AccountBalanceObservation{
		UserID:           userID,
		AccountID:        accountID,
		AssetID:          assetID,
		ObservedQuantity: reported,
		AsOf:             asOf,
		Source:           source,
		ReportKind:       kind,
	}
	if source == "plaid" && (anchored || delta.IsZero() || usedActivity) {
		obs.ReportKind = ReportKindBank
	}
	if !fallback.IsZero() && source == "plaid" && !anchored && !delta.IsZero() && !usedActivity {
		obs.ReportKind = ReportKindHolding
	}
	if err := obsRepo.Insert(ctx, obs); err != nil {
		return nil, fmt.Errorf("reconcile: record observation: %w", err)
	}

	if anchored || delta.IsZero() {
		return nil, nil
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
	}
	if err := txRepo.Create(ctx, recTx); err != nil {
		return nil, fmt.Errorf("reconcile: opening: %w", err)
	}
	return recTx, nil
}
