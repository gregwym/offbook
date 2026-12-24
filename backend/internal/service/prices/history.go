package prices

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
)

const day = 24 * time.Hour

// A day's close is saved at 09:00 UTC the next day: early morning in the US,
// after funds publish their price and after the UTC day that coins trade by.
const closeDelay = 9 * time.Hour

// One asset a source fails on does not hold back the others. A source that
// keeps failing refuses us and is left alone until the next run.
const maxFailures = 3

// openDay is the first day that has no close yet.
func openDay(now time.Time) time.Time { return now.UTC().Add(-closeDelay).Truncate(day) }

// closeTime stamps a close with the last second of its day, so it outranks
// every quote seen during that day.
func closeTime(d time.Time) time.Time { return d.Add(day - time.Second) }

// Close is the price of one asset at the end of a day.
type Close struct {
	Day    time.Time
	Price  decimal.Decimal
	Source string // Empty means the name of the source that returned it.
}

// History is a source of daily closes in USD, each as it was traded that day.
type History interface {
	Name() string
	Supports(a model.Asset) bool
	// EveryDay reports whether every calendar day has a close. Stock markets
	// close on weekends and holidays.
	EveryDay() bool
	// Closes returns the closes in [from, until), oldest first. An asset the
	// source does not know has none. When the source fails partway, the closes
	// already fetched come back with the error.
	Closes(ctx context.Context, a model.Asset, from, until time.Time) ([]Close, error)
}

// Histories lists the sources of daily closes.
func Histories() []History { return []History{NewYahoo(), NewCoinbase()} }

// WithHistory saves the closes of every day an asset was held.
func (s *Service) WithHistory(sources ...History) *Service {
	s.histories = sources
	return s
}

// asked remembers which days a source already answered for, per asset. A source
// can lack some of them for good, for example before a listing.
type asked map[int64]struct{ first, until time.Time }

// saveCloses compares the ledger with the saved prices and fetches the missing
// days, from an asset's first entry until it was sold. An older trade added
// later therefore brings its own prices.
func (s *Service) saveCloses(ctx context.Context, userIDs []int64, assets map[int64]model.Asset, usd int64, done asked, result *RefreshResult) error {
	held, err := s.positions.HeldAssets(ctx, userIDs)
	if err != nil {
		return err
	}
	today := openDay(s.now())
	// In a new order each time, so the same few failing assets cannot keep the
	// others from being asked for.
	rand.Shuffle(len(held), func(i, j int) { held[i], held[j] = held[j], held[i] })
	failed := map[string]int{}
	for _, span := range held {
		a := assets[span.AssetID]
		if a.ID == usd || (a.QuoteCurrencyAssetID != nil && *a.QuoteCurrencyAssetID != usd) {
			continue
		}
		// An older bank record can file a coin as a currency under the coin's
		// name. A real currency is named by its own code.
		if a.Kind == model.AssetKindFiat && span.PlaidSecurity && a.DisplayName != nil && *a.DisplayName != a.Symbol {
			a.Kind = model.AssetKindCrypto
		}
		until := today
		// To the end of the month of the sale, so a source does not see its date.
		if last := time.Date(span.Last.Year(), span.Last.Month()+1, 1, 0, 0, 0, 0, time.UTC); !span.Held && last.Before(today) {
			until = last
		}
		days := struct{ first, until time.Time }{span.First.UTC(), until}
		if done[a.ID] == days {
			continue
		}
		for _, source := range s.histories {
			if !source.Supports(a) || failed[source.Name()] == maxFailures {
				continue
			}
			n, err := s.saveAssetCloses(ctx, source, a, usd, days.first, until)
			result.Historical += n
			if ctx.Err() != nil {
				return ctx.Err()
			}
			var saving *savingError
			if errors.As(err, &saving) {
				return err
			}
			if err != nil {
				s.logf("prices: %s closes for %s: %v", source.Name(), a.Symbol, err)
				failed[source.Name()]++
				result.HistoryIncomplete = true
				continue
			}
			done[a.ID] = days
			break
		}
	}
	return nil
}

// savingError is a failure of our own database, not of a source.
type savingError struct{ error }

func (s *Service) saveAssetCloses(ctx context.Context, source History, a model.Asset, usd int64, first, until time.Time) (int64, error) {
	// Start a month early, so a purchase on a weekend or holiday has a close
	// too, and the source sees a calendar month instead of a trade date.
	from := time.Date(first.Year(), first.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	saved, err := s.prices.ListHistory(ctx, a.ID, usd, from, until)
	if err != nil {
		return 0, &savingError{err}
	}
	have := map[time.Time]bool{}
	for _, p := range saved {
		if d := p.AsOf.UTC().Truncate(day); p.AsOf.Equal(closeTime(d)) {
			have[d] = true
		}
	}
	start, missing := firstMissing(have, from, first, until, source.EveryDay())
	if !missing {
		return 0, nil
	}
	// A market's holidays look like days it published late, so the week before is
	// asked for again.
	if !source.EveryDay() {
		start = start.Add(-7 * day)
	}
	if start.After(from) {
		from = start
	}
	closes, fetchErr := source.Closes(ctx, a, from, until)
	rows := make([]model.Price, 0, len(closes))
	for _, c := range closes {
		if c.Day.Before(from) || !c.Day.Before(until) || !c.Price.IsPositive() {
			continue
		}
		if c.Source == "" {
			c.Source = source.Name()
		}
		rows = append(rows, model.Price{AssetID: a.ID, QuoteAssetID: usd, AsOf: closeTime(c.Day), Price: c.Price, Source: c.Source})
	}
	n, err := s.prices.InsertCloses(ctx, rows)
	if err != nil {
		return n, &savingError{fmt.Errorf("save closes: %w", err)}
	}
	return n, fetchErr
}

// firstMissing returns the day from which closes must be fetched. Weekends and
// holidays leave gaps of a few days, so only a longer gap counts for a market
// that closes, or a weekday after the last close.
func firstMissing(have map[time.Time]bool, from, first, until time.Time, everyDay bool) (time.Time, bool) {
	last := first
	for ; !have[last]; last = last.Add(-day) {
		if last.Before(from) {
			return from, true
		}
	}
	for d := last.Add(day); d.Before(until); d = d.Add(day) {
		if have[d] {
			last = d
		} else if everyDay || d.Sub(last) > 7*day {
			return last.Add(day), true
		}
	}
	for d := last.Add(day); d.Before(until); d = d.Add(day) {
		if d.Weekday() != time.Saturday && d.Weekday() != time.Sunday {
			return last.Add(day), true
		}
	}
	return time.Time{}, false
}
