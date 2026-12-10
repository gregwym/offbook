package plaid

import (
	"context"
	"log"
	"math/rand"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// SyncScheduler polls active Items for accounts and each enabled data product.
type SyncScheduler struct {
	svc      *Service
	itemRepo repository.PlaidItemRepository
	acctRepo repository.AccountRepository
	// jitter randomizes each run's start within this window so a
	// self-hosted instance doesn't call Plaid at the exact same wall-clock
	// moment every day.
	jitter time.Duration
	// pause between items keeps a multi-item instance inside Plaid's
	// per-key rate limits — same rationale as prices.Scheduler.pause.
	pause time.Duration
	logf  func(format string, args ...any)
}

// NewSyncScheduler wires a daily-pass scheduler over every active plaid_item
// (across every user) that itemRepo reports via ListAllActive. acctRepo is
// used only to decide whether an item's holdings are worth syncing (#369) —
// it never crosses user_id.
func NewSyncScheduler(svc *Service, itemRepo repository.PlaidItemRepository, acctRepo repository.AccountRepository) *SyncScheduler {
	return &SyncScheduler{
		svc:      svc,
		itemRepo: itemRepo,
		acctRepo: acctRepo,
		jitter:   30 * time.Minute,
		pause:    5 * time.Second,
		logf:     log.Printf,
	}
}

// WithJitter overrides the pre-run randomized delay (tests).
func (s *SyncScheduler) WithJitter(d time.Duration) *SyncScheduler {
	s.jitter = d
	return s
}

// WithPause overrides the between-items pause (tests).
func (s *SyncScheduler) WithPause(d time.Duration) *SyncScheduler {
	s.pause = d
	return s
}

// SyncScheduleResult summarizes one scheduled pass across active Items.
type SyncScheduleResult struct {
	Synced         int
	Skipped        int
	Failed         int
	AccountsFailed int
	HoldingsFailed int
}

// RunOnce sleeps a random jitter, then drains every active plaid_item across
// every user. Per-item isolation: one item's failure (network blip, revoked
// consent) is logged and counted, never aborting the pass for the rest —
// same rationale as prices.Scheduler.RunOnce. Temporary failures are retried
// on the next scheduled pass. TryStartSync skips items that are already
// syncing or need the owner to reconnect.
func (s *SyncScheduler) RunOnce(ctx context.Context) SyncScheduleResult {
	var res SyncScheduleResult
	if s.jitter > 0 {
		select {
		case <-ctx.Done():
			return res
		case <-time.After(time.Duration(rand.Int63n(int64(s.jitter)))):
		}
	}

	items, err := s.itemRepo.ListAllActive(ctx)
	if err != nil {
		s.logf("plaid sync scheduler: list items: %v", err)
		return res
	}

	for i, item := range items {
		if i > 0 && s.pause > 0 {
			select {
			case <-ctx.Done():
				return res
			case <-time.After(s.pause):
			}
		}

		previousStatus, err := s.itemRepo.TryStartSync(ctx, item.UserID, item.ID)
		if err != nil {
			s.logf("plaid sync scheduler: item %s (user %d): try-start: %v", item.PlaidItemID, item.UserID, err)
			res.Failed++
			continue
		}
		if previousStatus == "" {
			res.Skipped++
			continue
		}

		attempt := s.svc.forScheduledSync(previousStatus)
		accounts, err := attempt.SyncAccounts(ctx, item.UserID, item.PlaidItemID)
		if err != nil {
			s.logf("plaid sync scheduler: item %s (user %d): sync-accounts: %v", item.PlaidItemID, item.UserID, err)
			res.AccountsFailed++
			res.Failed++
			continue
		}

		legacyHoldings := len(accounts.Products) == 0 && s.itemHasHoldings(ctx, item)
		result, transactionsErr, holdingsErr := attempt.syncItemData(ctx, item.UserID, item.PlaidItemID, accounts, legacyHoldings)
		if transactionsErr != nil {
			s.logf("plaid sync scheduler: item %s (user %d): sync-transactions: %v", item.PlaidItemID, item.UserID, transactionsErr)
		}
		if holdingsErr != nil {
			s.logf("plaid sync scheduler: item %s (user %d): sync-holdings: %v", item.PlaidItemID, item.UserID, holdingsErr)
			res.HoldingsFailed++
		}
		if result.Inserted > 0 || result.Modified > 0 || result.Removed > 0 || result.Failed > 0 {
			s.logf("plaid sync scheduler: item %s (user %d): %d inserted, %d modified, %d removed, %d failed",
				item.PlaidItemID, item.UserID, result.Inserted, result.Modified, result.Removed, result.Failed)
		}
		if transactionsErr != nil || holdingsErr != nil {
			res.Failed++
			continue
		}
		res.Synced++
	}
	return res
}

// Keep the status before the claim for the whole attempt. A successful
// transactions step alone does not end an outage if holdings still fail.
func (s *Service) forScheduledSync(previousStatus string) *Service {
	if previousStatus != "error" || s == nil {
		return s
	}
	retry := *s
	retry.continuingSyncError = true
	return &retry
}

func (s *SyncScheduler) itemHasHoldings(ctx context.Context, item model.PlaidItem) bool {
	if s.acctRepo == nil {
		return false
	}
	accounts, err := s.acctRepo.ListByPlaidItemID(ctx, item.UserID, item.PlaidItemID)
	if err != nil {
		s.logf("plaid sync scheduler: item %s (user %d): list accounts for holdings gate: %v", item.PlaidItemID, item.UserID, err)
		return false
	}
	for _, a := range accounts {
		if model.IsPortfolioAccountType(a.AccountType) {
			return true
		}
	}
	return false
}
