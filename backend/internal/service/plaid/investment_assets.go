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

// Resolve identity within the ledger transaction. Plaid can describe the
// same security as fiat or crypto, including in separate holdings and trade
// responses. Existing Plaid history keeps its asset ID across those labels.
func resolveInvestmentAsset(ctx context.Context, tx *gorm.DB, assets repository.AssetRepository, userID int64, account accountRef, security PlaidSecurity) (int64, error) {
	symbol := SecuritySymbol(security)
	if symbol == "" {
		return 0, nil
	}
	kind := SecurityKind(security.Type, security.IsCashEquivalent)
	if kind == model.AssetKindCrypto || kind == model.AssetKindFiat {
		id, err := existingInvestmentAsset(ctx, tx, assets, userID, account, symbol, kind)
		if err != nil || id != 0 {
			return id, err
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

func existingInvestmentAsset(ctx context.Context, tx *gorm.DB, assets repository.AssetRepository, userID int64, account accountRef, symbol, kind string) (int64, error) {
	alternateKind := model.AssetKindCrypto
	if kind == model.AssetKindCrypto {
		alternateKind = model.AssetKindFiat
	}
	alternate, err := assets.GetBySymbolKind(ctx, symbol, alternateKind)
	if errors.Is(err, repository.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if alternate.ID == account.AssetID {
		return 0, errInvestmentAssetConflict
	}
	history, err := readInvestmentAssetHistory(ctx, tx, userID, account.ID, alternate.ID)
	if err != nil || !history.Referenced {
		return 0, err
	}
	preferred, err := assets.GetBySymbolKind(ctx, symbol, kind)
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return 0, err
	}
	// The account's quote asset establishes the identity of its cash.
	if preferred != nil && preferred.ID == account.AssetID {
		return preferred.ID, nil
	}
	if !history.ImportedByPlaid {
		return 0, errInvestmentAssetConflict
	}
	if preferred != nil {
		history, err = readInvestmentAssetHistory(ctx, tx, userID, account.ID, preferred.ID)
		if err != nil {
			return 0, err
		}
		if history.Referenced {
			return 0, errInvestmentAssetConflict
		}
	}
	return alternate.ID, nil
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
			SELECT source = 'plaid' AND (
				(kind = 'trade_leg' AND external_id = plaid_transaction_id || ':sec') OR
				(kind = 'flow' AND external_id = plaid_transaction_id)
			)
			FROM transactions WHERE user_id = @user AND account_id = @account AND asset_id = @asset
		) AS history`, map[string]any{"user": userID, "account": accountID, "asset": assetID}).Scan(&history).Error
	return history, err
}
