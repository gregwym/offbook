package service

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/repository"
)

// CategoryTrendMonth is one month of a category's spend series. Amount is
// a positive decimal string (outflow sign flipped), zero-filled for months
// with no spend in that category.
type CategoryTrendMonth struct {
	Month  string `json:"month"` // YYYY-MM-DD (first of month)
	Amount string `json:"amount"`
}

// CategoryTrendItem is one category's month-over-month spend series plus
// the this-month vs. trailing-average comparison (#367). ThisMonth is the
// most recent month in Months; TrailingAverage is the mean of the earlier
// months in the window that fall on or after the book's first flow row
// (#692) — 0, with TrailingMonths 0, when there is no such month.
type CategoryTrendItem struct {
	Complete        bool                 `json:"complete"`
	CategoryID      *int64               `json:"category_id"`
	Name            string               `json:"name"`
	Months          []CategoryTrendMonth `json:"months"`
	ThisMonth       string               `json:"this_month"`
	TrailingAverage string               `json:"trailing_average"`
	// TrailingMonths is how many months TrailingAverage averages (#692):
	// the window's earlier months on or after the book's first flow row.
	// 0 means there is no earlier month to compare with.
	TrailingMonths int `json:"trailing_months"`
	// PartialMonth is true when ThisMonth is the month still in progress
	// (#695): ThisMonth is month-to-date, so it is compared with
	// ExpectedByNow, the trailing average pro-rated to ElapsedDays of
	// DaysInMonth, not with the full-month average. For a completed month
	// ExpectedByNow equals TrailingAverage.
	PartialMonth  bool   `json:"partial_month"`
	ExpectedByNow string `json:"expected_by_now"`
	ElapsedDays   int    `json:"elapsed_days,omitempty"`
	DaysInMonth   int    `json:"days_in_month,omitempty"`
}

// CategoryTrend compares each category's spending in the month containing
// `through` with the `months`-1 months before it (6 months by default). A zero
// `through` means now; the month-end review steps back to an earlier month
// (#611). Categories that never had spending in the window are omitted; the
// others are zero-filled. Largest spending first.
func (s *DashboardService) CategoryTrend(ctx context.Context, book repository.Book, through time.Time, months int) ([]CategoryTrendItem, error) {
	if through.IsZero() {
		through = s.now()
	}
	if months <= 0 {
		months = 6
	}
	rows, err := s.repo.CategoryTrend(ctx, book, through, months)
	if err != nil {
		return nil, err
	}
	// The trailing average spans only months on or after the book's first
	// flow row (#692): a month before the user had any data is unknown,
	// not zero spending, and counting it would inflate every delta.
	earliest, err := s.repo.EarliestFlowDate(ctx, book)
	if err != nil {
		return nil, fmt.Errorf("earliest flow date: %w", err)
	}

	now := through.UTC()
	end := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, 1, 0)
	start := end.AddDate(0, -months, 0)
	firstMonth := end // no flow rows: no earlier month counts
	if earliest != nil {
		firstMonth = time.Date(earliest.Year(), earliest.Month(), 1, 0, 0, 0, 0, time.UTC)
	}

	// catKey groups by category value, not pointer identity — each SQL row
	// scan allocates a fresh *int64 even for the same category id, so using
	// r.CategoryID directly as (part of) a map key would split one category
	// into as many buckets as it has rows across the window.
	type catKey struct {
		hasID bool
		id    int64
		name  string
	}
	byCat := map[catKey]map[time.Time]decimal.Decimal{}
	missingRate := map[catKey]bool{}
	var order []catKey
	for _, r := range rows {
		k := catKey{name: r.Name}
		if r.CategoryID != nil {
			k.hasID = true
			k.id = *r.CategoryID
		}
		if _, ok := byCat[k]; !ok {
			byCat[k] = map[time.Time]decimal.Decimal{}
			order = append(order, k)
		}
		byCat[k][r.Month.UTC()] = r.Amount
		if !r.Complete {
			missingRate[k] = true
		}
	}

	// The month in progress is month-to-date; its comparison is pro-rated
	// to the days elapsed so early in a month nothing reads as a drop (#695).
	partial, elapsed, daysInMonth := MonthProgress(through, s.now())
	items := make([]CategoryTrendItem, 0, len(order))
	for _, k := range order {
		monthAmts := byCat[k]
		monthsOut := make([]CategoryTrendMonth, 0, months)
		trailingSum := decimal.Zero
		trailingCount := 0
		thisMonth := decimal.Zero
		for i := 0; i < months; i++ {
			m := start.AddDate(0, i, 0)
			amt, ok := monthAmts[m]
			if !ok {
				amt = decimal.Zero
			}
			monthsOut = append(monthsOut, CategoryTrendMonth{Month: m.Format("2006-01-02"), Amount: amt.String()})
			if i == months-1 {
				thisMonth = amt
			} else if !m.Before(firstMonth) {
				trailingSum = trailingSum.Add(amt)
				trailingCount++
			}
		}
		trailingAvg := decimal.Zero
		if trailingCount > 0 {
			trailingAvg = trailingSum.Div(decimal.NewFromInt(int64(trailingCount)))
		}
		var categoryID *int64
		if k.hasID {
			id := k.id
			categoryID = &id
		}
		items = append(items, CategoryTrendItem{
			Complete:        !missingRate[k],
			CategoryID:      categoryID,
			Name:            k.name,
			Months:          monthsOut,
			ThisMonth:       thisMonth.String(),
			TrailingAverage: trailingAvg.String(),
			TrailingMonths:  trailingCount,
			PartialMonth:    partial,
			ExpectedByNow:   ProrateToDate(trailingAvg, elapsed, daysInMonth).String(),
			ElapsedDays:     elapsed,
			DaysInMonth:     daysInMonth,
		})
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, _ := decimal.NewFromString(items[i].ThisMonth)
		b, _ := decimal.NewFromString(items[j].ThisMonth)
		return a.GreaterThan(b)
	})
	return items, nil
}

// ReportsOnlyMerchant is the merchant label of the total row that stands for
// spending in household accounts shared for reports only.
const ReportsOnlyMerchant = "From accounts shared for reports only"

// MerchantSpendItem is one row of the top-merchants view (#367). Amount is
// a positive decimal string (outflow sign flipped). ReportsOnly marks the
// closing total of accounts whose merchants may not be named; it has no
// transaction count.
type MerchantSpendItem struct {
	Complete    bool   `json:"complete"`
	Merchant    string `json:"merchant"`
	Amount      string `json:"amount"`
	Count       int64  `json:"count"`
	ReportsOnly bool   `json:"reports_only,omitempty"`
}

// TopMerchants returns the top-spending merchants for [from, to), capped
// at `limit` (default 10). Defaults to the current calendar month if
// either bound is zero, same convention as SpendByCategory. In a household
// book, spending of accounts shared for reports only closes the list as one
// total row, so the rows add up to the book's spending.
func (s *DashboardService) TopMerchants(ctx context.Context, book repository.Book, from, to time.Time, limit int) ([]MerchantSpendItem, error) {
	if from.IsZero() || to.IsZero() {
		f, t, _ := resolvePeriod(PeriodCurrentMonth, s.now())
		from, to = f, t
	}
	if limit <= 0 {
		limit = 10
	}
	rows, err := s.repo.TopMerchants(ctx, book, from, to, limit)
	if err != nil {
		return nil, err
	}
	out := make([]MerchantSpendItem, 0, len(rows)+1)
	for _, r := range rows {
		out = append(out, MerchantSpendItem{Complete: r.Complete, Merchant: r.Merchant, Amount: r.Amount.String(), Count: r.Count})
	}
	rest, err := s.repo.ReportsOnlySpending(ctx, book, from, to)
	if err != nil {
		return nil, err
	}
	if rest.Present && (!rest.Amount.IsZero() || !rest.Complete) {
		out = append(out, MerchantSpendItem{Complete: rest.Complete, Merchant: ReportsOnlyMerchant, Amount: rest.Amount.String(), ReportsOnly: true})
	}
	return out, nil
}
