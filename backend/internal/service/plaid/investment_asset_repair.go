package plaid

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

func repairLegacyCryptoHolding(ctx context.Context, tx *gorm.DB, assets repository.AssetRepository, userID, accountID, assetID int64, uniqueSecurity bool) error {
	legacy, err := assets.GetByID(ctx, assetID)
	if err != nil || legacy.Kind != model.AssetKindFiat {
		return err
	}
	if !uniqueSecurity {
		return errInvestmentAssetConflict
	}

	// A savepoint lets a collision preserve both asset rows while other
	// holdings in this sync can still be reconciled.
	err = tx.WithContext(ctx).Transaction(func(repair *gorm.DB) error {
		var rows []model.Asset
		if err := repair.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("symbol = ? AND kind IN ?", legacy.Symbol, []string{model.AssetKindFiat, model.AssetKindCrypto}).
			Order("id").Find(&rows).Error; err != nil {
			return err
		}
		var duplicateID int64
		for _, row := range rows {
			if row.Kind == model.AssetKindCrypto {
				if row.ID == legacy.ID {
					return nil // Another sync already corrected the same identity.
				}
				duplicateID = row.ID
			}
		}
		canRepair, err := ownsLegacyCryptoHolding(repair, userID, accountID, legacy.ID)
		if err != nil {
			return err
		}
		if !canRepair {
			return errInvestmentAssetConflict
		}
		if duplicateID != 0 {
			// All asset references use immediate foreign keys. PostgreSQL
			// rejects this deletion if any ledger, price, or other row uses it.
			if err := repair.Delete(&model.Asset{}, duplicateID).Error; err != nil {
				return err
			}
		}
		result := repair.Model(legacy).Where("kind = ?", model.AssetKindFiat).Update("kind", model.AssetKindCrypto)
		if result.Error == nil && result.RowsAffected != 1 {
			return errInvestmentAssetConflict
		}
		return result.Error
	})
	var constraint *pgconn.PgError
	if errors.As(err, &constraint) && (constraint.Code == "23503" || constraint.Code == "23505") {
		return errInvestmentAssetConflict
	}
	return err
}

func ownsLegacyCryptoHolding(tx *gorm.DB, userID, accountID, assetID int64) (bool, error) {
	var safe bool
	err := tx.Raw(`
		SELECT EXISTS (
			SELECT 1 FROM positions
			WHERE asset_id = @asset AND user_id = @user AND account_id = @account AND deleted_at IS NULL
		) AND NOT EXISTS (
			SELECT 1 FROM users WHERE primary_currency_asset_id = @asset
			UNION ALL SELECT 1 FROM accounts WHERE primary_quote_asset_id = @asset
			UNION ALL SELECT 1 FROM assets WHERE quote_currency_asset_id = @asset
			UNION ALL SELECT 1 FROM prices WHERE quote_asset_id = @asset
			UNION ALL SELECT 1 FROM categorization_rules WHERE asset_id = @asset
			UNION ALL SELECT 1 FROM positions WHERE asset_id = @asset AND (user_id, account_id) <> (@user, @account)
			UNION ALL SELECT 1 FROM account_balance_observations
			WHERE asset_id = @asset AND ((user_id, account_id) <> (@user, @account) OR source <> 'plaid')
			UNION ALL SELECT 1 FROM transactions AS t
			LEFT JOIN account_balance_observations AS b ON b.id = t.caused_by_observation_id
			WHERE t.asset_id = @asset AND (
				(t.user_id, t.account_id) <> (@user, @account) OR NOT COALESCE(
					(t.source = 'plaid' AND (
						(t.kind = 'trade_leg' AND t.external_id = t.plaid_transaction_id || ':sec') OR
						(t.kind = 'flow' AND t.external_id = t.plaid_transaction_id)
					))
					OR (t.source = 'system' AND b.source = 'plaid' AND (b.user_id, b.account_id, b.asset_id) = (@user, @account, @asset)),
					false
				)
			)
		)`, map[string]any{"user": userID, "account": accountID, "asset": assetID}).Scan(&safe).Error
	return safe, err
}
