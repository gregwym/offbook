package plaid

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

var errInvestmentAssetConflict = errors.New("investment asset classification conflicts with existing account history")

type investmentSecurityKey struct {
	accountID  string
	securityID string
}

// Resolve identity within the ledger transaction. The old import could use a
// fiat ID for crypto. Reuse it when Plaid already booked this security there,
// so this version can sync a ledger both before and after a kind correction.
func resolveInvestmentAsset(ctx context.Context, tx *gorm.DB, assets repository.AssetRepository, userID int64, account accountRef, security PlaidSecurity) (int64, error) {
	symbol := SecuritySymbol(security)
	if symbol == "" {
		return 0, nil
	}
	kind := SecurityKind(security.Type, security.IsCashEquivalent)
	if kind == model.AssetKindCrypto {
		legacy, err := assets.GetBySymbolKind(ctx, symbol, model.AssetKindFiat)
		if err != nil && !errors.Is(err, repository.ErrNotFound) {
			return 0, err
		}
		if legacy != nil {
			id, err := legacyInvestmentAsset(ctx, tx, assets, userID, account, legacy)
			if err != nil || id != 0 {
				return id, err
			}
		}
	}
	name := security.Name
	if name == "" {
		name = symbol
	}
	asset, err := assets.EnsureBySymbolKind(ctx, symbol, kind, name)
	if err != nil {
		return 0, err
	}
	return asset.ID, nil
}

func legacyInvestmentAsset(ctx context.Context, tx *gorm.DB, assets repository.AssetRepository, userID int64, account accountRef, legacy *model.Asset) (int64, error) {
	if legacy.ID == account.AssetID {
		return 0, errInvestmentAssetConflict
	}
	history, err := readInvestmentAssetHistory(ctx, tx, userID, account.ID, legacy.ID)
	if err != nil || !history.Referenced {
		return 0, err
	}
	if !history.ImportedByPlaid {
		return 0, errInvestmentAssetConflict
	}
	crypto, err := assets.GetBySymbolKind(ctx, legacy.Symbol, model.AssetKindCrypto)
	if errors.Is(err, repository.ErrNotFound) {
		return legacy.ID, nil
	}
	if err != nil {
		return 0, err
	}
	history, err = readInvestmentAssetHistory(ctx, tx, userID, account.ID, crypto.ID)
	if err != nil {
		return 0, err
	}
	if history.Referenced {
		return 0, errInvestmentAssetConflict
	}
	return legacy.ID, nil
}

type investmentAssetHistory struct {
	Referenced      bool
	ImportedByPlaid bool
}

func readInvestmentAssetHistory(ctx context.Context, tx *gorm.DB, userID, accountID, assetID int64) (investmentAssetHistory, error) {
	var history investmentAssetHistory
	err := tx.WithContext(ctx).Raw(`
		SELECT count(*) > 0 AS referenced, COALESCE(bool_or(plaid_import), false) AS imported_by_plaid
		FROM (
			SELECT false AS plaid_import FROM positions WHERE user_id = @user AND account_id = @account AND asset_id = @asset
			UNION ALL
			SELECT source = 'plaid' FROM account_balance_observations WHERE user_id = @user AND account_id = @account AND asset_id = @asset
			UNION ALL
			SELECT source = 'plaid' AND kind = 'trade_leg' AND external_id = plaid_transaction_id || ':sec'
			FROM transactions WHERE user_id = @user AND account_id = @account AND asset_id = @asset
		) AS history`, map[string]any{"user": userID, "account": accountID, "asset": assetID}).Scan(&history).Error
	return history, err
}
