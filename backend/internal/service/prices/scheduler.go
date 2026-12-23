package prices

import (
	"context"
	"log"
)

// Scheduler runs the background price refresh (#338 Phase 3, ADR-0014 §3).
// Unlike the manual endpoint — where the click is the consent — background
// egress requires a stored opt-in, so each pass covers only users whose
// auto_price_refresh setting is true. Everything else (held-assets-only,
// public pairs and calendar windows, idempotent upserts) is the same path the
// button uses.
type Scheduler struct {
	svc     *Service
	optedIn func(ctx context.Context) ([]int64, error)
	logf    func(format string, args ...any)
}

// NewScheduler wires a daily-pass scheduler. optedIn supplies the user ids
// to refresh (typically UserSettingsRepository.ListAutoRefreshUserIDs).
func NewScheduler(svc *Service, optedIn func(ctx context.Context) ([]int64, error)) *Scheduler {
	return &Scheduler{svc: svc, optedIn: optedIn, logf: log.Printf}
}

// RunOnce executes a single refresh pass over every opted-in user.
func (s *Scheduler) RunOnce(ctx context.Context) {
	userIDs, err := s.optedIn(ctx)
	if err != nil {
		s.logf("price scheduler: list opted-in users: %v", err)
		return
	}
	results, err := s.svc.RefreshForUsers(ctx, userIDs)
	if err != nil {
		s.logf("price scheduler: %v", err)
	}
	for _, r := range results {
		if r.Refreshed > 0 || r.Historical > 0 || r.HistoryIncomplete || len(r.Skipped) > 0 {
			s.logf("price scheduler: %d refreshed, %d skipped, %d historical, incomplete=%t", r.Refreshed, len(r.Skipped), r.Historical, r.HistoryIncomplete)
		}
	}
}
