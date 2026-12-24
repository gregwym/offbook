package prices

import (
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
)

func TestCoinbase_Supports(t *testing.T) {
	for _, test := range []struct {
		symbol, kind string
		want         bool
	}{
		{"BTC", model.AssetKindCrypto, true},
		{"CUR:USD", model.AssetKindCrypto, false},
		{"ADA", model.AssetKindEquity, false},
		{"USD", model.AssetKindFiat, false},
	} {
		if got := NewCoinbase().Supports(model.Asset{Symbol: test.symbol, Kind: test.kind}); got != test.want {
			t.Errorf("%s %s: %v", test.kind, test.symbol, got)
		}
	}
}
