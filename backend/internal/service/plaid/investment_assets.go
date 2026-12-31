package plaid

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

var errInvestmentAssetConflict = errors.New("investment asset classification conflicts with existing account history")

type investmentSecurityKey struct {
	accountID  string
	securityID string
}

// Plaid can label the deposit and trade currency as CUR:<ISO> in holdings.
// Cash equivalents (including stablecoins) are not the account currency.
func accountCashTicker(s PlaidSecurity) bool {
	code, ticker := s.IsoCurrencyCode, strings.TrimSpace(s.TickerSymbol)
	return strings.EqualFold(strings.TrimSpace(s.Type), "cash") && code != "" &&
		(ticker == code || ticker == "CUR:"+code)
}

// Keep a live, separately booked cash balance on its original asset until
// it can be repaired with the ledger. The global asset alone proves nothing.
func resolveHoldingCash(ctx context.Context, tx *gorm.DB, assets repository.AssetRepository, userID int64, account accountRef, security PlaidSecurity) (int64, error) {
	if !accountCashTicker(security) {
		return 0, nil
	}
	quote, err := assets.GetByID(ctx, account.AssetID)
	if err != nil {
		return 0, err
	}
	if quote.Kind != model.AssetKindFiat || quote.Symbol != security.IsoCurrencyCode {
		return 0, nil
	}
	var aliasID int64
	err = tx.WithContext(ctx).Model(&model.Transaction{}).
		Joins("JOIN assets ON assets.id = transactions.asset_id").
		Where("transactions.user_id = ? AND transactions.account_id = ?", userID, account.ID).
		Where("assets.kind = ? AND assets.symbol = ?", model.AssetKindFiat, "CUR:"+quote.Symbol).
		Limit(1).Pluck("transactions.asset_id", &aliasID).Error
	if err != nil || aliasID != 0 {
		return aliasID, err
	}
	return quote.ID, nil
}

// Resolve identity within the ledger transaction. Plaid can describe the
// same security as fiat or crypto, including in separate holdings and trade
// responses. Existing Plaid history keeps its asset ID across those labels.
func resolveInvestmentAsset(ctx context.Context, tx *gorm.DB, assets repository.AssetRepository, userID int64, account accountRef, security PlaidSecurity) (int64, error) {
	symbol := SecuritySymbol(security)
	if symbol == "" {
		return 0, nil
	}
	if id, err := linkedInvestmentAsset(ctx, tx, account.ID, security.PlaidSecurityID); err != nil || id != 0 {
		return id, err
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

// The bank can relabel a security's ticker, currency or type. The link this
// account stored for its provider security ID keeps the asset it was matched to.
func linkedInvestmentAsset(ctx context.Context, tx *gorm.DB, accountID int64, securityID string) (int64, error) {
	if securityID == "" {
		return 0, nil
	}
	var ids []int64
	if err := tx.WithContext(ctx).Model(&holdingLink{}).
		Where("account_id = ? AND security_id = ?", accountID, securityID).
		Limit(1).Pluck("source_asset_id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	return ids[0], nil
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
			SELECT source = 'plaid' AND EXISTS (SELECT 1 FROM source_records s
				WHERE s.transaction_id = transactions.id AND s.source = 'plaid' AND s.current AND s.outcome = 'booked')
			FROM transactions WHERE user_id = @user AND account_id = @account AND asset_id = @asset
		) AS history`, map[string]any{"user": userID, "account": accountID, "asset": assetID}).Scan(&history).Error
	return history, err
}
