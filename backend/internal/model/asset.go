package model

import (
	"strings"
	"time"
)

const (
	AssetKindFiat      = "fiat"
	AssetKindEquity    = "equity"
	AssetKindFund      = "fund"
	AssetKindCrypto    = "crypto"
	AssetKindBond      = "bond"
	AssetKindCommodity = "commodity"
	AssetKindOther     = "other"
	// AllocationKindFixedAssets is the allocation bucket of fixed asset
	// accounts and the loans that point at them (#1243).
	AllocationKindFixedAssets = "fixed_assets"
	// AllocationKindDebt is the allocation bucket of liability accounts that
	// are not linked to a fixed asset (#1357).
	AllocationKindDebt = "debt"
)

// Asset is a unit of value tracked by the system. Fiat currencies (USD,
// EUR), securities (AAPL, VTSAX), and crypto (BTC) all live here.
//
// QuoteCurrencyAssetID points at the fiat asset this asset is normally
// priced in (e.g. AAPL → USD). NULL for fiat assets themselves.
type Asset struct {
	ID                   int64     `gorm:"primaryKey" json:"id"`
	Symbol               string    `gorm:"not null" json:"symbol"`
	Kind                 string    `gorm:"not null" json:"kind"`
	DisplayName          *string   `json:"display_name,omitempty"`
	QuoteCurrencyAssetID *int64    `gorm:"column:quote_currency_asset_id" json:"quote_currency_asset_id,omitempty"`
	Precision            int16     `gorm:"not null;default:8" json:"precision"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

func (Asset) TableName() string { return "assets" }

// AllocationKind groups recognized stablecoins with cash while preserving the
// asset kind for pricing and the ledger.
func AllocationKind(kind, symbol string) string {
	if kind == AssetKindCrypto {
		switch strings.ToUpper(symbol) {
		case "USDC", "USDT":
			return AssetKindFiat
		}
	}
	return kind
}
