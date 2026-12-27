package plaid

import (
	"errors"
	"testing"
)

func TestSyncCompleted_UsesEachStepResult(t *testing.T) {
	boom := errors.New("failed")
	cases := []struct {
		name          string
		attempted     bool
		tx            SyncTransactionsResult
		txErr         error
		holdings      HoldingsReconcileResult
		holdingsErr   error
		investments   SyncInvestmentTransactionsResult
		investmentErr error
		want          bool
	}{
		{name: "all attempted steps succeeded", attempted: true, want: true},
		{name: "nothing attempted is a no-op", attempted: false, want: false},
		{name: "transactions error", attempted: true, txErr: boom, want: false},
		{name: "transactions partial rows failed", attempted: true, tx: SyncTransactionsResult{Inserted: 2, Failed: 1}, want: false},
		{name: "holdings error", attempted: true, holdingsErr: boom, want: false},
		{name: "holdings positions skipped", attempted: true, holdings: HoldingsReconcileResult{Holdings: 3, skipped: 1}, want: false},
		{name: "investment error", attempted: true, investmentErr: boom, want: false},
		{name: "investment partial rows failed", attempted: true, investments: SyncInvestmentTransactionsResult{PairedInserted: 1, Failed: 1}, want: false},
		{name: "deferred holdings positions skipped", attempted: true, investments: SyncInvestmentTransactionsResult{holdingsSkipped: 1}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := syncCompleted(tc.attempted, tc.tx, tc.txErr, tc.holdings, tc.holdingsErr, tc.investments, tc.investmentErr)
			if got != tc.want {
				t.Errorf("syncCompleted = %v, want %v", got, tc.want)
			}
		})
	}
}
