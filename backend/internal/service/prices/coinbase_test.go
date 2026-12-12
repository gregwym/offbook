package prices

import (
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
)

func TestCoinbaseAssetIdentity(t *testing.T) {
	for _, sym := range []string{"BTC", "ETH", "SOL", "ATOM", "GRT", "ADA", "USDC"} {
		if !coinbaseAsset(model.Asset{Symbol: sym, Kind: model.AssetKindCrypto}, false) {
			t.Errorf("missing %s", sym)
		}
	}
	cardano, other := "Cardano", "Ada Corp"
	for _, asset := range []model.Asset{
		{Symbol: "ADA", Kind: model.AssetKindEquity, DisplayName: &cardano},
		{Symbol: "ADA", Kind: model.AssetKindCrypto, DisplayName: &other},
		{Symbol: "ADA", Kind: model.AssetKindFiat, DisplayName: &other},
		{Symbol: "USD", Kind: model.AssetKindFiat},
		{Symbol: "USDT", Kind: model.AssetKindCrypto},
		{Symbol: "ETH2", Kind: model.AssetKindCrypto},
	} {
		if coinbaseAsset(asset, true) {
			t.Errorf("misidentified %+v", asset)
		}
	}
	if coinbaseAsset(model.Asset{Symbol: "ADA", Kind: model.AssetKindFiat, DisplayName: &cardano}, false) {
		t.Error("fiat name alone is not a security")
	}
}
