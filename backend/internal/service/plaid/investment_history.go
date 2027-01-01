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

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

type SyncInvestmentTransactionsResult struct {
	PairedInserted   int `json:"paired_inserted"`
	CashInserted     int `json:"cash_inserted"`
	SecurityInserted int `json:"security_inserted"`
	Cancelled        int `json:"cancelled"`
	Skipped          int `json:"skipped"`
	Failed           int `json:"failed"`
	assetConflict    bool
	// holdingsSkipped carries the holdings plan's skipped positions when that
	// plan was applied inside this step.
	holdingsSkipped int
}

func investmentHistoryStart(linked time.Time) time.Time {
	year, month, day := linked.UTC().Date()
	lastDay := time.Date(year-2, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
	return time.Date(year-2, month, min(day, lastDay), 0, 0, 0, 0, time.UTC)
}

// Keep the original lower bound on subsequent polls. A successful response can
// contain only recent data until Plaid finishes building the initial history.
func (s *Service) syncInvestmentTransactions(ctx context.Context, discovery SyncAccountsResult, holdings HoldingsReconcileResult) (SyncInvestmentTransactionsResult, error) {
	item := discovery.investmentItem
	token, err := s.accessToken(item)
	if err != nil {
		return SyncInvestmentTransactionsResult{}, err
	}

	start := investmentHistoryStart(item.CreatedAt)
	end := s.nowUTC()
	ids := slices.Clone(discovery.investmentAccountIDs)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	fetchCtx, stop := context.WithTimeout(ctx, 2*time.Minute)
	fetched, err := s.client.FetchInvestmentTransactions(fetchCtx, token, ids, start, end)
	stop()
	if err != nil {
		// A failed history request must not discard a valid snapshot.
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
	var holdingsErr error
	var captures []*sourceCapture
	for _, row := range fetched.Transactions {
		if row.source != nil {
			row.source.row.UserID, row.source.row.PlaidItemID = item.UserID, &item.ID
			captures = append(captures, row.source)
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
			if account.PlaidAccountID != nil && model.IsPortfolioAccountType(account.AccountType) {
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
		connection, err := loadItemAccounts(tx, item)
		if err != nil {
			return err
		}
		prepareSourceCaptures(captures, connection)
		if err := linkInvestmentHistory(ctx, tx, connection, selected, fetched); err != nil {
			return err
		}
		if holdings.deferred != nil {
			holdings, holdingsErr = holdings.deferred.apply(ctx, tx, activeItem, connection)
			if holdingsErr != nil && !errors.Is(holdingsErr, errInvestmentAssetConflict) {
				return holdingsErr
			}
		}
		result, err = applyInvestmentHistory(ctx, tx, item, selected, holdings, fetched, start, end)
		if err != nil {
			return err
		}
		if err := persistSourceCaptures(ctx, tx, captures); err != nil {
			return err
		}
		if err := reconcileAbsentHoldings(ctx, tx, item.UserID, selected, holdings); err != nil {
			return err
		}
		return service.SettleSplits(ctx, tx, item.UserID)
	})
	if err != nil {
		return SyncInvestmentTransactionsResult{}, fmt.Errorf("plaid: apply investment history: %w", err)
	}
	if result.PairedInserted+result.CashInserted+result.SecurityInserted+result.Cancelled > 0 {
		service.NotifyClassificationWork()
	}
	result.holdingsSkipped = holdings.skipped
	if result.assetConflict || errors.Is(holdingsErr, errInvestmentAssetConflict) {
		return result, errInvestmentAssetConflict
	}
	return result, nil
}

// linkInvestmentHistory finds the trades an earlier connection imported for
// the portfolios this one took over.
func linkInvestmentHistory(ctx context.Context, tx *gorm.DB, connection itemAccounts, accounts map[string]model.Account, fetched InvestmentTransactionsResult) error {
	symbols := make(map[string]string, len(fetched.Securities))
	for _, security := range fetched.Securities {
		symbols[security.PlaidSecurityID] = SecuritySymbol(security)
	}
	reported := make(map[string][]historyRow)
	for _, row := range fetched.Transactions {
		account, ok := accounts[row.PlaidAccountID]
		if !ok {
			continue
		}
		// Only the amounts matter here, so any other asset ID will do.
		plan, err := MapInvestmentTransaction(row, account.UserID, account.ID, account.PrimaryQuoteAssetID, -1)
		if err != nil {
			continue
		}
		entry, symbol := plan.Cash, account.Currency
		if plan.Security != nil {
			entry, symbol = plan.Security, ""
			if row.PlaidSecurityID != nil {
				symbol = symbols[*row.PlaidSecurityID]
			}
		}
		if entry != nil {
			reported[row.PlaidAccountID] = append(reported[row.PlaidAccountID], historyRow{row.PlaidTransactionID, entry.TransactionDate, row.Name, symbol, entry.Amount, row.source})
		}
	}
	for id := range accounts {
		if link := connection.takeover(id); link != nil {
			if _, err := linkHistory(ctx, tx, *link, reported[id], true); err != nil {
				return err
			}
		}
	}
	return nil
}

func applyInvestmentHistory(
	ctx context.Context, tx *gorm.DB, item *model.PlaidItem, accounts map[string]model.Account,
	holdings HoldingsReconcileResult, fetched InvestmentTransactionsResult, start, end time.Time,
) (SyncInvestmentTransactionsResult, error) {
	var result SyncInvestmentTransactionsResult
	userID := item.UserID
	cancellations := make(map[sources.Key]*sourceCapture)
	var ids []string
	for _, row := range fetched.Transactions {
		account, ok := accounts[row.PlaidAccountID]
		if !ok {
			if row.source.row.Outcome != model.SourceIgnored {
				row.source.outcome(model.SourceSkipped, "account_not_in_import")
			}
			continue
		}
		row.source.bind(account.ID, nil)
		if row.PlaidTransactionID == "" {
			row.source.outcome(model.SourceFailed, "missing_provider_id")
			continue
		}
		if strings.EqualFold(row.Type, "cancel") {
			date, err := time.Parse(time.DateOnly, row.Date)
			if err != nil || date.Before(start) || date.After(end) {
				row.source.outcome(model.SourceSkipped, "date_outside_history")
				continue
			}
			plan, err := MapInvestmentTransaction(row, userID, account.ID, account.PrimaryQuoteAssetID, 0)
			if err == nil && plan.Action == ActionCancel {
				target := plan.CancelPlaidTransactionID
				row.source.outcome(model.SourceCancelled, "")
				cancellations[sources.Key{AccountID: account.ID, ID: target}] = row.source
				ids = append(ids, target)
			} else {
				row.source.outcome(model.SourceSkipped, "missing_cancellation_target")
			}
			continue
		}
		ids = append(ids, row.PlaidTransactionID)
	}

	// Deleted entries count as well. What the bank cancelled must stay deleted
	// even when Plaid only returns the original on a later poll.
	accountIDs := make([]int64, 0, len(accounts))
	for _, account := range accounts {
		accountIDs = append(accountIDs, account.ID)
	}
	existing, err := sources.New(tx).Entries(ctx, userID, accountIDs, ids)
	if err != nil {
		return result, err
	}

	fresh := map[observedPositionKey][]model.Transaction{}
	changes := make(map[observedPositionKey]bool)
	recordChange := func(row model.Transaction) {
		key := observedPositionKey{row.AccountID, row.AssetID}
		changes[key] = true
		fresh[key] = append(fresh[key], row)
	}
	txRepo := repository.NewTransactionRepository(tx)
	deletedAt := time.Now().UTC()
	for key, cancel := range cancellations {
		if err := service.WithdrawProviderEvidence(tx, userID, []int64{key.AccountID}, key.ID); err != nil {
			return result, err
		}
		target, known := existing[key]
		if !known {
			// Plaid can report a cancellation before the original. Keep the
			// explicit target, so that a later page never books it.
			marker := cancel.row
			marker.SourceKey, marker.Digest, marker.Current, marker.Reason = key.ID, "no_original", true, "provider_cancelled_entry"
			if err := sources.New(tx).Save(ctx, &marker, sources.Saved{}); err != nil {
				return result, err
			}
			existing[key] = sources.Booked{Record: marker}
			continue
		}
		if target.Entry.ID == 0 {
			continue
		}
		cancel.bind(key.AccountID, &target.Entry)
		if target.Cash != nil {
			cancel.row.CashTransactionID = &target.Cash.ID
		}
		if supported, err := service.HasSupportingEvidence(tx, userID, target.Entry.ID); err != nil {
			return result, err
		} else if supported {
			continue
		}
		removed := false
		for _, row := range []*model.Transaction{&target.Entry, target.Cash} {
			if row == nil || row.DeletedAt.Valid {
				continue
			}
			if err := reverseInvestmentOpeningAbsorption(ctx, tx, userID, *row); err != nil {
				return result, err
			}
			if err := tx.WithContext(ctx).Model(&model.Transaction{}).Where("user_id = ? AND account_id = ? AND id = ?", userID, key.AccountID, row.ID).
				Updates(map[string]any{"deleted_at": deletedAt, "deleted_by": model.DeletedBySync, "caused_by_observation_id": nil}).Error; err != nil {
				return result, err
			}
			changes[observedPositionKey{row.AccountID, row.AssetID}] = true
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
	filer, err := service.LoadFiler(ctx, tx, userID, repository.AccountsWithHidden(userID))
	if err != nil {
		return result, err
	}
	book := func(row PlaidInvestmentTransaction, plan InvestmentPlan) error {
		primary, cashLeg := plan.legs()
		switch plan.Action {
		case ActionPair:
			for _, leg := range []*model.Transaction{plan.Security, plan.Cash} {
				leg.FillDescriptionClean()
				filer.Rule(leg).SetActions(leg)
			}
			if err := txRepo.CreateTradePair(ctx, plan.Security, plan.Cash); err != nil {
				return err
			}
			recordChange(*plan.Security)
			recordChange(*plan.Cash)
			result.PairedInserted++
		case ActionSingleCash, ActionSingleSecurity:
			entry := plan.Cash
			if plan.Action == ActionSingleSecurity {
				entry = plan.Security
				result.SecurityInserted++
			} else {
				result.CashInserted++
			}
			filer.File(entry, repository.BankCategory{Product: "investment", Kind: row.Type, Subtype: row.Subtype})
			if err := txRepo.Create(ctx, entry); err != nil {
				return err
			}
			recordChange(*entry)
		}
		if err := row.source.claim(ctx, tx, primary, cashLeg, ""); err != nil {
			return err
		}
		existing[sources.Key{AccountID: primary.AccountID, ID: row.PlaidTransactionID}] = sources.Booked{Record: row.source.row, Entry: *primary, Cash: cashLeg}
		return nil
	}
	type arrival struct {
		row  PlaidInvestmentTransaction
		plan InvestmentPlan
	}
	var shares, trades []service.ShareArrival
	var later, traded []arrival
	repeated := map[sources.Key]bool{}
	type trade struct{ account, security, day, units string }
	likeness := func(row PlaidInvestmentTransaction) trade {
		security := ""
		if row.PlaidSecurityID != nil {
			security = *row.PlaidSecurityID
		}
		return trade{row.PlaidAccountID, security, row.Date, row.Quantity.String()}
	}
	alike := map[trade]int{} // new trades of one day with the same units
	for _, row := range fetched.Transactions {
		if _, known := existing[sources.Key{AccountID: accounts[row.PlaidAccountID].ID, ID: row.PlaidTransactionID}]; !known {
			alike[likeness(row)]++
		}
	}
	for _, row := range fetched.Transactions {
		account, ok := accounts[row.PlaidAccountID]
		if !ok || strings.EqualFold(row.Type, "cancel") {
			continue
		}
		key := sources.Key{AccountID: account.ID, ID: row.PlaidTransactionID}
		if _, cancelled := cancellations[key]; cancelled {
			row.source.outcome(model.SourceCancelled, "provider_cancelled_entry")
			continue
		}
		if prior, ok := existing[key]; ok {
			if prior.Entry.ID == 0 {
				row.source.outcome(model.SourceCancelled, "provider_cancelled_entry")
				continue
			}
			row.source.bind(account.ID, &prior.Entry)
			if prior.Cash != nil {
				row.source.row.CashTransactionID = &prior.Cash.ID
			}
			if prior.Entry.DeletedAt.Valid {
				row.source.outcome(model.SourceIgnored, "linked_ledger_entry_deleted")
			} else {
				row.source.outcome(model.SourceBooked, "existing_ledger_entry")
			}
			continue
		}
		date, err := time.Parse(time.DateOnly, row.Date)
		if err != nil || row.PlaidTransactionID == "" {
			result.Failed++
			row.source.outcome(model.SourceFailed, "invalid_date_or_provider_id")
			continue
		}
		if date.Before(start) || date.After(end) {
			result.Skipped++
			row.source.outcome(model.SourceSkipped, "date_outside_history")
			continue
		}
		if reason := investmentImportSkip(row, account.Currency); reason != "" {
			result.Skipped++
			row.source.outcome(model.SourceSkipped, reason)
			continue
		}
		isTrade, securityTransfer := isInvestmentTrade(row), false
		if isInvestmentSecurityTransfer(row) {
			var reason string
			securityTransfer, reason = investmentTransferAsset(row, securities[*row.PlaidSecurityID])
			if reason != "" {
				result.Skipped++
				row.source.outcome(model.SourceSkipped, reason)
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
			row.source.outcome(model.SourceSkipped, "unresolved_security")
			continue
		}
		plan, err := MapInvestmentTransaction(row, userID, account.ID, account.PrimaryQuoteAssetID, assetID)
		if err != nil {
			result.Failed++
			reason := "mapping_failed"
			if isTrade && assetID == 0 {
				reason = "unresolved_security"
			}
			row.source.outcome(model.SourceFailed, reason)
			continue
		}
		primary, cashLeg := plan.legs()
		if primary == nil {
			result.Skipped++
			row.source.outcome(model.SourceSkipped, "no_ledger_effect")
			continue
		}
		if plan.Action == ActionSingleSecurity && securities[*row.PlaidSecurityID].stock() {
			if repeated[key] {
				row.source.outcome(model.SourceSkipped, sources.DuplicateAdded)
				continue
			}
			repeated[key] = true
			filer.AddStock(assetID)
			// The shares of a day can add up to what a file says.
			shares = append(shares, service.ShareArrival{Record: &row.source.row, Entry: primary})
			later = append(later, arrival{row, plan})
			continue
		}
		if held, err := service.ReviewProviderActivity(ctx, tx, &row.source.row, primary, cashLeg, nil, alike[likeness(row)] > 1); err != nil {
			return result, err
		} else if held != nil {
			if err := row.source.hold(ctx, tx, held); err != nil {
				return result, err
			}
			continue
		}
		if cashLeg != nil {
			if repeated[key] {
				row.source.outcome(model.SourceSkipped, sources.DuplicateAdded)
				continue
			}
			repeated[key] = true
			// An order can fill in parts that a file lists as one trade.
			trades = append(trades, service.ShareArrival{Record: &row.source.row, Entry: primary, Cash: cashLeg})
			traded = append(traded, arrival{row, plan})
			continue
		}
		if err := book(row, plan); err != nil {
			return result, err
		}
	}
	own, err := service.ReviewShareArrivals(ctx, tx, shares, func(i int, held *ingestion.ParsedRow) error {
		return later[i].row.source.hold(ctx, tx, held)
	})
	if err != nil {
		return result, err
	}
	for _, i := range own {
		if err := book(later[i].row, later[i].plan); err != nil {
			return result, err
		}
	}
	if own, err = service.ReviewTradeArrivals(ctx, tx, trades, func(i int, held *ingestion.ParsedRow) error {
		return traded[i].row.source.hold(ctx, tx, held)
	}); err != nil {
		return result, err
	}
	for _, i := range own {
		if err := book(traded[i].row, traded[i].plan); err != nil {
			return result, err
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
