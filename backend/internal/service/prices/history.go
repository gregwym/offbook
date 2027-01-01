package prices

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

const day = 24 * time.Hour

// A day's close is saved at 09:00 UTC the next day: early morning in the US,
// after funds publish their price and after the UTC day that coins trade by.
const closeDelay = 9 * time.Hour

// ErrRefused means a source did not answer or limits us, whatever the asset.
// Nothing more is asked of it in this run.
var ErrRefused = errors.New("refused")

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

// Split is a stock split: UnitsAfter units took the place of UnitsBefore.
type Split struct {
	Day                     time.Time
	UnitsAfter, UnitsBefore decimal.Decimal
}

// History is a source of daily closes in USD, each as it was traded that day.
type History interface {
	Name() string
	Supports(a model.Asset) bool
	// Closes returns the closes in [from, until), oldest first, and the splits
	// since from that changed the price. An asset the source does
	// not know has none. When the source fails partway, the closes already
	// fetched come back with the error.
	Closes(ctx context.Context, a model.Asset, from, until time.Time) (closes []Close, splits []Split, err error)
}

// Histories lists the sources of daily closes.
func Histories() []History { return []History{NewYahoo(), NewCoinbase()} }

// WithHistory saves the closes of every day an asset was held.
func (s *Service) WithHistory(sources ...History) *Service {
	s.histories = sources
	return s
}

// asked remembers which days of each asset a source answered for today.
type asked struct {
	sync.Mutex
	today  time.Time
	assets map[int64]span
}

type span struct{ first, until time.Time }

func (s span) covers(need span) bool {
	return !need.first.Before(s.first) && !need.until.After(s.until)
}

// covers forgets the answers of the day before: a source may have published
// since then a day it left out.
func (d *asked) covers(today time.Time, asset int64, need span) bool {
	d.Lock()
	defer d.Unlock()
	if !d.today.Equal(today) {
		d.today, d.assets = today, map[int64]span{}
	}
	got, ok := d.assets[asset]
	return ok && got.covers(need)
}

func (d *asked) add(today time.Time, asset int64, got span) {
	d.Lock()
	defer d.Unlock()
	if d.today.Equal(today) {
		d.assets[asset] = got
	}
}

// saveCloses saves the closes of every asset in the ledger, from its first
// entry until it was sold. Each day it asks for all of them again, which needs
// one request per stock and also brings any day a source left out before.
// During the day it asks only when the ledger needs more, so an older trade
// added later brings its own prices.
func (s *Service) saveCloses(ctx context.Context, accounts []repository.AccountSet, assets map[int64]model.Asset, usd int64, round *round, result *RefreshResult) error {
	held, err := s.positions.HeldAssets(ctx, accounts...)
	if err != nil {
		return err
	}
	today := openDay(s.now())
	for _, h := range held {
		a := assets[h.AssetID]
		if a.ID == usd || (a.QuoteCurrencyAssetID != nil && *a.QuoteCurrencyAssetID != usd) {
			continue
		}
		// An older bank record can file a coin as a currency under the coin's
		// name. A real currency is named by its own code.
		if a.Kind == model.AssetKindFiat && h.PlaidSecurity && a.DisplayName != nil && *a.DisplayName != a.Symbol {
			a.Kind = model.AssetKindCrypto
		}
		until := today
		// To the end of the month of the sale, so a source does not see its date.
		if last := time.Date(h.Last.Year(), h.Last.Month()+1, 1, 0, 0, 0, 0, time.UTC); !h.Held && last.Before(today) {
			until = last
		}
		days := span{h.First.UTC(), until}
		if got, ok := round.closes[a.ID]; ok && got.covers(days) || s.asked.covers(today, a.ID, days) {
			continue
		}
		round.closes[a.ID] = days
		for _, source := range s.histories {
			if !source.Supports(a) || round.refused[source.Name()] {
				continue
			}
			n, split, err := s.saveAssetCloses(ctx, source, a, usd, days)
			round.splits = round.splits || split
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
				round.refused[source.Name()] = errors.Is(err, ErrRefused)
				result.HistoryIncomplete = true
				continue
			}
			s.asked.add(today, a.ID, days)
			break
		}
	}
	return nil
}

// savingError is a failure of our own database, not of a source.
type savingError struct{ error }

func (s *Service) saveAssetCloses(ctx context.Context, source History, a model.Asset, usd int64, days span) (n int64, split bool, err error) {
	// Start a month early, so a purchase on a weekend or holiday has a close
	// too, and the source sees a calendar month instead of a trade date.
	from := time.Date(days.first.Year(), days.first.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
	closes, splits, fetchErr := source.Closes(ctx, a, from, days.until)
	rows := make([]model.Price, 0, len(closes))
	for _, c := range closes {
		if c.Day.Before(from) || !c.Day.Before(days.until) || !c.Price.IsPositive() {
			continue
		}
		if c.Source == "" {
			c.Source = source.Name()
		}
		rows = append(rows, model.Price{AssetID: a.ID, QuoteAssetID: usd, AsOf: closeTime(c.Day), Price: c.Price, Source: c.Source})
	}
	n, err = s.prices.InsertCloses(ctx, rows)
	if err != nil {
		return n, false, &savingError{fmt.Errorf("save closes: %w", err)}
	}
	splitRows := make([]model.StockSplit, 0, len(splits))
	for _, split := range splits {
		splitRows = append(splitRows, model.StockSplit{AssetID: a.ID, EffectiveOn: split.Day,
			UnitsAfter: decimal.NewNullDecimal(split.UnitsAfter), UnitsBefore: decimal.NewNullDecimal(split.UnitsBefore)})
	}
	if err := s.prices.SaveSplits(ctx, splitRows); err != nil {
		return n, false, &savingError{fmt.Errorf("save splits: %w", err)}
	}
	return n, len(splitRows) > 0, fetchErr
}
