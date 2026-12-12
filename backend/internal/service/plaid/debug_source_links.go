package plaid

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

type debugSourceBindings struct {
	db              *gorm.DB
	userID          int64
	itemID          int64
	accountID       int64
	externalAccount string
}

func (b debugSourceBindings) alias(id string) (*transactionLink, error) {
	var row transactionLink
	err := b.db.Model(&transactionLink{}).Select("plaid_transaction_links.*").
		Joins("JOIN plaid_account_links a ON a.id = account_link_id AND a.user_id = plaid_transaction_links.user_id").
		Where("a.user_id = ? AND a.account_id = ? AND a.plaid_item_id = ? AND a.external_id = ? AND NOT a.retired AND plaid_transaction_links.external_id = ?",
			b.userID, b.accountID, b.itemID, b.externalAccount, id).
		Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}

func (b debugSourceBindings) date(product, id string) (time.Time, error) {
	var saved plaidsource.Row
	err := b.db.Select("booked_date").
		Where("user_id = ? AND plaid_item_id = ? AND account_id = ? AND provider_account_id = ? AND product = ? AND provider_id = ? AND booked_date <> ''",
			b.userID, b.itemID, b.accountID, b.externalAccount, product, id).
		Order("last_seen_at DESC, id DESC").Take(&saved).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return time.Time{}, err
	}
	if day, err := time.Parse(time.DateOnly, saved.BookedDate); err == nil {
		return day, nil
	}
	alias, err := b.alias(id)
	if err != nil {
		return time.Time{}, err
	}
	if alias != nil {
		if day, err := time.Parse(time.DateOnly, alias.Date); err == nil {
			return day, nil
		}
	}
	var row model.Transaction
	err = b.db.Unscoped().Select("transaction_date").
		Where("user_id = ? AND account_id = ? AND plaid_transaction_id IN ?", b.userID, b.accountID, []string{id, id + ":cash"}).
		Order("transaction_date, id").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return time.Time{}, ErrDebugSourceDates
	}
	return row.TransactionDate, err
}

func (b debugSourceBindings) ledgerIDs(id string, investment bool) ([]int64, error) {
	out := []int64{}
	if id == "" {
		return out, nil
	}
	alias, err := b.alias(id)
	if err != nil {
		return nil, err
	}
	ids := []string{id}
	if alias != nil && alias.CanonicalID != nil {
		ids = append(ids, *alias.CanonicalID)
	}
	if investment {
		for _, id := range ids {
			ids = append(ids, id+":cash")
		}
	}
	rows := b.db.Model(&model.Transaction{}).
		Where("user_id = ? AND account_id = ?", b.userID, b.accountID).
		Where("plaid_transaction_id IN ?", ids)
	if alias != nil && alias.TransactionID != nil {
		// Keep the owner and account predicates outside the OR.
		rows = b.db.Model(&model.Transaction{}).
			Where("user_id = ? AND account_id = ?", b.userID, b.accountID).
			Where("(plaid_transaction_id IN ? OR id = ?)", ids, *alias.TransactionID)
	}
	err = rows.Order("id").Pluck("id", &out).Error
	return out, err
}
