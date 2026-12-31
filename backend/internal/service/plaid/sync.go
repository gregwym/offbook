package plaid

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/plaid/plaid-go/v40/plaid"

	"github.com/gregwym/offbook/backend/internal/apierror"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// SyncItem brings one connection up to date.
func (s *Service) SyncItem(ctx context.Context, userID int64, plaidItemID string) error {
	accounts, err := s.discoverAccounts(ctx, userID, plaidItemID)
	if err != nil {
		log.Printf("plaid sync: source=manual accounts=failed error=%s", syncErrorKind(err))
		return err
	}
	transactionsErr, holdingsErr, investmentErr := s.syncItemData(ctx, userID, plaidItemID, accounts, false, "manual")
	return errors.Join(transactionsErr, holdingsErr, investmentErr)
}

// RereadHistory reads everything the bank still has for an account again. It
// saves original records that are missing, books entries that are missing and
// applies corrections. Entries the owner changed or deleted stay so.
func (s *Service) RereadHistory(ctx context.Context, userID, accountID int64) error {
	if !s.Configured() || s.acctRepo == nil {
		return ErrSourceUnavailable
	}
	account, err := s.acctRepo.GetWithHidden(ctx, userID, accountID)
	if errors.Is(err, repository.ErrNotFound) || (err == nil && account.PlaidItemID == nil) {
		return ErrSourceUnavailable
	}
	if err != nil {
		return err
	}
	item, err := findItem(ctx, s.itemRepo, userID, *account.PlaidItemID)
	if errors.Is(err, ErrItemNotFound) || (err == nil && item.Status != "active") {
		return ErrSourceUnavailable
	}
	if err != nil {
		return err
	}
	if item.LastSyncStatus == "syncing" {
		return ErrSourceBusy
	}
	if err := s.itemRepo.ClearCursor(ctx, userID, item.ID); err != nil {
		return err
	}
	return s.SyncItem(ctx, userID, item.PlaidItemID)
}

// syncItemData imports entries first, then holdings, then trades. One of them
// failing does not stop the others.
func (s *Service) syncItemData(ctx context.Context, userID int64, plaidItemID string, accounts SyncAccountsResult, legacyHoldings bool, source string) (transactionsErr, holdingsErr, investmentErr error) {
	access := accounts.productAccess
	var transactions SyncTransactionsResult
	var holdings HoldingsReconcileResult
	var investments SyncInvestmentTransactionsResult
	var historyErr error
	diagnostic := transactionSyncLog{
		phase: "skipped", status: "unavailable",
		discoveredCreditAccounts: len(accounts.creditAccountIDs), creditAccountIDs: accounts.creditAccountIDs,
	}
	if accounts.syncsBankTransactions() {
		daysRequested := 0
		if !slices.Contains(access.Products, LinkTransactions) && !access.unknown() {
			daysRequested = plaidMaxTransactionHistoryDays
		}
		transactions, transactionsErr = s.syncTransactions(ctx, userID, plaidItemID, daysRequested, &diagnostic, accounts.reportedCash)
	}
	if accounts.syncsHoldings() || legacyHoldings {
		diagnostic.holdingsAttempted = true
		// Keep the bank failure or partial-sync status while saving positions.
		holdings, holdingsErr = s.syncHoldings(ctx, userID, plaidItemID, accounts.portfoliosNeedingHoldings, len(accounts.investmentAccountIDs) > 0, transactionsErr == nil && transactions.Failed == 0)
	}
	diagnostic.write(source, s.creditTransactionsPresent(ctx, userID, diagnostic.creditAccountIDs),
		s.unresolvedSyncErrors(ctx, userID, accounts), transactionsErr, holdingsErr)
	if len(accounts.investmentAccountIDs) > 0 && !isReauthRequired(transactionsErr) && !isReauthRequired(holdingsErr) {
		investments, historyErr = s.syncInvestmentTransactions(ctx, accounts, holdings)
		kind := syncErrorKind(historyErr)
		log.Printf("plaid investment sync: source=%s status=%s pairs=%d cash=%d security=%d cancelled=%d skipped=%d failed=%d",
			source, kind, investments.PairedInserted, investments.CashInserted, investments.SecurityInserted, investments.Cancelled, investments.Skipped, investments.Failed)
		if kind != "product_not_ready" {
			investmentErr = historyErr
		}
		if investmentErr != nil && (isReauthRequired(investmentErr) ||
			(transactionsErr == nil && holdingsErr == nil && transactions.Failed == 0)) {
			s.recordSyncFailure(context.WithoutCancel(ctx), accounts.investmentItem, investmentErr)
		}
	}
	// Wait for all products before clearing a previous sign-in reminder.
	// A working login can still have rejected rows or pending history.
	attempted := accounts.syncsBankTransactions() || accounts.syncsHoldings() || legacyHoldings || len(accounts.investmentAccountIDs) > 0
	if attempted && transactionsErr == nil && holdingsErr == nil && investmentErr == nil {
		var completedAt *time.Time
		if syncCompleted(attempted, transactions, transactionsErr, holdings, holdingsErr, investments, historyErr) {
			now := s.nowUTC()
			completedAt = &now
		}
		if err := s.itemRepo.RecordSyncRecovery(context.WithoutCancel(ctx), userID, accounts.itemID, completedAt); err != nil {
			log.Printf("plaid sync: source=%s record_sync_recovery=failed error=%s", source, syncErrorKind(err))
		}
	}
	return transactionsErr, holdingsErr, investmentErr
}

// syncCompleted reports whether a sync round finished every attempted data
// step without errors and without partially failing rows or skipped holdings.
func syncCompleted(attempted bool, transactions SyncTransactionsResult, transactionsErr error, holdings HoldingsReconcileResult, holdingsErr error, investments SyncInvestmentTransactionsResult, investmentErr error) bool {
	return attempted &&
		transactionsErr == nil && transactions.Failed == 0 &&
		holdingsErr == nil && holdings.skipped == 0 &&
		investmentErr == nil && investments.Failed == 0 && investments.holdingsSkipped == 0
}

// recordSyncFailure shows a failure on the connection and alerts the owner
// once per outage.
func (s *Service) recordSyncFailure(ctx context.Context, item *model.PlaidItem, err error) {
	message := safeSyncErrorMessage(err)
	status := "error"
	if isReauthRequired(err) {
		status = "reauth_required"
	}
	_ = s.itemRepo.UpdateSyncStatus(ctx, item.UserID, item.ID, status, &message)
	if status == "reauth_required" {
		// The alert follows the connection's pause and reminder delay. A
		// delayed reminder is sent by a later scheduled pass.
		s.notifyReauthReminderIfDue(ctx, item.UserID, item.ID)
		return
	}
	// An alert leaves Offbook, so it carries only what Plaid reported. Other
	// errors can quote the owner's records.
	detail, ok := plaidErrorMessage(err)
	if !ok {
		detail = "Open the connection in Offbook to see what went wrong."
	}
	if item.LastSyncStatus != status && !s.continuingSyncError {
		s.notify(ctx, "Bank sync failed: "+connectionName(item), detail)
	}
}

// connectionName is different for two connections to one bank, because alerts
// with the same subject are sent only once in a while.
func connectionName(item *model.PlaidItem) string {
	if item.InstitutionName == nil {
		return fmt.Sprintf("connection %d", item.ID)
	}
	return fmt.Sprintf("%s (connection %d)", *item.InstitutionName, item.ID)
}

// notify never lets a broken alert affect the sync itself.
func (s *Service) notify(ctx context.Context, subject, detail string) {
	if s.notifier == nil {
		return
	}
	defer func() { _ = recover() }()
	s.notifier.Notify(ctx, subject, detail)
}

// reauthErrorCodes are the Plaid errors only a new sign-in can clear. See #364.
var reauthErrorCodes = map[string]bool{
	"ITEM_LOGIN_REQUIRED": true,
	"PENDING_EXPIRATION":  true,
}

func isReauthRequired(err error) bool {
	for cur := err; cur != nil; cur = errors.Unwrap(cur) {
		if pe, convErr := plaid.ToPlaidError(cur); convErr == nil {
			return reauthErrorCodes[pe.ErrorCode]
		}
	}
	return false
}

// requestIDPattern matches Plaid's request IDs, which mean nothing to the
// owner.
var requestIDPattern = regexp.MustCompile(`(?i)(?:[, ]?\brequest_id\b\s*[:=]\s*"?[A-Za-z0-9_-]+"?)`)

// safeSyncErrorMessage turns an error into what the owner sees: Plaid's code
// and message when it sent them, our own text otherwise.
func safeSyncErrorMessage(err error) string {
	if message, ok := plaidErrorMessage(err); ok {
		return message
	}
	return capErrorMessage(requestIDPattern.ReplaceAllString(apierror.PublicMessage(err), ""))
}

// plaidErrorMessage reports the code Plaid returned, with its explanation when
// there is one.
func plaidErrorMessage(err error) (string, bool) {
	for cur := err; cur != nil; cur = errors.Unwrap(cur) {
		pe, convErr := plaid.ToPlaidError(cur)
		if convErr != nil {
			continue
		}
		if text := pe.DisplayMessage.Get(); text != nil && strings.TrimSpace(*text) != "" {
			return capErrorMessage(pe.ErrorCode + ": " + strings.TrimSpace(*text)), true
		}
		return capErrorMessage(pe.ErrorCode), true
	}
	return "", false
}

func capErrorMessage(s string) string {
	s = strings.TrimSpace(s)
	const limit = 500
	if len(s) > limit {
		s = s[:limit] + "…"
	}
	return s
}
