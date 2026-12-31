package plaid

import (
	"context"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
)

type liveBindings struct {
	db              *gorm.DB
	userID          int64
	itemID          int64
	accountID       int64
	externalAccount string
}

func (b liveBindings) date(product, id string) (time.Time, error) {
	var days []string
	if err := b.db.Model(&model.SourceRecord{}).
		Where("user_id = ? AND account_id = ? AND product = ? AND source_key = ? AND booked_date <> ''", b.userID, b.accountID, product, id).
		Where("(plaid_item_id = ? AND provider_account_id = ? OR current)", b.itemID, b.externalAccount).
		Order("last_seen_at DESC, id DESC").Limit(1).Pluck("booked_date", &days).Error; err != nil {
		return time.Time{}, err
	}
	if len(days) == 0 {
		return time.Time{}, ErrSourceDates
	}
	return time.Parse(time.DateOnly, days[0])
}

// ledgerIDs returns the live entries behind each bank ID, both sides of a
// trade. An ID without an entry has an empty list.
func (b liveBindings) ledgerIDs(ctx context.Context, ids []string) (map[string][]int64, error) {
	found, err := sources.New(b.db).Entries(ctx, b.userID, []int64{b.accountID}, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]int64, len(ids))
	for _, id := range ids {
		entries := []int64{}
		booked := found[sources.Key{AccountID: b.accountID, ID: id}]
		for _, entry := range []*model.Transaction{&booked.Entry, booked.Cash} {
			if entry != nil && entry.ID != 0 && !entry.DeletedAt.Valid {
				entries = append(entries, entry.ID)
			}
		}
		slices.Sort(entries)
		out[id] = entries
	}
	return out, nil
}
