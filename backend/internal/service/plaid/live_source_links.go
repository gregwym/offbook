package plaid

import (
	"errors"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

type liveBindings struct {
	db              *gorm.DB
	userID          int64
	itemID          int64
	accountID       int64
	externalAccount string
}

func (b liveBindings) date(product, id string) (time.Time, error) {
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
	var row model.Transaction
	err = b.db.Unscoped().Select("transaction_date").
		Where("user_id = ? AND account_id = ? AND plaid_transaction_id IN ?", b.userID, b.accountID, []string{id, id + ":cash"}).
		Order("transaction_date, id").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return time.Time{}, ErrSourceDates
	}
	return row.TransactionDate, err
}

func (b liveBindings) ledgerIDs(id string, investment bool) ([]int64, error) {
	out := []int64{}
	if id == "" {
		return out, nil
	}
	ids := []string{id}
	if investment {
		ids = append(ids, id+":cash")
	}
	err := b.db.Model(&model.Transaction{}).
		Where("user_id = ? AND account_id = ? AND plaid_transaction_id IN ?", b.userID, b.accountID, ids).
		Order("id").Pluck("id", &out).Error
	return out, err
}
