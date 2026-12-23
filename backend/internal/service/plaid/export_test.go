package plaid

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// The steps of a sync, for tests that check one of them at a time.

func (s *Service) SyncAccounts(ctx context.Context, userID int64, plaidItemID string) (SyncAccountsResult, error) {
	out, err := s.discoverAccounts(ctx, userID, plaidItemID)
	if err != nil || !out.syncsBankTransactions() {
		return out, err
	}
	accounts, err := s.acctRepo.ListByPlaidItemID(ctx, userID, plaidItemID)
	if err != nil {
		return out, err
	}
	for _, account := range accounts {
		quantity, ok := out.reportedCash[*account.PlaidAccountID]
		if !ok {
			continue
		}
		if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return reconcileCash(ctx, repository.NewTransactionRepository(tx), repository.NewBalanceObservationRepository(tx),
				repository.NewPositionRepository(tx), account, &quantity, model.IsBankAccountType(account.AccountType) && out.productAccess.granted(LinkTransactions))
		}); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (s *Service) SyncTransactions(ctx context.Context, userID int64, plaidItemID string) (SyncTransactionsResult, error) {
	return s.syncTransactions(ctx, userID, plaidItemID, 0, &transactionSyncLog{}, nil)
}

func (s *Service) SyncHoldings(ctx context.Context, userID int64, plaidItemID string) (HoldingsReconcileResult, error) {
	return s.syncHoldings(ctx, userID, plaidItemID, nil, false, true)
}

func (s *Service) SyncInvestmentTransactions(ctx context.Context, userID int64, plaidItemID string) (SyncInvestmentTransactionsResult, error) {
	accounts, err := s.discoverAccounts(ctx, userID, plaidItemID)
	if err != nil || len(accounts.investmentAccountIDs) == 0 {
		return SyncInvestmentTransactionsResult{}, err
	}
	holdings, holdingsErr := s.syncHoldings(ctx, userID, plaidItemID, accounts.portfoliosNeedingHoldings, true, false)
	if isReauthRequired(holdingsErr) {
		return SyncInvestmentTransactionsResult{}, holdingsErr
	}
	result, err := s.syncInvestmentTransactions(ctx, accounts, holdings)
	if errors.Is(holdingsErr, errInvestmentAssetConflict) && err == nil {
		return result, holdingsErr
	}
	return result, err
}
