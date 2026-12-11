package plaid

import (
	"context"
	"errors"
	"log"
	"slices"
	"strconv"

	"github.com/plaid/plaid-go/v40/plaid"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
)

type transactionSyncLog struct {
	discoveredCreditAccounts int
	creditAccountIDs         []string
	phase, status            string
	hadCursor                bool
	hasCursor                bool
	received                 int
	creditReceived           int
	creditImported           int64
	mappingFailed            int
	validationFailed         int
	storageFailed            int
	holdingsAttempted        bool
}

func (d *transactionSyncLog) observe(page SyncTransactionsPage) {
	switch page.UpdateStatus {
	case plaid.TRANSACTIONSUPDATESTATUS_NOT_READY:
		d.status = "not_ready"
	case plaid.TRANSACTIONSUPDATESTATUS_INITIAL_UPDATE_COMPLETE:
		d.status = "initial_update_complete"
	case plaid.TRANSACTIONSUPDATESTATUS_HISTORICAL_UPDATE_COMPLETE:
		d.status = "historical_update_complete"
	default:
		d.status = "unknown"
	}
	d.hasCursor = page.NextCursor != ""
	d.received += len(page.Added) + len(page.Modified)
	for _, id := range page.creditAccountIDs {
		if !slices.Contains(d.creditAccountIDs, id) {
			d.creditAccountIDs = append(d.creditAccountIDs, id)
		}
	}
	for _, rows := range [][]PlaidTransaction{page.Added, page.Modified} {
		for _, row := range rows {
			if slices.Contains(d.creditAccountIDs, row.PlaidAccountID) {
				d.creditReceived++
			}
		}
	}
}

func (d *transactionSyncLog) imported(row PlaidTransaction, count int64) {
	if slices.Contains(d.creditAccountIDs, row.PlaidAccountID) {
		d.creditImported += count
	}
}

func (d *transactionSyncLog) rowFailed(code string) {
	switch code {
	case model.PlaidSyncErrorCodeMapping:
		d.mappingFailed++
	case model.PlaidSyncErrorCodeValidation:
		d.validationFailed++
	default:
		d.storageFailed++
	}
}

func (d *transactionSyncLog) write(source, creditPresent, unresolved string, transactionsErr, holdingsErr error) {
	log.Printf("plaid sync: source=%s credit_accounts=%d transactions=%s provider_status=%s had_cursor=%t has_cursor=%t received=%d credit_received=%d credit_imported=%d credit_present=%s unresolved=%s mapping_failed=%d validation_failed=%d storage_failed=%d transactions_error=%s holdings_attempted=%t holdings_error=%s",
		source, d.discoveredCreditAccounts, d.phase, d.status, d.hadCursor, d.hasCursor, d.received, d.creditReceived, d.creditImported,
		creditPresent, unresolved, d.mappingFailed, d.validationFailed, d.storageFailed, syncErrorKind(transactionsErr), d.holdingsAttempted, syncErrorKind(holdingsErr))
}

func (s *Service) unresolvedSyncErrors(ctx context.Context, userID int64, accounts SyncAccountsResult) string {
	if len(accounts.creditAccountIDs) == 0 || s.syncErrRepo == nil {
		return "unavailable"
	}
	n, err := s.syncErrRepo.CountUnresolvedByItem(logging.WithPrivateLogs(ctx), userID, accounts.itemID)
	if err != nil {
		return "unknown"
	}
	return strconv.FormatInt(n, 10)
}

// Incremental responses can be empty even when Plaid rows are already in
// the ledger. Balance anchors do not have a Plaid transaction ID.
func (s *Service) creditTransactionsPresent(ctx context.Context, userID int64, creditIDs []string) string {
	if len(creditIDs) == 0 {
		return "no_credit_accounts"
	}
	var present bool
	err := s.db.WithContext(logging.WithPrivateLogs(ctx)).Raw(`
		SELECT EXISTS (
			SELECT 1 FROM transactions t JOIN accounts a ON a.id = t.account_id
			WHERE t.user_id = ? AND a.user_id = ? AND a.plaid_account_id IN ?
				AND t.plaid_transaction_id IS NOT NULL AND t.deleted_at IS NULL
		)`, userID, userID, creditIDs).Scan(&present).Error
	if err != nil {
		return "unknown"
	}
	if present {
		return "yes"
	}
	return "no"
}

func syncErrorKind(err error) string {
	switch {
	case err == nil:
		return "none"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "interrupted"
	case errors.Is(err, ErrNotConfigured):
		return "not_configured"
	case errors.Is(err, ErrItemNotFound):
		return "item_not_found"
	case errors.Is(err, errInvestmentAssetConflict):
		return "investment_asset_conflict"
	case isReauthRequired(err):
		return "reauth_required"
	}
	for current := err; current != nil; current = errors.Unwrap(current) {
		if details, parseErr := plaid.ToPlaidError(current); parseErr == nil {
			switch details.GetErrorCode() {
			case "PRODUCT_NOT_READY":
				return "product_not_ready"
			case "PRODUCT_NOT_ENABLED":
				return "product_not_enabled"
			default:
				return "provider_error"
			}
		}
	}
	return "operation_failed"
}
