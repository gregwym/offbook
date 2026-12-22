package plaid

import (
	"context"
	"fmt"
	"time"

	"github.com/plaid/plaid-go/v40/plaid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// SyncTransactionsResult counts what one drain did. Resurrected entries were
// deleted and came back (#63). Failed rows are in plaid_sync_errors; the
// others still commit and the sync position still advances (ADR-0011).
type SyncTransactionsResult struct {
	Inserted    int64
	Resurrected int
	Modified    int
	Removed     int
	Failed      int
}

// bankDrain is everything the bank reported since the last sync.
type bankDrain struct {
	added, modified []PlaidTransaction
	removed         []RemovedPlaidTransaction
	sources         []*sourceCapture
	start, end      string // sync positions
	status          plaid.TransactionsUpdateStatus
}

// complete reports that the bank finished sending its history.
func (d bankDrain) complete() bool {
	return d.status == plaid.TRANSACTIONSUPDATESTATUS_HISTORICAL_UPDATE_COMPLETE
}

// drainBank reads every page before anything is written, so that a failure
// halfway leaves the ledger as it was.
func (s *Service) drainBank(ctx context.Context, item *model.PlaidItem, daysRequested int, diagnostic *transactionSyncLog) (bankDrain, error) {
	var d bankDrain
	if item.Cursor != nil {
		d.start = *item.Cursor
	}
	diagnostic.hadCursor = d.start != ""
	token, err := s.accessToken(item)
	if err != nil {
		return d, err
	}
	diagnostic.phase = "provider_failed"
	for d.end = d.start; ; daysRequested = 0 {
		page, err := s.client.SyncTransactions(ctx, token, d.end, daysRequested)
		if err != nil {
			return d, err
		}
		d.added = append(d.added, page.Added...)
		d.modified = append(d.modified, page.Modified...)
		d.removed = append(d.removed, page.Removed...)
		d.sources = appendBankSources(d.sources, page)
		diagnostic.observe(page)
		d.status, d.end = page.UpdateStatus, page.NextCursor
		if !page.HasMore {
			return d, nil
		}
	}
}

// syncTransactions imports what the bank reported since the last sync, or its
// whole history when there is no sync position yet.
func (s *Service) syncTransactions(ctx context.Context, userID int64, plaidItemID string, daysRequested int, diagnostic *transactionSyncLog, reportedCash map[string]decimal.Decimal) (result SyncTransactionsResult, retErr error) {
	ctx = logging.WithPrivateLogs(ctx)
	diagnostic.phase = "setup_failed"
	if !s.Configured() || s.acctRepo == nil || s.txRepo == nil || s.syncErrRepo == nil || s.db == nil {
		return result, ErrNotConfigured
	}
	item, err := findItem(ctx, s.itemRepo, userID, plaidItemID)
	if err != nil {
		return result, err
	}
	// The status must settle even when the request is cancelled: a connection
	// left 'syncing' is skipped by every later sync.
	statusCtx := context.WithoutCancel(ctx)
	if err := s.itemRepo.UpdateSyncStatus(statusCtx, userID, item.ID, "syncing", nil); err != nil {
		return result, fmt.Errorf("plaid: mark syncing: %w", err)
	}
	defer func() {
		if r := recover(); r != nil {
			s.recordSyncFailure(statusCtx, item, fmt.Errorf("panic during sync: %v", r))
			panic(r)
		}
		if retErr != nil {
			s.recordSyncFailure(statusCtx, item, retErr)
		}
	}()

	drain, err := s.drainBank(ctx, item, daysRequested, diagnostic)
	if err != nil {
		return result, err
	}
	diagnostic.phase = "import_failed"
	rules, err := s.loadUserRules(ctx, userID)
	if err != nil {
		return result, err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
			return err
		}
		items := repository.NewPlaidItemRepository(tx)
		current, err := items.GetByID(ctx, userID, item.ID)
		if err != nil {
			return err
		}
		if err := matchBankSources(ctx, tx, item, drain.sources); err != nil {
			return err
		}
		if (current.Cursor == nil && drain.start != "") || (current.Cursor != nil && *current.Cursor != drain.start) {
			// Another sync moved the position since this one started reading.
			for _, source := range drain.sources {
				source.outcome("ignored", "cursor_already_advanced")
			}
			return persistSourceCaptures(ctx, tx, item, drain.sources)
		}
		accounts, err := loadItemAccounts(tx, item)
		if err != nil {
			return err
		}
		b := s.newBankImport(ctx, tx, item, accounts, rules, diagnostic)
		b.replay = drain.start == ""
		if err := b.run(drain); err != nil {
			return err
		}
		if err := b.reconcile(drain, reportedCash); err != nil {
			return err
		}
		if err := persistSourceCaptures(ctx, tx, item, drain.sources); err != nil {
			return err
		}
		result = b.result
		if err := items.UpdateCursor(ctx, userID, item.ID, drain.end, time.Now().UTC()); err != nil {
			return fmt.Errorf("plaid: persist cursor: %w", err)
		}
		if result.Failed > 0 {
			msg := fmt.Sprintf("%d row(s) failed to import; see Linked Institutions", result.Failed)
			return items.UpdateSyncStatus(ctx, userID, item.ID, "ok_with_errors", &msg)
		}
		return nil
	})
	if err != nil {
		diagnostic.creditImported = 0 // The transaction rolled back.
		return SyncTransactionsResult{}, err
	}
	diagnostic.phase = "complete"
	if result.Inserted > 0 || result.Modified > 0 {
		service.NotifyClassificationWork()
	}
	return result, nil
}

// reconcile compares the balances the bank reported with the entries now in
// the ledger.
func (b *bankImport) reconcile(drain bankDrain, reported map[string]decimal.Decimal) error {
	accounts, err := repository.NewAccountRepository(b.tx).ListByPlaidItemID(b.ctx, b.item.UserID, b.item.PlaidItemID)
	if err != nil {
		return err
	}
	for _, account := range accounts {
		if !account.IsActive || model.IsPortfolioAccountType(account.AccountType) || account.PlaidAccountID == nil {
			continue
		}
		var report *decimal.Decimal
		if quantity, ok := reported[*account.PlaidAccountID]; ok {
			report = &quantity
		}
		fresh := b.fresh[account.ID]
		if account.AccountType == "credit_card" {
			if err := reconcileCard(b.ctx, b.tx, account, report, fresh, drain.status == plaid.TRANSACTIONSUPDATESTATUS_NOT_READY); err != nil {
				return err
			}
			continue
		}
		if len(fresh) > 0 {
			if err := extendAutomaticOpening(b.ctx, b.tx, account.UserID, account.ID, account.PrimaryQuoteAssetID, fresh, false); err != nil {
				return err
			}
		}
		// The balance was read before this drain. A posting or reversal can
		// clear the last pending row after that, leaving a stale first report.
		// Older responses without an update status keep their existing behavior.
		deferOpening := (drain.status != "" && !drain.complete()) || b.pendingCleared[account.ID]
		if err := reconcileCash(b.ctx, b.rows, repository.NewBalanceObservationRepository(b.tx), repository.NewPositionRepository(b.tx), account, report, deferOpening); err != nil {
			return err
		}
	}
	return nil
}

// A first observation fixes the opening, even for an exact match. Wait until
// the opening no longer depends on whether current includes pending activity.
// Established accounts still record every report for comparison (ADR-0024).
func cashReportReady(ctx context.Context, rows repository.TransactionRepository, acct model.Account, asOf time.Time, deferOpening bool) (bool, error) {
	anchored, err := rows.HasBalanceHistory(ctx, acct.UserID, acct.ID, acct.PrimaryQuoteAssetID)
	if err != nil || anchored || deferOpening {
		return anchored, err
	}
	entries, err := rows.ListByAccountAndAsset(ctx, acct.UserID, acct.ID, acct.PrimaryQuoteAssetID)
	if err != nil {
		return false, err
	}
	pending := decimal.Zero
	day := asOf.UTC().Format(time.DateOnly)
	for _, row := range entries {
		if row.Pending && row.Source == "plaid" && row.TransactionDate.Format(time.DateOnly) <= day {
			pending = pending.Add(row.Amount)
		}
	}
	return pending.IsZero(), nil
}

// A transactions-only drain has no new report. Never recycle a cached
// ledger position as if it came from the institution.
func reconcileCash(ctx context.Context, rows repository.TransactionRepository, obs repository.BalanceObservationRepository, positions repository.PositionRepository, acct model.Account, report *decimal.Decimal, deferOpening bool) error {
	if report != nil {
		now := time.Now().UTC()
		ready, err := cashReportReady(ctx, rows, acct, now, deferOpening)
		if err != nil {
			return err
		}
		if ready {
			if _, err := service.ReconcilePosition(ctx, rows, obs, acct.UserID, acct.ID, acct.PrimaryQuoteAssetID, *report, now, "plaid"); err != nil {
				return err
			}
		}
	}
	qty, err := rows.FoldQuantity(ctx, acct.UserID, acct.ID, acct.PrimaryQuoteAssetID)
	if err != nil {
		return err
	}
	return positions.Upsert(ctx, &model.Position{UserID: acct.UserID, AccountID: acct.ID, AssetID: acct.PrimaryQuoteAssetID, Quantity: qty})
}
