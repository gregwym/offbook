package plaid

import (
	"context"
	"log"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// SyncScheduler polls active Items for accounts and each enabled data product.
type SyncScheduler struct {
	svc      *Service
	itemRepo repository.PlaidItemRepository
	acctRepo repository.AccountRepository
	// pause between items keeps a multi-item instance inside Plaid's
	// per-key rate limits — same rationale as prices.Scheduler.pause.
	pause time.Duration
	logf  func(format string, args ...any)
}

// NewSyncScheduler wires a scheduler over every active plaid_item
// (across every user) that itemRepo reports via ListAllActive. acctRepo is
// used only to decide whether an item's holdings are worth syncing (#369) —
// it never crosses user_id.
func NewSyncScheduler(svc *Service, itemRepo repository.PlaidItemRepository, acctRepo repository.AccountRepository) *SyncScheduler {
	return &SyncScheduler{
		svc:      svc,
		itemRepo: itemRepo,
		acctRepo: acctRepo,
		pause:    5 * time.Second,
		logf:     log.Printf,
	}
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

// RunOnce processes every active plaid_item across
// every user. Per-item isolation: one item's failure (network blip, revoked
// consent) is logged and counted, never aborting the pass for the rest —
// same rationale as prices.Scheduler.RunOnce. Temporary failures are retried
// on the next scheduled pass. TryStartSync skips items that are already
// syncing or need the owner to reconnect.
func (s *SyncScheduler) RunOnce(ctx context.Context) SyncScheduleResult {
	var res SyncScheduleResult
	if ctx.Err() != nil {
		return res
	}

	items, err := s.itemRepo.ListAllActive(ctx)
	if err != nil {
		s.logf("plaid sync scheduler: error=list_items")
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

		// Paused connections make no Plaid requests. Connections awaiting a
		// new sign-in are skipped for sync but their delayed reminder is
		// checked here, without contacting Plaid.
		if item.SyncPaused {
			res.Skipped++
			continue
		}
		if item.LastSyncStatus == "reauth_required" {
			res.Skipped++
			s.svc.notifyReauthReminderIfDue(ctx, item.UserID, item.ID)
			continue
		}

		previousStatus, err := s.itemRepo.TryStartSync(ctx, item.UserID, item.ID)
		if err != nil {
			s.logf("plaid sync scheduler: error=try_start")
			res.Failed++
			continue
		}
		if previousStatus == "" {
			res.Skipped++
			// It may have entered reauth_required after ListAllActive.
			s.svc.notifyReauthReminderIfDue(ctx, item.UserID, item.ID)
			continue
		}

		attempt := s.svc.forScheduledSync(previousStatus)
		accounts, err := attempt.discoverAccounts(ctx, item.UserID, item.PlaidItemID)
		if err != nil {
			s.logf("plaid sync: source=scheduled accounts=failed error=%s", syncErrorKind(err))
			res.AccountsFailed++
			res.Failed++
			continue
		}

		legacyHoldings := accounts.productAccess.unknown() && s.itemHasHoldings(ctx, item)
		if !accounts.syncsBankTransactions() && !accounts.syncsHoldings() && !legacyHoldings {
			if err := s.itemRepo.ReleaseSyncClaim(context.WithoutCancel(ctx), item.UserID, item.ID, previousStatus); err != nil {
				s.logf("plaid sync scheduler: error=release_claim")
				res.Failed++
			} else {
				res.Skipped++
			}
			continue
		}
		transactionsErr, holdingsErr, investmentErr := attempt.syncItemData(ctx, item.UserID, item.PlaidItemID, accounts, legacyHoldings, "scheduled")
		if holdingsErr != nil {
			res.HoldingsFailed++
		}
		if transactionsErr != nil || holdingsErr != nil || investmentErr != nil {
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
		s.logf("plaid sync scheduler: error=list_holdings_accounts")
		return false
	}
	for _, a := range accounts {
		if model.IsPortfolioAccountType(a.AccountType) {
			return true
		}
	}
	return false
}
