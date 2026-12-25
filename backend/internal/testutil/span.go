package testutil

import (
	"fmt"
	"time"
)

// LastMonths is the query of a report over the last n calendar months.
func LastMonths(n int) string {
	now := time.Now().UTC()
	end := time.Date(now.Year(), now.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	return fmt.Sprintf("from=%s&to=%s&interval=month", end.AddDate(0, -n, 0).Format(time.DateOnly), end.Format(time.DateOnly))
}
