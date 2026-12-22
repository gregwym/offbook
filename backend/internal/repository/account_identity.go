package repository

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// AccountIdentity returns an account's identity details, all empty when none
// were saved. The caller checks who owns the account.
func AccountIdentity(ctx context.Context, db *gorm.DB, accountID int64) (model.AccountIdentity, error) {
	out := model.AccountIdentity{AccountID: accountID}
	err := db.WithContext(ctx).Where("account_id = ?", accountID).Take(&out).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return out, nil
	}
	return out, err
}

// SaveAccountIdentity saves the changed fields and leaves the others as they
// are.
func SaveAccountIdentity(ctx context.Context, db *gorm.DB, accountID int64, changes model.AccountIdentityChanges) error {
	row := model.AccountIdentity{AccountID: accountID}
	columns := []string{"updated_at"}
	for _, field := range []struct {
		column   string
		new, row *string
	}{
		{"holder_name", changes.HolderName, &row.HolderName},
		{"account_number", changes.AccountNumber, &row.AccountNumber},
		{"routing_number", changes.RoutingNumber, &row.RoutingNumber},
		{"address", changes.Address, &row.Address},
	} {
		if field.new != nil {
			*field.row = strings.TrimSpace(*field.new)
			columns = append(columns, field.column)
		}
	}
	return db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "account_id"}},
		DoUpdates: clause.AssignmentColumns(columns),
	}).Create(&row).Error
}
