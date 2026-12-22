package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
)

// AccountIdentity returns an account's identity details, all empty when none
// were saved. The caller checks who owns the account.
func AccountIdentity(ctx context.Context, db *gorm.DB, accountID int64) (model.AccountIdentity, error) {
	out := model.AccountIdentity{AccountID: accountID}
	err := db.WithContext(logging.WithPrivateLogs(ctx)).Where("account_id = ?", accountID).Take(&out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, nil
	}
	return out, err
}

// SaveAccountIdentity replaces the named columns, or all of them when none are
// named, and leaves the others as they are.
func SaveAccountIdentity(ctx context.Context, db *gorm.DB, identity model.AccountIdentity, columns ...string) error {
	if len(columns) == 0 {
		columns = []string{"holder_name", "account_number", "routing_number", "address"}
	}
	return db.WithContext(logging.WithPrivateLogs(ctx)).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "account_id"}},
		DoUpdates: clause.AssignmentColumns(append(columns, "updated_at")),
	}).Create(&identity).Error
}
