package plaid

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

type SyncInvestmentTransactionsResult struct {
	PairedInserted   int `json:"paired_inserted"`
	CashInserted     int `json:"cash_inserted"`
	SecurityInserted int `json:"security_inserted"`
	Cancelled        int `json:"cancelled"`
	Skipped          int `json:"skipped"`
	Failed           int `json:"failed"`
	assetConflict    bool
}

// SyncInvestmentTransactions applies the same eligibility and account selection
// as the combined sync.
func (s *Service) SyncInvestmentTransactions(ctx context.Context, userID int64, plaidItemID string) (SyncInvestmentTransactionsResult, error) {
	if !s.Configured() || s.acctRepo == nil || s.txRepo == nil || s.assetRepo == nil || s.positionRepo == nil || s.db == nil {
		return SyncInvestmentTransactionsResult{}, ErrNotConfigured
	}
	accounts, err := s.discoverAccounts(ctx, userID, plaidItemID, true)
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

func investmentHistoryStart(linked time.Time) time.Time {
	year, month, day := linked.UTC().Date()
	lastDay := time.Date(year-2, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	return time.Date(year-2, month, min(day, lastDay), 0, 0, 0, 0, time.UTC)
}

// Keep the original lower bound on subsequent polls. A successful response can
// contain only recent data until Plaid finishes building the initial history.
func (s *Service) syncInvestmentTransactions(ctx context.Context, discovery SyncAccountsResult, holdings HoldingsReconcileResult) (SyncInvestmentTransactionsResult, error) {
	ctx = logging.WithPrivateLogs(ctx)
	item := discovery.investmentItem
	token, err := s.box.Decrypt(item.AccessTokenEnc)
	if err != nil {
		return SyncInvestmentTransactionsResult{}, errors.New("plaid: unable to read investment connection")
	}
	defer zeroBytes(token)

	start := investmentHistoryStart(item.CreatedAt)
	end := s.nowUTC()
	ids := slices.Clone(discovery.investmentAccountIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	fetchCtx, stop := context.WithTimeout(ctx, 2*time.Minute)
	fetched, err := s.client.FetchInvestmentTransactions(fetchCtx, string(token), ids, start, end)
	stop()
	if err != nil {
		// A failed history request must not discard a valid snapshot.
		// A replacement connection still has to pass its history check.
		if holdings.deferred != nil && !isReauthRequired(err) {
			_, saveErr := s.saveHoldings(ctx, item, *holdings.deferred)
			if saveErr != nil {
				return SyncInvestmentTransactionsResult{}, errors.Join(err, saveErr)
			}
		}
		return SyncInvestmentTransactionsResult{}, err
	}
	if len(fetched.Transactions) == 0 && len(holdings.complete) == 0 && holdings.deferred == nil {
		return SyncInvestmentTransactionsResult{}, nil
	}

	var result SyncInvestmentTransactionsResult
	var reviewPending bool
	var holdingsErr error
	var reviewWait error
	var sources []*sourceCapture
	for _, row := range fetched.Transactions {
		if row.source != nil {
			sources = append(sources, row.source)
		}
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, item.UserID); err != nil {
			return err
		}
		activeItem, err := repository.NewPlaidItemRepository(tx).GetByID(ctx, item.UserID, item.ID)
		if errors.Is(err, repository.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !activeItem.InvestmentTransactionsEnabled {
			return nil
		}
		accounts, err := repository.NewAccountRepository(tx).ListByPlaidItemID(ctx, item.UserID, item.PlaidItemID)
		if err != nil {
			return err
		}
		selected := make(map[string]model.Account, len(ids))
		assets := repository.NewAssetRepository(tx)
		for _, account := range accounts {
			if account.IsActive && account.PlaidAccountID != nil && model.IsPortfolioAccountType(account.AccountType) {
				if _, ok := slices.BinarySearch(ids, *account.PlaidAccountID); ok {
					quote, err := assets.GetByID(ctx, account.PrimaryQuoteAssetID)
					if err != nil {
						return err
					}
					if quote.Kind == model.AssetKindFiat {
						account.Currency = quote.Symbol
						selected[*account.PlaidAccountID] = account
					}
				}
			}
		}
		state, err := loadItemHistory(tx, item.UserID, item.ID)
		prepareSourceCaptures(sources, state)
		if errors.Is(err, ErrRelinkReview) {
			reviewPending = true
			return persistSourceCaptures(ctx, tx, item, sources)
		}
		if err != nil {
			return err
		}
		entries := make([]historyEntry, 0, len(fetched.Transactions))
		for _, row := range fetched.Transactions {
			if _, ok := selected[row.PlaidAccountID]; !ok {
				continue
			}
			id := row.PlaidTransactionID
			if strings.EqualFold(row.Type, "cancel") && row.CancelTransactionID != nil {
				id = *row.CancelTransactionID
			}
			entries = append(entries, historyEntry{row.PlaidAccountID, id, "", row.Date, row.Name, row.Amount.Neg()})
		}
		reviewPending, err = state.check(tx, entries, true, true)
		if errors.Is(err, errRelinkLoading) {
			reviewWait = err
			return persistSourceCaptures(ctx, tx, item, sources)
		}
		if err != nil {
			return err
		}
		if reviewPending {
			return persistSourceCaptures(ctx, tx, item, sources)
		}
		if holdings.deferred != nil {
			holdings, holdingsErr = holdings.deferred.apply(ctx, tx, activeItem, state)
			if holdingsErr != nil && !errors.Is(holdingsErr, errInvestmentAssetConflict) {
				return holdingsErr
			}
		}
		for i := range fetched.Transactions {
			row := &fetched.Transactions[i]
			row.PlaidTransactionID = state.canonical(row.PlaidAccountID, row.PlaidTransactionID)
			if row.CancelTransactionID != nil {
				canonical := state.canonical(row.PlaidAccountID, *row.CancelTransactionID)
				row.CancelTransactionID = &canonical
			}
		}
		result, err = applyInvestmentHistory(ctx, tx, item.UserID, selected, holdings, fetched, start, end)
		if err != nil {
			return err
		}
		if err := persistSourceCaptures(ctx, tx, item, sources); err != nil {
			return err
		}
		return reconcileAbsentHoldings(ctx, tx, item.UserID, selected, holdings)
	})
	if err != nil {
		return SyncInvestmentTransactionsResult{}, fmt.Errorf("plaid: apply investment history: %w", err)
	}
	if result.PairedInserted+result.CashInserted+result.SecurityInserted+result.Cancelled > 0 {
		service.NotifyClassificationWork()
	}
	if reviewPending {
		return result, ErrRelinkReview
	}
	if reviewWait != nil {
		return result, reviewWait
	}
	if result.assetConflict || errors.Is(holdingsErr, errInvestmentAssetConflict) {
		return result, errInvestmentAssetConflict
	}
	return result, nil
}

type investmentTransactionKey struct {
	accountID int64
	plaidID   string
}

func applyInvestmentHistory(
	ctx context.Context, tx *gorm.DB, userID int64, accounts map[string]model.Account,
	holdings HoldingsReconcileResult, fetched InvestmentTransactionsResult, start, end time.Time,
) (SyncInvestmentTransactionsResult, error) {
	var result SyncInvestmentTransactionsResult
	cancellations := make(map[investmentTransactionKey]time.Time)
	var ids []string
	for _, row := range fetched.Transactions {
		account, ok := accounts[row.PlaidAccountID]
		if !ok {
			if row.source != nil && row.source.row.Outcome != "ignored" {
				row.source.outcome("skipped", "account_not_in_import")
			}
			continue
		}
		row.source.bind(account.ID, row.PlaidTransactionID)
		if row.PlaidTransactionID == "" {
			row.source.outcome("failed", "missing_provider_id")
			continue
		}
		if strings.EqualFold(row.Type, "cancel") {
			date, err := time.Parse(time.DateOnly, row.Date)
			if err != nil || date.Before(start) || date.After(end) {
				row.source.outcome("skipped", "date_outside_history")
				continue
			}
			plan, err := MapInvestmentTransaction(row, userID, account.ID, account.PrimaryQuoteAssetID, 0)
			if err == nil && plan.Action == ActionCancel {
				target := plan.CancelPlaidTransactionID
				row.source.bind(account.ID, target)
				row.source.outcome("cancelled", "")
				cancellations[investmentTransactionKey{account.ID, target}] = date
				ids = append(ids, target, target+":cash")
			} else {
				row.source.outcome("skipped", "missing_cancellation_target")
			}
			continue
		}
		ids = append(ids, row.PlaidTransactionID)
	}

	// Load tombstones as well. Already cancelled rows must stay deleted even
	// when Plaid only returns the original on a subsequent poll.
	existing := make(map[investmentTransactionKey]model.Transaction, len(ids))
	accountIDs := make([]int64, 0, len(accounts))
	for _, account := range accounts {
		accountIDs = append(accountIDs, account.ID)
	}
	slices.Sort(ids)
	for batch := range slices.Chunk(slices.Compact(ids), 250) {
		var rows []model.Transaction
		if err := tx.WithContext(ctx).Unscoped().
			Where("user_id = ? AND account_id IN ? AND source = 'plaid' AND plaid_transaction_id IN ?", userID, accountIDs, batch).
			Order("id ASC").Find(&rows).Error; err != nil {
			return result, err
		}
		for _, row := range rows {
			key := investmentTransactionKey{row.AccountID, *row.PlaidTransactionID}
			if prior, ok := existing[key]; !ok || prior.DeletedAt.Valid {
				existing[key] = row
			}
		}
	}

	fresh := map[observedPositionKey][]model.Transaction{}
	changes := make(map[observedPositionKey]bool)
	recordChange := func(row model.Transaction) {
		key := observedPositionKey{row.AccountID, row.AssetID}
		changes[key] = true
		if row.PlaidTransactionID != nil && !row.DeletedAt.Valid {
			fresh[key] = append(fresh[key], row)
		}
	}
	quotes := make(map[int64]int64, len(accounts))
	for _, account := range accounts {
		quotes[account.ID] = account.PrimaryQuoteAssetID
	}
	txRepo := repository.NewTransactionRepository(tx)
	deletedAt := time.Now().UTC()
	var removedClassIDs, createdClassIDs []int64
	for key, date := range cancellations {
		if err := service.WithdrawProviderEvidence(tx, userID, tx.Model(&model.Account{}).Select("id").Where("id=?", key.accountID), key.plaidID); err != nil {
			return result, err
		}
		original := existing[key]
		if original.ID != 0 {
			if supported, err := service.HasSupportingEvidence(tx, userID, key.accountID, original.ID); err != nil {
				return result, err
			} else if supported {
				continue
			}
		}
		cash := existing[investmentTransactionKey{key.accountID, key.plaidID + ":cash"}]
		if original.ID == 0 {
			// Plaid can report a cancellation before it reports the original.
			// Keep the explicit target tombstoned with the existing soft-delete
			// fields so a later page can never introduce it as a live entry.
			marker := model.Transaction{
				UserID: userID, AccountID: key.accountID, AssetID: quotes[key.accountID],
				Source: "plaid", PlaidTransactionID: &key.plaidID, TransactionDate: date,
				DeletedAt: gorm.DeletedAt{Time: deletedAt, Valid: true}, DeletedBy: strPtr(model.DeletedBySync),
			}
			if err := txRepo.Create(ctx, &marker); err != nil {
				return result, err
			}
		}
		removed := false
		for _, row := range []model.Transaction{original, cash} {
			if row.ID == 0 || row.DeletedAt.Valid {
				continue
			}
			if err := reverseInvestmentOpeningAbsorption(ctx, tx, userID, row); err != nil {
				return result, err
			}
			if err := tx.WithContext(ctx).Model(&model.Transaction{}).Where("user_id = ? AND account_id = ? AND id = ?", userID, key.accountID, row.ID).
				Updates(map[string]any{"deleted_at": deletedAt, "deleted_by": model.DeletedBySync, "caused_by_observation_id": nil}).Error; err != nil {
				return result, err
			}
			changes[observedPositionKey{row.AccountID, row.AssetID}] = true
			removedClassIDs = append(removedClassIDs, row.ID)
			removed = true
		}
		if removed {
			result.Cancelled++
		}
	}

	assetRepo := repository.NewAssetRepository(tx)
	securities := make(map[string]PlaidSecurity, len(fetched.Securities))
	for _, security := range fetched.Securities {
		securities[security.PlaidSecurityID] = security
	}
	resolvedAssets := make(map[investmentSecurityKey]int64, len(securities))
	maps.Copy(resolvedAssets, holdings.assetBySecurity)
	var transfer model.Category
	for _, row := range fetched.Transactions {
		account, ok := accounts[row.PlaidAccountID]
		if !ok || strings.EqualFold(row.Type, "cancel") {
			continue
		}
		key := investmentTransactionKey{account.ID, row.PlaidTransactionID}
		if _, cancelled := cancellations[key]; cancelled {
			row.source.outcome("cancelled", "provider_cancelled_entry")
			continue
		}
		if prior := existing[key]; prior.ID != 0 {
			if prior.DeletedAt.Valid {
				row.source.outcome("ignored", "linked_ledger_entry_deleted")
			} else {
				row.source.outcome("booked", "existing_ledger_entry")
			}
			continue
		}
		date, err := time.Parse(time.DateOnly, row.Date)
		if err != nil || row.PlaidTransactionID == "" {
			result.Failed++
			row.source.outcome("failed", "invalid_date_or_provider_id")
			continue
		}
		if date.Before(start) || date.After(end) {
			result.Skipped++
			row.source.outcome("skipped", "date_outside_history")
			continue
		}
		if reason := investmentImportSkip(row, account.Currency); reason != "" {
			result.Skipped++
			row.source.outcome("skipped", reason)
			continue
		}
		isTrade, securityTransfer := isInvestmentTrade(row), false
		if isInvestmentSecurityTransfer(row) {
			var reason string
			securityTransfer, reason = investmentTransferAsset(row, securities[*row.PlaidSecurityID])
			if reason != "" {
				result.Skipped++
				row.source.outcome("skipped", reason)
				continue
			}
		}
		var assetID int64
		if (isTrade || securityTransfer) && row.PlaidSecurityID != nil {
			id := *row.PlaidSecurityID
			securityKey := investmentSecurityKey{row.PlaidAccountID, id}
			var resolved bool
			assetID, resolved = resolvedAssets[securityKey]
			if !resolved {
				ref := accountRef{ID: account.ID, AssetID: account.PrimaryQuoteAssetID}
				assetID, err = resolveInvestmentAsset(ctx, tx, assetRepo, userID, ref, securities[id])
				if errors.Is(err, errInvestmentAssetConflict) {
					result.assetConflict = true
					delete(holdings.complete, row.PlaidAccountID)
				} else if err != nil {
					return result, err
				}
				resolvedAssets[securityKey] = assetID
			}
		}
		if securityTransfer && (assetID == 0 || assetID == account.PrimaryQuoteAssetID) {
			result.Skipped++
			row.source.outcome("skipped", "unresolved_security")
			continue
		}
		plan, err := MapInvestmentTransaction(row, userID, account.ID, account.PrimaryQuoteAssetID, assetID)
		if err != nil {
			result.Failed++
			reason := "mapping_failed"
			if isTrade && assetID == 0 {
				reason = "unresolved_security"
			}
			row.source.outcome("failed", reason)
			continue
		}
		primary := plan.Security
		var cashLeg *model.Transaction
		if primary == nil {
			primary = plan.Cash
		} else {
			cashLeg = plan.Cash
		}
		if held, err := service.ReviewProviderActivity(ctx, tx, primary, cashLeg); err != nil {
			return result, err
		} else if held {
			row.source.outcome("pending_review", "possible_overlap")
			continue
		}
		switch plan.Action {
		case ActionPair:
			if err := txRepo.CreateTradePair(ctx, plan.Security, plan.Cash); err != nil {
				return result, err
			}
			existing[key] = *plan.Security
			recordChange(*plan.Security)
			recordChange(*plan.Cash)
			createdClassIDs = append(createdClassIDs, plan.Security.ID, plan.Cash.ID)
			result.PairedInserted++
			row.source.outcome("booked", "")
		case ActionSingleCash, ActionSingleSecurity:
			entry := plan.Cash
			if plan.Action == ActionSingleSecurity {
				entry = plan.Security
				result.SecurityInserted++
			} else {
				result.CashInserted++
			}
			// The Transfer category excludes cash movements from spending.
			// In-kind movements retain their reported value in cash flow.
			if strings.EqualFold(row.Type, "transfer") {
				if plan.Action == ActionSingleCash {
					if transfer.ID == 0 {
						if err := tx.WithContext(ctx).Where("slug = ? AND deleted_at IS NULL", "transfer").First(&transfer).Error; err != nil {
							return result, err
						}
					}
					entry.CategoryID = &transfer.ID
					entry.CategorizationMethod = new(CategorizationMethodPlaidDefault)
				}
				entry.ReviewedAt = new(time.Now().UTC())
			}
			if err := txRepo.Create(ctx, entry); err != nil {
				return result, err
			}
			existing[key] = *entry
			recordChange(*entry)
			createdClassIDs = append(createdClassIDs, entry.ID)
			row.source.outcome("booked", "")
		default:
			result.Skipped++
			row.source.outcome("skipped", "no_ledger_effect")
		}
	}
	if err := extendInvestmentOpenings(ctx, tx, userID, accounts, holdings, fresh); err != nil {
		return result, err
	}
	if err := holdings.recordReports(ctx, tx, userID); err != nil {
		return result, err
	}
	for key := range changes {
		if err := refreshInvestmentPosition(ctx, tx, txRepo, userID, key); err != nil {
			return result, err
		}
	}
	if len(removedClassIDs) > 0 {
		if err := repository.RemoveClassificationTransactions(ctx, tx, userID, removedClassIDs); err != nil {
			return result, err
		}
	}
	if len(createdClassIDs) > 0 {
		if _, err := repository.EnqueueClassificationTransactions(ctx, tx, userID, createdClassIDs, time.Now().UTC()); err != nil {
			return result, err
		}
	}
	return result, nil
}

// Look up the booked originals after capture, even if this poll returned no trades.
func reconcileAbsentHoldings(ctx context.Context, tx *gorm.DB, userID int64, accounts map[string]model.Account, holdings HoldingsReconcileResult) error {
	posRepo := repository.NewPositionRepository(tx)
	for plaidID, account := range accounts {
		portfolio, ok := holdings.complete[plaidID]
		if !ok || !portfolio.covers(account.Currency, account.PrimaryQuoteAssetID) {
			continue
		}
		positions, err := posRepo.ListByAccountID(ctx, userID, account.ID)
		if err != nil {
			return err
		}
		for _, position := range positions {
			if position.AssetID == account.PrimaryQuoteAssetID || !position.BalanceUnconfirmed || portfolio.held[position.AssetID] {
				continue
			}
			key := observedPositionKey{account.ID, position.AssetID}
			if err := reconcileAbsentInvestmentPosition(ctx, tx, userID, key, portfolio.asOf); err != nil {
				return err
			}
		}
	}
	return nil
}
