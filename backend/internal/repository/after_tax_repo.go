package repository

import (
	"context"
	"errors"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

// TaxSettings returns the person's saved settings, or nil when none exist yet.
func (r *DashboardRepository) TaxSettings(ctx context.Context, userID int64) (*model.UserSettings, error) {
	row, err := NewUserSettingsRepository(r.db).Get(ctx, userID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	return row, err
}

// TransactionBrief is the small amount of a ledger row the after-tax detail
// needs to send the owner to the row that has no cost (#1261).
type TransactionBrief struct {
	ID              int64
	AccountID       int64
	AssetID         int64
	Amount          decimal.Decimal
	Description     *string
	TransactionDate time.Time
}

// TransactionBriefs reads the named rows of one person in date order.
func (r *DashboardRepository) TransactionBriefs(ctx context.Context, userID int64, ids []int64) ([]TransactionBrief, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var rows []TransactionBrief
	err := r.db.WithContext(ctx).
		Table("transactions").
		Select("id, account_id, asset_id, amount, description, transaction_date").
		Where("user_id = ? AND deleted_at IS NULL AND id IN ?", userID, ids).
		Order("transaction_date ASC, id ASC").
		Scan(&rows).Error
	return rows, err
}
