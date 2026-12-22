package service_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// Every completed period counts, however long the budget has run (#1044).
func TestRolloverCountsFullHistory(t *testing.T) {
	const periods = 137
	limit := func(time.Time) decimal.Decimal { return d("100") }
	for _, tc := range []struct {
		period string
		first  time.Time
		start  func(i int) time.Time
	}{
		{service.BudgetPeriodWeekly, time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), func(i int) time.Time {
			return time.Date(2024, 1, 1+7*i, 0, 0, 0, 0, time.UTC)
		}},
		{service.BudgetPeriodMonthly, time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC), func(i int) time.Time {
			return time.Date(2015, time.Month(1+i), 1, 0, 0, 0, 0, time.UTC)
		}},
	} {
		t.Run(tc.period, func(t *testing.T) {
			spend := map[time.Time]repository.BudgetActual{}
			for i := range periods {
				spend[tc.start(i)] = repository.BudgetActual{Amount: d("99")}
			}
			got := service.RolloverBalance(tc.period, d("10"), tc.first, tc.start(periods), limit, spend)
			if !got.Amount.Equal(d("147")) {
				t.Errorf("carry = %s, want 147 (10 plus 1 for each of 137 periods)", got.Amount)
			}
			// An overspent period starts the next one from zero.
			spend[tc.start(99)] = repository.BudgetActual{Amount: d("900")}
			got = service.RolloverBalance(tc.period, d("10"), tc.first, tc.start(periods), limit, spend)
			if !got.Amount.Equal(d("37")) {
				t.Errorf("carry after an overspent period = %s, want 37", got.Amount)
			}
		})
	}
}
