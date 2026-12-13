package plaid

import (
	"errors"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

type transactionLink struct {
	ID            int64           `json:"id"`
	UserID        int64           `json:"-"`
	AccountLinkID int64           `json:"-"`
	ExternalID    string          `json:"-"`
	TransactionID *int64          `json:"-"`
	CanonicalID   *string         `json:"-"`
	ConfirmedNew  bool            `json:"-"`
	Date          string          `json:"date"`
	Description   string          `json:"description"`
	Amount        decimal.Decimal `json:"amount"`
}

func (transactionLink) TableName() string { return "plaid_transaction_links" }

type historyEntry struct {
	account     string
	id          string
	relatedID   string
	date        string
	description string
	amount      decimal.Decimal
}

type itemHistory struct {
	accounts map[string]accountLink
	aliases  map[string]map[string]string
}

func loadItemHistory(tx *gorm.DB, userID, itemID int64) (itemHistory, error) {
	var accounts []accountLink
	err := tx.Where("user_id = ? AND plaid_item_id = ?", userID, itemID).Find(&accounts).Error
	state := itemHistory{accounts: make(map[string]accountLink, len(accounts)), aliases: make(map[string]map[string]string)}
	for _, link := range accounts {
		state.accounts[link.ExternalID] = link
		if !link.Retired && link.AccountID == nil && !link.ConfirmedNew {
			if err == nil {
				err = ErrRelinkReview
			}
		}
	}
	return state, err
}

func (h itemHistory) canonical(account, id string) string {
	if linked, found := h.aliases[account][id]; found {
		return linked
	}
	return id
}

func (h itemHistory) inputID(id string) string {
	for _, aliases := range h.aliases {
		if canonical, ok := aliases[id]; ok {
			return canonical
		}
	}
	return id
}

// An unchanged provider ID or an explicit provider/user reference is
// evidence. Matching descriptions, amounts or dates are only review hints.
func (h itemHistory) check(tx *gorm.DB, entries []historyEntry, complete, portfolios bool) (bool, error) {
	byAccount := make(map[string][]historyEntry)
	for _, entry := range entries {
		byAccount[entry.account] = append(byAccount[entry.account], entry)
	}
	var verified []int64
	var incomplete, overlap bool
	for externalID, account := range h.accounts {
		if account.Retired || account.RelinkedAt == nil || account.AccountID == nil {
			continue
		}
		if model.IsPortfolioAccountType(account.AccountType) != portfolios {
			continue
		}
		var decisions []transactionLink
		if err := tx.Where("user_id = ? AND account_link_id = ?", account.UserID, account.ID).Find(&decisions).Error; err != nil {
			return false, err
		}
		byID := make(map[string]transactionLink, len(decisions))
		aliases := make(map[string]string, len(decisions))
		for _, d := range decisions {
			byID[d.ExternalID] = d
			if d.CanonicalID != nil {
				aliases[d.ExternalID] = *d.CanonicalID
			}
		}
		h.aliases[externalID] = aliases
		if account.HistoryVerified {
			continue
		}

		// A provider-removed entry can identify a replay, but the new
		// history will normally omit it. User-deleted entries may still be
		// live upstream, and still need a match to preserve the deletion.
		var oldIDs []struct {
			PlaidTransactionID string
			Required           bool
		}
		if err := tx.Unscoped().Model(&model.Transaction{}).
			Select("plaid_transaction_id, bool_or(deleted_at IS NULL OR deleted_by IS DISTINCT FROM ?) AS required", model.DeletedBySync).
			Where("user_id = ? AND account_id = ? AND source = 'plaid' AND created_at <= ? AND plaid_transaction_id IS NOT NULL AND plaid_transaction_id NOT LIKE '%:cash'",
				account.UserID, *account.AccountID, account.RelinkedAt).
			Group("plaid_transaction_id").Scan(&oldIDs).Error; err != nil {
			return false, err
		}
		prior := make(map[string]bool, len(oldIDs))
		for _, row := range oldIDs {
			prior[row.PlaidTransactionID] = !row.Required
		}
		known := make(map[string]bool)
		snapshot := byAccount[externalID]
		canonicalInput := make(map[string]string)
		for _, entry := range snapshot {
			if entry.id == "" {
				continue
			}
			id := h.canonical(externalID, entry.id)
			if other, taken := canonicalInput[id]; taken && other != entry.id {
				return false, errors.New("two Plaid records claim the same ledger entry; history remains pending")
			}
			canonicalInput[id] = entry.id
			for _, candidate := range []string{id, h.canonical(externalID, entry.relatedID)} {
				if _, found := prior[candidate]; found {
					prior[candidate] = true
					known[entry.id] = true
				}
			}
		}
		covered := true
		for _, found := range prior {
			covered = covered && found
		}
		if covered && complete {
			verified = append(verified, account.ID)
			continue
		}
		incomplete = true
		for _, entry := range snapshot {
			d := byID[entry.id]
			if entry.id == "" || known[entry.id] || d.ConfirmedNew || d.TransactionID != nil {
				continue
			}
			if _, err := time.Parse(time.DateOnly, entry.date); err != nil {
				continue // the existing importer handles invalid dates
			}
			overlap = true
			draft := transactionLink{
				UserID: account.UserID, AccountLinkID: account.ID, ExternalID: entry.id,
				Date: entry.date, Description: entry.description, Amount: entry.amount,
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "account_link_id"}, {Name: "external_id"}},
				DoUpdates: clause.AssignmentColumns([]string{"date", "description", "amount"}),
			}).Create(&draft).Error; err != nil {
				return false, err
			}
		}
	}
	switch {
	case overlap:
		return true, nil
	case incomplete:
		return false, errRelinkLoading
	case len(verified) != 0:
		return false, tx.Model(&accountLink{}).Where("id IN ?", verified).Update("history_verified", true).Error
	default:
		return false, nil
	}
}

// Keep the shared cursor until the provider can identify the overlap.
func pendingHistory(tx *gorm.DB, item *model.PlaidItem) error {
	message := "Some history overlaps existing entries. Offbook will check again on the next sync."
	return repository.NewPlaidItemRepository(tx).UpdateSyncStatus(tx.Statement.Context, item.UserID, item.ID, "ok_with_errors", &message)
}

var errRelinkLoading = errors.New("transaction history is still loading from Plaid; sync again in Linked Institutions")

func (h itemHistory) awaitingHistory(portfolios bool) bool {
	for _, link := range h.accounts {
		if !link.Retired && link.RelinkedAt != nil && !link.HistoryVerified && model.IsPortfolioAccountType(link.AccountType) == portfolios {
			return true
		}
	}
	return false
}

func (h itemHistory) bankRemovals(rows []RemovedPlaidTransaction) []RemovedPlaidTransaction {
	active := rows[:0]
	for _, row := range rows {
		if row.PlaidAccountID == "" {
			row.PlaidTransactionID = h.inputID(row.PlaidTransactionID)
		} else {
			if h.accounts[row.PlaidAccountID].Retired {
				continue
			}
			row.PlaidTransactionID = h.canonical(row.PlaidAccountID, row.PlaidTransactionID)
		}
		active = append(active, row)
	}
	return active
}

func (h itemHistory) bankRows(rows []PlaidTransaction) []PlaidTransaction {
	active := rows[:0]
	for _, row := range rows {
		if h.accounts[row.PlaidAccountID].Retired {
			continue
		}
		row.PlaidTransactionID = h.canonical(row.PlaidAccountID, row.PlaidTransactionID)
		row.PendingTransactionID = h.canonical(row.PlaidAccountID, row.PendingTransactionID)
		active = append(active, row)
	}
	return active
}
