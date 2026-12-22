package prices

import (
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
)

func TestCoinbaseAssetIdentity(t *testing.T) {
	coin, currency := "Cardano", "USD"
	for _, test := range []struct {
		asset    model.Asset
		security bool
		want     bool
	}{
		{model.Asset{Symbol: "BTC", Kind: model.AssetKindCrypto}, false, true},
		{model.Asset{Symbol: "DOGE", Kind: model.AssetKindCrypto}, false, true},
		{model.Asset{Symbol: "ADA", Kind: model.AssetKindFiat, DisplayName: &coin}, true, true},
		{model.Asset{Symbol: "ADA", Kind: model.AssetKindFiat, DisplayName: &coin}, false, false},
		{model.Asset{Symbol: "ADA", Kind: model.AssetKindEquity, DisplayName: &coin}, true, false},
		{model.Asset{Symbol: "USD", Kind: model.AssetKindFiat, DisplayName: &currency}, true, false},
		{model.Asset{Symbol: "USD", Kind: model.AssetKindFiat}, true, false},
		{model.Asset{Symbol: "CUR:USD", Kind: model.AssetKindCrypto}, false, false},
	} {
		if got := coinbaseAsset(test.asset, test.security); got != test.want {
			t.Errorf("%+v: %v", test.asset, got)
		}
	}
}
