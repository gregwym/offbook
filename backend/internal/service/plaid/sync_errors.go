package plaid

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service"
)

// Sync-error management domain errors.
var (
	// ErrSyncErrorNotFound is returned for missing or already-resolved DLQ
	// rows. Handlers map to 404.
	ErrSyncErrorNotFound = errors.New("plaid sync error not found")

	// ErrSyncErrorReplay is returned when the raw_payload can't be replayed
	// (e.g., its account_id no longer maps to a local account). Handlers
	// surface this as 422 — the row stays unresolved so the owner can
	// dismiss or try again after fixing the underlying cause.
	ErrSyncErrorReplay = errors.New("plaid sync error cannot be retried")
)

// PlaidItemSummary embeds a PlaidItem and adds the unresolved DLQ count.
// Used by /plaid/items so the Settings page can render the badge without
// fanning out N+1 follow-up calls.
type PlaidItemSummary struct {
	model.PlaidItem
	HoldingsNotice       string        `json:"holdings_notice,omitempty"`
	UnresolvedSyncErrors int64         `json:"unresolved_sync_errors"`
	ReauthorizeFor       []LinkProduct `json:"reauthorize_for,omitempty"`
	NeedsRelinkReview    bool          `json:"needs_relink_review,omitempty"`
	ReplacesItemID       string        `json:"replaces_item_id,omitempty"`
	ReplacementPending   bool          `json:"replacement_pending,omitempty"`
	// TransactionsPending means Plaid has already granted transactions but
	// has not delivered the first batch yet (NOT_READY with no cursor).
	TransactionsPending bool `json:"transactions_pending,omitempty"`
}

// ListItemsWithSyncErrors returns every linked item for the user along
// with its unresolved DLQ count. Replaces the bare ListItems call when
// the frontend wants the badge.
func (s *Service) ListItemsWithSyncErrors(ctx context.Context, userID int64) ([]PlaidItemSummary, error) {
	if s == nil || s.itemRepo == nil {
		return nil, ErrNotConfigured
	}
	items, err := s.itemRepo.ListByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]PlaidItemSummary, 0, len(items))
	if len(items) == 0 {
		return out, nil
	}
	ids := make([]int64, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	counts := map[int64]int64{}
	if s.syncErrRepo != nil {
		counts, err = s.syncErrRepo.UnresolvedCountsByItems(ctx, userID, ids)
		if err != nil {
			return nil, fmt.Errorf("plaid: count sync errors: %w", err)
		}
	}
	linked := make([][]LinkProduct, len(items))
	for i, it := range items {
		linked[i], err = s.linkedAccountProducts(ctx, it)
		if err != nil {
			return nil, err
		}
	}
	live := s.liveItemProducts(ctx, items, linked)
	for i, it := range items {
		var replacesItemID string
		var replacementPending bool
		if s.db != nil {
			undo, pending, err := lookupReplacement(s.db.WithContext(logging.WithPrivateLogs(ctx)), it)
			if err != nil {
				return nil, err
			}
			replacementPending = pending
			if undo != nil {
				replacesItemID = undo.originalPlaidItemID
			}
		}
		var canRequest []LinkProduct
		if live[i].known {
			canRequest = linkConsentProducts(linked[i], live[i].access)
		}
		transactionsPending := live[i].known &&
			slices.Contains(linked[i], LinkTransactions) &&
			live[i].access.granted(LinkTransactions) &&
			(it.Cursor == nil || *it.Cursor == "")
		notice, holdingsOnly := service.HoldingsNotice(&it, nil)
		if holdingsOnly {
			it.LastSyncError = nil
		}
		out = append(out, PlaidItemSummary{
			HoldingsNotice:       notice,
			PlaidItem:            it,
			UnresolvedSyncErrors: counts[it.ID],
			ReauthorizeFor:       canRequest,
			NeedsRelinkReview:    it.LastSyncError != nil && strings.Contains(*it.LastSyncError, ErrRelinkReview.Error()),
			ReplacesItemID:       replacesItemID,
			ReplacementPending:   replacementPending,
			TransactionsPending:  transactionsPending,
		})
	}
	return out, nil
}

type liveItemProducts struct {
	known  bool
	access ItemProducts
}

// liveItemProducts reads Plaid's current product grants for every active item
// with linked local accounts. Reads run concurrently; any item whose token or
// provider read fails keeps permission unknown (no prompt) without failing
// the whole list.
func (s *Service) liveItemProducts(ctx context.Context, items []model.PlaidItem, linked [][]LinkProduct) []liveItemProducts {
	states := make([]liveItemProducts, len(items))
	if s == nil || s.client == nil || s.box == nil {
		return states
	}
	var wg sync.WaitGroup
	for i := range items {
		if items[i].Status != "active" || len(linked[i]) == 0 {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			tokenBytes, err := s.box.Decrypt(items[i].AccessTokenEnc)
			if err != nil {
				return
			}
			defer zeroBytes(tokenBytes)
			access, err := s.client.FetchItemProducts(ctx, string(tokenBytes))
			if err != nil || access.unknown() {
				return
			}
			states[i] = liveItemProducts{known: true, access: access}
		}(i)
	}
	wg.Wait()
	return states
}

// linkConsentProducts returns the linked products that Plaid supports on the
// Item and the user has not granted yet — exactly what an update-mode Link
// session should request. An unknown permission set yields no request.
func linkConsentProducts(linked []LinkProduct, access ItemProducts) []LinkProduct {
	if len(linked) == 0 || access.unknown() {
		return nil
	}
	var out []LinkProduct
	for _, product := range linked {
		supported := slices.Contains(access.Available, product) || slices.Contains(access.Products, product)
		if supported && !access.granted(product) {
			out = append(out, product)
		}
	}
	return out
}

// The last discovered accounts are the local hint. Link verifies which
// products are actually available on the same Item before requesting them.
func (s *Service) linkedAccountProducts(ctx context.Context, item model.PlaidItem) ([]LinkProduct, error) {
	if s.acctRepo == nil {
		return nil, nil
	}
	accounts, err := s.acctRepo.ListByPlaidItemID(logging.WithPrivateLogs(ctx), item.UserID, item.PlaidItemID)
	if err != nil {
		return nil, fmt.Errorf("plaid: check linked accounts: %w", err)
	}
	var bank, investment bool
	for _, account := range accounts {
		if !account.IsActive {
			continue
		}
		bank = bank || supportsBankTransactions(account.AccountType)
		investment = investment || model.IsPortfolioAccountType(account.AccountType)
	}
	if s.db != nil {
		var accountTypes []string
		if err := pendingReplacementBindings(s.db.WithContext(logging.WithPrivateLogs(ctx)), item.UserID).
			Where("original.id = ? AND original.deleted_at IS NULL AND original.status = ?", item.ID, "active").Distinct("a.account_type").Pluck("a.account_type", &accountTypes).Error; err != nil {
			return nil, fmt.Errorf("plaid: check original accounts: %w", err)
		}
		for _, accountType := range accountTypes {
			bank = bank || supportsBankTransactions(accountType)
			investment = investment || model.IsPortfolioAccountType(accountType)
		}
	}
	var products []LinkProduct
	if bank {
		products = append(products, LinkTransactions)
	}
	if investment {
		products = append(products, LinkInvestments)
	}
	return products, nil
}

func supportsBankTransactions(accountType string) bool {
	switch accountType {
	case "checking", "savings", "credit_card", "loan":
		return true
	default:
		return false
	}
}

// ListSyncErrors returns DLQ rows for the given item. unresolvedOnly = true
// hides retried/dismissed rows. Item ownership is verified before the
// listing — a 404 here means "not your item" or "no such item".
func (s *Service) ListSyncErrors(ctx context.Context, userID int64, plaidItemID string, unresolvedOnly bool) ([]model.PlaidSyncError, error) {
	if s == nil || s.itemRepo == nil || s.syncErrRepo == nil {
		return nil, ErrNotConfigured
	}
	item, err := s.itemRepo.GetByPlaidItemID(ctx, userID, plaidItemID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrItemNotFound
		}
		return nil, err
	}
	rows, err := s.syncErrRepo.ListByItem(ctx, userID, item.ID, unresolvedOnly)
	if err != nil {
		return nil, fmt.Errorf("plaid: list sync errors: %w", err)
	}
	if rows == nil {
		rows = []model.PlaidSyncError{}
	}
	return rows, nil
}

// DismissSyncError marks a DLQ row resolved without retrying it. Idempotent
// at the repo layer — a second click returns ErrSyncErrorNotFound rather
// than reaping the prior resolution timestamp.
func (s *Service) DismissSyncError(ctx context.Context, userID, errorID int64) error {
	if s == nil || s.syncErrRepo == nil {
		return ErrNotConfigured
	}
	err := s.syncErrRepo.MarkResolved(ctx, userID, errorID, model.ResolutionDismissed, time.Now().UTC())
	if errors.Is(err, repository.ErrNotFound) {
		return ErrSyncErrorNotFound
	}
	return err
}

type syncErrorPayload struct {
	PlaidTransaction
	SourceProviderID string `json:"source_provider_id,omitempty"`
	SourceDigest     string `json:"source_digest,omitempty"`
}

// RetrySyncError replays raw_payload through the same mapping path as a
// live sync. On success the row is marked resolved=retried_ok. On failure
// the row stays unresolved (no second DLQ row — that would multiply forever
// across retries).
//
// Wrapped in one transaction so the txn-insert and resolution flip commit
// together; a mid-flight failure leaves the row exactly as it was.
func (s *Service) RetrySyncError(ctx context.Context, userID, errorID int64) error {
	if s == nil || s.syncErrRepo == nil || s.txRepo == nil || s.acctRepo == nil || s.db == nil {
		return ErrNotConfigured
	}
	row, err := s.syncErrRepo.Get(ctx, userID, errorID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return ErrSyncErrorNotFound
		}
		return err
	}
	if row.ResolvedAt != nil {
		return ErrSyncErrorNotFound
	}

	var payload syncErrorPayload
	if err := json.Unmarshal(row.RawPayload, &payload); err != nil {
		return fmt.Errorf("%w: bad raw_payload: %v", ErrSyncErrorReplay, err)
	}
	pt := payload.PlaidTransaction

	userRules, err := s.loadUserRules(ctx, userID)
	if err != nil {
		return err
	}

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockPlaidLedger(ctx, tx, userID); err != nil {
			return err
		}
		item, err := repository.NewPlaidItemRepository(tx).GetByID(ctx, userID, row.PlaidItemID)
		if err != nil {
			return err
		}
		state, err := loadItemHistory(tx, userID, item.ID)
		if err != nil {
			return err
		}
		link := state.accounts[pt.PlaidAccountID]
		if link.Retired || (link.RelinkedAt != nil && !link.HistoryVerified) {
			return ErrRelinkReview
		}
		txRepo := repository.NewTransactionRepository(tx)
		acctRepo := repository.NewAccountRepository(tx)
		syncErrRepo := repository.NewPlaidSyncErrorRepository(tx)
		ref, err := resolveAccount(ctx, acctRepo, userID, item.PlaidItemID, pt.PlaidAccountID, map[string]accountRef{})
		if err != nil {
			return fmt.Errorf("%w: %v", ErrSyncErrorReplay, err)
		}

		undone, err := loadBankUndos(tx, item, []PlaidTransaction{pt})
		if err != nil {
			return err
		}
		if undone.ignore(pt) {
			return ErrSyncErrorReplay
		}

		organizer := service.ImportOrganizer(ctx, tx, userID)
		// Resurrect-aware insert path, mirroring SyncTransactions.
		soft, err := txRepo.FindSoftDeletedByPlaidTransactionIDs(ctx, userID, []string{pt.PlaidTransactionID})
		if err != nil {
			return fmt.Errorf("plaid: retry lookup soft-deleted: %w", err)
		}
		wroteLedger := true
		if len(soft) > 0 {
			if soft[0].AccountID != ref.ID {
				return ErrSyncErrorReplay
			}
			merged, err := s.mergeSynced(tx, soft[0], pt, ref, userRules, organizer)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrSyncErrorReplay, err)
			}
			ReviveSoftDeleted(soft[0], &merged, time.Now())
			if err := txRepo.ResurrectByPlaidTransactionID(ctx, userID, pt.PlaidTransactionID, merged); err != nil {
				return fmt.Errorf("%w: %v", ErrSyncErrorReplay, err)
			}
		} else {
			mapped, err := MapPlaidTransaction(pt, userID, ref.ID, ref.AssetID, s.catMapper, userRules)
			if err != nil {
				return fmt.Errorf("%w: %v", ErrSyncErrorReplay, err)
			}
			organizer.FinishBankImport(&mapped, pt.PFCPrimary, pt.PFCDetailed, pt.PFCConfidence)
			inserted, err := txRepo.CreateBatch(ctx, []model.Transaction{mapped})
			if err != nil {
				return fmt.Errorf("%w: %v", ErrSyncErrorReplay, err)
			}
			wroteLedger = inserted > 0
		}
		if wroteLedger && payload.SourceDigest != "" {
			source := plaidsource.Row{
				UserID: userID, PlaidItemID: item.ID, ProviderAccountID: pt.PlaidAccountID,
				ProviderID: payload.SourceProviderID, PayloadDigest: payload.SourceDigest,
			}
			if err := plaidsource.New(tx).LinkRetry(ctx, source, ref.ID, pt.PlaidTransactionID); err != nil {
				return fmt.Errorf("plaid: link retried source record: %w", err)
			}
		}

		if err := syncErrRepo.MarkResolved(ctx, userID, errorID, model.ResolutionRetriedOK, time.Now().UTC()); err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				// Lost a race with another dismiss — the txn still got
				// inserted; bubble up so the user can refresh and see it.
				return ErrSyncErrorNotFound
			}
			return err
		}
		return nil
	})
}

// looksLikeNumericOverflow lets the retry handler distinguish "data still
// bad" from "replay infra broken" so the UI can render a useful message.
// Kept here (not in service.go) because it's only used by retry.
//
//nolint:unused // reserved for richer retry-error classification (see #80 follow-up)
func looksLikeNumericOverflow(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "numeric field overflow") || strings.Contains(msg, "value out of range")
}
