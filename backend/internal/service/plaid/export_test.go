package plaid

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// WithOriginals gives the rows of a fake client what the real one keeps of
// each answer.
func WithOriginals(page SyncTransactionsPage) SyncTransactionsPage {
	fake := func(event, account, id, date string, row any) *sourceCapture {
		raw, err := json.Marshal(row)
		if err != nil {
			panic(err)
		}
		return newSourceCapture("bank", event, account, id, date, "request", time.Now().UTC(), raw)
	}
	page.Added, page.Modified, page.Removed = slices.Clone(page.Added), slices.Clone(page.Modified), slices.Clone(page.Removed)
	for i, row := range page.Added {
		page.Added[i].source = fake("added", row.PlaidAccountID, row.PlaidTransactionID, row.Date, row)
	}
	for i, row := range page.Modified {
		page.Modified[i].source = fake("modified", row.PlaidAccountID, row.PlaidTransactionID, row.Date, row)
	}
	for i, row := range page.Removed {
		page.Removed[i].source = fake("removed", row.PlaidAccountID, row.PlaidTransactionID, "", row)
	}
	return page
}

func WithInvestmentOriginals(result InvestmentTransactionsResult) InvestmentTransactionsResult {
	result.Transactions = slices.Clone(result.Transactions)
	for i, row := range result.Transactions {
		raw, err := json.Marshal(row)
		if err != nil {
			panic(err)
		}
		result.Transactions[i].source = newSourceCapture("investment", "investment", row.PlaidAccountID, row.PlaidTransactionID, row.Date, "request", time.Now().UTC(), raw)
	}
	return result
}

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
