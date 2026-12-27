package service

import (
	"time"
)

// How far apart the figures of a report over time are.
const (
	EveryDay     = "day"
	EveryWeek    = "week"
	EveryMonth   = "month"
	EveryQuarter = "quarter"
	// EveryTotal is an output-only interval: even quarterly buckets would
	// exceed the Reports budget, so Trend is one whole-range bucket.
	EveryTotal = "total"
)

// maxSteps keeps a report over time readable and its cost bounded.
const maxSteps = 500

// maxReportSteps is the point budget of one Reports summary. It stays above
// the 3Y range switched by hand to Day (about 1,100 days); a range with more
// points falls back to a coarser interval, and one too wide even for quarterly
// steps becomes a single whole-range bucket.
const maxReportSteps = 4000

// reportIntervals lists the selectable granularities from finest to coarsest.
var reportIntervals = []string{EveryDay, EveryWeek, EveryMonth, EveryQuarter}

// Span is the days [From, To) a report covers, in steps of a day, a week that
// starts on Sunday, a calendar month or a calendar quarter.
type Span struct {
	From, To time.Time
	Every    string
}

// LastMonths spans the last `months` calendar months, up to the one that holds
// `through`. A zero `through` means now.
func (s *DashboardService) LastMonths(through time.Time, months int) Span {
	if through.IsZero() {
		through = s.now()
	}
	if months <= 0 {
		months = 12
	}
	end := time.Date(through.UTC().Year(), through.UTC().Month()+1, 1, 0, 0, 0, 0, time.UTC)
	return Span{From: end.AddDate(0, -months, 0), To: end, Every: EveryMonth}
}

// step is one part [from, to) of a span. The first and the last are cut where
// the span ends.
type step struct{ from, to time.Time }

// utcDay is the start of the day that holds t. Reports count days in UTC.
func utcDay(t time.Time) time.Time { return t.UTC().Truncate(24 * time.Hour) }

func (p Span) steps() ([]step, error) { return p.bucketSteps(maxSteps) }

// reportSteps returns the trend buckets and the interval they actually use.
// The requested interval is kept when it fits maxReportSteps (e.g. 3Y by day);
// otherwise the finest coarser interval that fits the full range is used.
// When even quarterly steps exceed the budget, Trend is one whole-range step
// marked EveryTotal. Each interval attempt stops at the budget.
func (p Span) reportSteps() ([]step, string, error) {
	start := -1
	for i, every := range reportIntervals {
		if every == p.Every {
			start = i
			break
		}
	}
	if start < 0 {
		return nil, "", NewInputError("interval must be day, week, month or quarter")
	}
	for _, every := range reportIntervals[start:] {
		steps, tooMany, err := (Span{From: p.From, To: p.To, Every: every}).boundedSteps(maxReportSteps)
		if err != nil {
			return nil, "", err
		}
		if !tooMany {
			return steps, every, nil
		}
	}
	from, to := utcDay(p.From), utcDay(p.To)
	if !from.Before(to) {
		return nil, "", NewInputError("from must be before to")
	}
	return []step{{from: from, to: to}}, EveryTotal, nil
}

// bucketSteps splits the span in steps of Every. A positive limit rejects a
// span that makes more steps than that; zero keeps every step.
func (p Span) bucketSteps(limit int) ([]step, error) {
	out, tooMany, err := p.boundedSteps(limit)
	if err != nil {
		return nil, err
	}
	if tooMany {
		return nil, NewInputError("too many steps for these days: choose a longer interval")
	}
	return out, nil
}

// boundedSteps is bucketSteps that reports tooMany instead of rejecting, so a
// caller can try a coarser interval. It stops building steps at the limit.
func (p Span) boundedSteps(limit int) (out []step, tooMany bool, err error) {
	from, to := utcDay(p.From), utcDay(p.To)
	if !from.Before(to) {
		return nil, false, NewInputError("from must be before to")
	}
	for at := from; at.Before(to); {
		var next time.Time
		switch p.Every {
		case EveryDay:
			next = at.AddDate(0, 0, 1)
		case EveryWeek:
			next = at.AddDate(0, 0, 7-int(at.Weekday()))
		case EveryMonth:
			next = time.Date(at.Year(), at.Month()+1, 1, 0, 0, 0, 0, time.UTC)
		case EveryQuarter:
			next = time.Date(at.Year(), at.Month()+3-(at.Month()-1)%3, 1, 0, 0, 0, 0, time.UTC)
		default:
			return nil, false, NewInputError("interval must be day, week, month or quarter")
		}
		if next.After(to) {
			next = to
		}
		if limit > 0 && len(out) == limit {
			return nil, true, nil
		}
		out = append(out, step{from: at, to: next})
		at = next
	}
	return out, false, nil
}
