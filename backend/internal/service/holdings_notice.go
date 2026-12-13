package service

import (
	"fmt"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
)

const holdingsPrefix = "Holdings not updated for account #"
const oldHoldingsError = "Some investment balances could not be verified. Retry sync in Linked Institutions."

// Keep the existing free-text sync message readable, one line per skipped asset.
// Only the owner's account view receives details for its own local account.
func HoldingNoticeLine(accountID int64, symbol, reason string, previous time.Time) string {
	symbol = strings.Join(strings.Fields(symbol), " ")
	text := fmt.Sprintf("%s%d: %s: %s.", holdingsPrefix, accountID, symbol, reason)
	if !previous.IsZero() {
		text += " Last verified " + previous.UTC().Format("2006-01-02 15:04 UTC") + "."
	}
	return text
}

// HoldingsNotice returns the connection summary (nil account) or the affected
// account's lines. An empty notice with true means this account was unaffected.
func HoldingsNotice(item *model.PlaidItem, account *model.Account) (string, bool) {
	if item.LastSyncStatus != "ok_with_errors" || item.LastSyncError == nil {
		return "", false
	}
	message := *item.LastSyncError
	if message == oldHoldingsError {
		if account != nil && !model.IsPortfolioAccountType(account.AccountType) {
			return "", true
		}
		return "Some holdings on this connection were not updated. The earlier sync did not record which ones.", true
	}
	if !strings.HasPrefix(message, holdingsPrefix) {
		return "", false
	}
	if account == nil {
		return "Some holdings were not updated. See the affected portfolio in Accounts for details.", true
	}
	prefix := fmt.Sprintf("%s%d: ", holdingsPrefix, account.ID)
	var lines []string
	for line := range strings.SplitSeq(message, "\n") {
		if detail, ok := strings.CutPrefix(line, prefix); ok {
			lines = append(lines, detail)
		}
	}
	if len(lines) == 0 {
		return "", true
	}
	return "These holdings were not updated. Quantities shown come from your ledger.\n" + strings.Join(lines, "\n"), true
}
