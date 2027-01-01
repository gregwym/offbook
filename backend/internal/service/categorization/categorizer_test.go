package categorization_test

import (
	"testing"

	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func TestNormalizeMerchantKey(t *testing.T) {
	tests := []struct {
		name             string
		merchantName     *string
		descriptionClean *string
		want             string
	}{
		{"merchant name preferred", ptr("  whole foods  "), ptr("WFM #123"), "WHOLE FOODS"},
		{"falls back to description_clean", nil, ptr("amzn mktp us"), "AMZN MKTP US"},
		{"merchant name empty falls back", ptr("   "), ptr("Trader Joes"), "TRADER JOES"},
		{"store numbers do not count", ptr("Bulk Barn #0042"), nil, "BULK BARN"},
		{"labeled references do not count", nil, ptr("Zelle to Alex Conf# qwertyui"), "ZELLE TO ALEX"},
		{"a name of digits stays", ptr("365 24"), nil, "365 24"},
		{"the account counts, the reference does not", nil, ptr("Online Transfer to CHK ...1234 transaction#: 99887766 05/04"), "ONLINE TRANSFER TO CHK 1234"},
		{"masked accounts count", nil, ptr("Transfer to XXXX5678"), "TRANSFER TO XXXX 5678"},
		{"accounts without a space count", nil, ptr("Transfer to CHK5678"), "TRANSFER TO CHK 5678"},
		{"check numbers count", nil, ptr("Check Paid #1042"), "CHECK PAID 1042"},
		{"a name with check in it is a name", ptr("Check Into Gyms 12"), nil, "CHECK INTO GYMS"},
		{"both nil", nil, nil, ""},
		{"both empty", ptr(""), ptr(""), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := categorization.NormalizeMerchantKey(tt.merchantName, tt.descriptionClean)
			if got != tt.want {
				t.Errorf("NormalizeMerchantKey() = %q, want %q", got, tt.want)
			}
		})
	}
}
