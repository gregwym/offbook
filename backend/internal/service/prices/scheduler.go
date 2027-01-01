package prices

import (
	"context"
	"log"
	"time"
)

// Scheduler keeps prices up to date in the background (#338 Phase 3, ADR-0014
// §3). Unlike the manual endpoint, where the click is the consent, background
// egress requires a stored opt-in: it covers users whose auto_price_refresh
// setting is true, and what counts in the reports of their households.
type Scheduler struct {
	svc     *Service
	optedIn func(ctx context.Context) ([]int64, error)
	logf    func(format string, args ...any)

	refreshed time.Time // The open day of the last full refresh.
}

// NewScheduler wires a scheduler. optedIn supplies the user ids to refresh
// (typically UserSettingsRepository.ListAutoRefreshUserIDs).
func NewScheduler(svc *Service, optedIn func(ctx context.Context) ([]int64, error)) *Scheduler {
	return &Scheduler{svc: svc, optedIn: optedIn, logf: log.Printf}
}

// RunOnce is meant to run every few minutes. Once a day, after the previous
// day closed, it does what the Refresh button does. The other runs only read
// the ledger, and fetch closes when it now reaches back further.
func (s *Scheduler) RunOnce(ctx context.Context) {
	userIDs, err := s.optedIn(ctx)
	if err != nil {
		s.logf("price scheduler: list opted-in users: %v", err)
		return
	}
	today := openDay(s.svc.now())
	results, err := s.svc.refreshAll(ctx, userIDs, !s.refreshed.Equal(today))
	if err != nil {
		s.logf("price scheduler: %v", err)
	} else {
		s.refreshed = today
	}
	for _, r := range results {
		if r.Refreshed > 0 || r.Historical > 0 || r.HistoryIncomplete || len(r.Skipped) > 0 {
			s.logf("price scheduler: %d refreshed, %d skipped, %d historical, incomplete=%t", r.Refreshed, len(r.Skipped), r.Historical, r.HistoryIncomplete)
		}
	}
}
