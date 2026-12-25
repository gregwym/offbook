package service

import (
	"context"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/repository"
)

// Recurring-detection tuning (#368, #653). Windows are non-overlapping
// day-gap ranges so a gap maps to exactly one cadence. Detection looks only
// at a merchant's current run — the newest consecutive charges whose gaps
// ALL fall in one window and whose amounts ALL sit within tolerance of the
// run's average — so older history (a price change, a skipped month)
// neither disqualifies nor distorts today's subscription.
const (
	recurringMinOccurrences     = 3
	recurringAmountTolerancePct = 0.15 // ±15% of the run's average |amount|
	// A charge is lapsed once the book's newest transaction is more than
	// this many cadences past its last charge (#653): one expected charge
	// missed by at least half a cycle.
	recurringLapsedCycles = 1.5
)

// RecurringItem.Status values (#653).
const (
	RecurringStatusActive = "active"
	RecurringStatusLapsed = "lapsed"
)

// perYear is the cadence's nominal charges per year, so the monthly cost
// is exact decimal arithmetic (amount × perYear / 12): a monthly 15.49
// costs 15.49/mo, not a day-count approximation of it (#653).
type recurringCadenceWindow struct {
	name    string
	minDays float64
	maxDays float64
	perYear int64
}

var recurringCadenceWindows = []recurringCadenceWindow{
	{name: "weekly", minDays: 6, maxDays: 8, perYear: 52},
	{name: "monthly", minDays: 27, maxDays: 33, perYear: 12},
	{name: "annual", minDays: 350, maxDays: 380, perYear: 1},
}

// RecurringItem is one detected recurring charge (#368): same normalized
// merchant, a regular cadence, and a consistent amount across at least
// recurringMinOccurrences consecutive occurrences. A read-only lens over
// real flow rows — never a stored entity, never invented data (M10
// invariant). LastAmount and MonthlyEquivalent are positive decimal strings
// (outflow sign flipped) describing the current run. Status is "lapsed"
// when the charge stopped arriving (#653); a lapsed charge is not part of
// what the user pays each month.
//
// Amounts are in the charge's own currency. The reported ones are the same in
// the book's currency at the last charge's rate, so they can be added up; nil
// without a rate.
type RecurringItem struct {
	Merchant          string `json:"merchant"`
	Currency          string `json:"currency"`
	Cadence           string `json:"cadence"` // "weekly" | "monthly" | "annual"
	Occurrences       int    `json:"occurrences"`
	LastAmount        string `json:"last_amount"`
	LastDate          string `json:"last_date"`          // YYYY-MM-DD
	NextExpectedDate  string `json:"next_expected_date"` // YYYY-MM-DD
	MonthlyEquivalent string `json:"monthly_equivalent"`
	Status            string `json:"status"` // "active" | "lapsed"

	ReportedAmount  *decimal.Decimal `json:"reported_amount"`
	ReportedMonthly *decimal.Decimal `json:"reported_monthly"`
}

// Recurring returns the deterministic recurring-charge detection (#368):
// active charges first by monthly cost DESC, those without a rate last, then
// lapsed ones by most recent charge. A merchant that charges in two currencies
// is two charges.
func (s *DashboardService) Recurring(ctx context.Context, book repository.Book) ([]RecurringItem, error) {
	rows, err := s.repo.RecurringCandidates(ctx, book)
	if err != nil {
		return nil, err
	}
	horizon, err := s.repo.LatestTransactionDate(ctx, book)
	if err != nil {
		return nil, err
	}

	byMerchant := map[string][]repository.RecurringTxnRow{}
	var order []string
	for _, row := range rows {
		key := strings.ToUpper(strings.TrimSpace(row.Merchant)) + "\n" + row.Currency
		if _, ok := byMerchant[key]; !ok {
			order = append(order, key)
		}
		byMerchant[key] = append(byMerchant[key], row)
	}

	items := make([]RecurringItem, 0)
	for _, key := range order {
		item, ok := detectRecurringGroup(byMerchant[key], horizon)
		if !ok {
			continue
		}
		items = append(items, item)
	}

	sort.SliceStable(items, func(i, j int) bool {
		ai, aj := items[i].Status == RecurringStatusActive, items[j].Status == RecurringStatusActive
		if ai != aj {
			return ai
		}
		if !ai {
			return items[i].LastDate > items[j].LastDate
		}
		a, b := items[i].ReportedMonthly, items[j].ReportedMonthly
		if a == nil || b == nil {
			return a != nil && b == nil
		}
		return a.GreaterThan(*b)
	})
	return items, nil
}

// detectRecurringGroup runs the deterministic cadence + amount-tolerance
// check over one merchant's chronological occurrences (the repo query
// orders each merchant's rows by date ascending). The newest gap picks the
// cadence; the run then extends backwards while each earlier gap fits that
// window and every amount in the run stays within tolerance of the run's
// average. Returns ok=false when the current run is shorter than
// recurringMinOccurrences. horizon is the book's newest transaction date
// (nil only for an empty book) and decides active vs. lapsed.
func detectRecurringGroup(group []repository.RecurringTxnRow, horizon *time.Time) (RecurringItem, bool) {
	n := len(group)
	if n < recurringMinOccurrences {
		return RecurringItem{}, false
	}
	gapDays := func(i int) float64 { return group[i+1].Date.Sub(group[i].Date).Hours() / 24 }

	window, ok := matchCadenceWindow(gapDays(n - 2))
	if !ok {
		return RecurringItem{}, false
	}

	start := n - 1
	sumAbs := group[n-1].Amount.Abs()
	for i := n - 2; i >= 0; i-- {
		if g := gapDays(i); g < window.minDays || g > window.maxDays {
			break
		}
		candSum := sumAbs.Add(group[i].Amount.Abs())
		if !withinTolerance(group[i:], candSum.Div(decimal.NewFromInt(int64(n-i)))) {
			break
		}
		start, sumAbs = i, candSum
	}
	run := group[start:]
	if len(run) < recurringMinOccurrences {
		return RecurringItem{}, false
	}
	avgAbs := sumAbs.Div(decimal.NewFromInt(int64(len(run))))
	if avgAbs.IsZero() {
		return RecurringItem{}, false
	}

	last := run[len(run)-1]
	avgGap := last.Date.Sub(run[0].Date).Hours() / 24 / float64(len(run)-1)
	nextExpected := last.Date.AddDate(0, 0, int(math.Round(avgGap)))

	status := RecurringStatusActive
	if horizon != nil && horizon.Sub(last.Date).Hours()/24 > recurringLapsedCycles*avgGap {
		status = RecurringStatusLapsed
	}

	monthly := avgAbs.Mul(decimal.NewFromInt(window.perYear)).Div(decimal.NewFromInt(12))
	item := RecurringItem{
		Merchant:          last.Merchant,
		Currency:          last.Currency,
		Cadence:           window.name,
		Occurrences:       len(run),
		LastAmount:        last.Amount.Abs().String(),
		LastDate:          last.Date.Format("2006-01-02"),
		NextExpectedDate:  nextExpected.Format("2006-01-02"),
		MonthlyEquivalent: monthly.String(),
		Status:            status,
	}
	if last.Rate.Valid {
		item.ReportedAmount = new(last.Amount.Abs().Mul(last.Rate.Decimal))
		item.ReportedMonthly = new(monthly.Mul(last.Rate.Decimal))
	}
	return item, true
}

// withinTolerance reports whether every |amount| in rows sits within
// recurringAmountTolerancePct of avgAbs.
func withinTolerance(rows []repository.RecurringTxnRow, avgAbs decimal.Decimal) bool {
	tolerance := avgAbs.Mul(decimal.NewFromFloat(recurringAmountTolerancePct))
	for _, row := range rows {
		if row.Amount.Abs().Sub(avgAbs).Abs().GreaterThan(tolerance) {
			return false
		}
	}
	return true
}

func matchCadenceWindow(avgGap float64) (recurringCadenceWindow, bool) {
	for _, w := range recurringCadenceWindows {
		if avgGap >= w.minDays && avgGap <= w.maxDays {
			return w, true
		}
	}
	return recurringCadenceWindow{}, false
}
