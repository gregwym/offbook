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
)

// maxSteps keeps a report over time readable and its cost bounded.
const maxSteps = 500

// maxReportSteps bounds the buckets one Reports summary may build. It stays
// above the 3Y range switched by hand to Day (about 1,100 days) and a long
// All time range at its readable quarterly steps, while refusing a forged or
// malformed wide range before any bucket is allocated.
const maxReportSteps = 4000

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

// reportSteps is steps with the Reports cap, for a report that keeps the days
// and interval the person chose (e.g. 3Y by day) within a bounded cost.
func (p Span) reportSteps() ([]step, error) { return p.bucketSteps(maxReportSteps) }

// bucketSteps splits the span in steps of Every. A positive limit rejects a
// span that makes more steps than that; zero keeps every step.
func (p Span) bucketSteps(limit int) ([]step, error) {
	from, to := utcDay(p.From), utcDay(p.To)
	if !from.Before(to) {
		return nil, NewInputError("from must be before to")
	}
	var out []step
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
			return nil, NewInputError("interval must be day, week, month or quarter")
		}
		if next.After(to) {
			next = to
		}
		if limit > 0 && len(out) == limit {
			return nil, NewInputError("too many steps for these days: choose a longer interval")
		}
		out = append(out, step{from: at, to: next})
		at = next
	}
	return out, nil
}
