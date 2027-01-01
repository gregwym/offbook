package plaid

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/apierror"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/service"
)

// bankImport books bank and card records inside one database transaction. A
// sync and the retry of a failed record both go through it.
type bankImport struct {
	s        *Service
	ctx      context.Context
	tx       *gorm.DB
	item     *model.PlaidItem
	accounts itemAccounts
	filer    *service.Filer
	log      *transactionSyncLog
	rows     repository.TransactionRepository

	// replay: the bank is sending the whole history from the start.
	replay bool
	// taken holds IDs that now belong to entries of an earlier connection.
	taken map[string]bool

	// waiting holds the records of this sync that come after the current one.
	waiting        []PlaidTransaction
	refs           map[string]accountRef
	pendingCleared map[int64]bool    // accounts that had a pending entry settle
	fresh          map[int64][]int64 // new posted entries, by account
	result         SyncTransactionsResult
}

func (s *Service) newBankImport(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, accounts itemAccounts, log *transactionSyncLog) (*bankImport, error) {
	filer, err := service.LoadFiler(ctx, tx, item.UserID, repository.AccountsWithHidden(item.UserID))
	if err != nil {
		return nil, err
	}
	return &bankImport{
		s: s, ctx: ctx, tx: tx, item: item, accounts: accounts, log: log,
		filer: filer, rows: repository.NewTransactionRepository(tx),
		taken: map[string]bool{}, refs: map[string]accountRef{}, pendingCleared: map[int64]bool{}, fresh: map[int64][]int64{},
	}, nil
}

func (b *bankImport) run(d bankDrain) error {
	prepareSourceCaptures(d.sources, b.accounts)
	closed := func(pt PlaidTransaction) bool { return !b.accounts.open(pt.PlaidAccountID) }
	added := slices.DeleteFunc(slices.Clone(d.added), closed)
	modified := slices.DeleteFunc(slices.Clone(d.modified), closed)
	if err := b.linkHistory(d.complete(), added, modified); err != nil {
		return err
	}
	// Look for undone entries in both streams before booking anything.
	undone, err := loadBankUndos(b.tx, b.item, added, modified)
	if err != nil {
		return err
	}
	for _, pt := range slices.Concat(added, modified) {
		if ref, err := b.account(pt.PlaidAccountID); err == nil && pt.Amount != nil && fitsLedgerAmount(*pt.Amount) {
			pt.source.row.AssetID, pt.source.row.Amount = ref.AssetID, pt.Amount.Neg()
		}
	}
	added = slices.DeleteFunc(added, undone.ignore)
	modified = slices.DeleteFunc(modified, undone.ignore)
	// A pending entry has to exist before the posting that settles it.
	slices.SortStableFunc(added, func(x, y PlaidTransaction) int { return cmp.Compare(settled(x), settled(y)) })
	records := slices.Concat(added, modified)
	for i, pt := range records {
		b.waiting = records[i+1:]
		if err := b.try(pt, i >= len(added)); err != nil {
			return err
		}
	}
	for _, removal := range d.removed {
		if err := b.remove(removal); err != nil {
			return err
		}
	}
	return nil
}

func settled(pt PlaidTransaction) int {
	if pt.Pending {
		return 0
	}
	return 1
}

// linkHistory finds the entries an earlier connection imported for the
// accounts this one took over.
func (b *bankImport) linkHistory(complete bool, streams ...[]PlaidTransaction) error {
	reported := make(map[string][]historyRow)
	for _, stream := range streams {
		for _, pt := range stream {
			link := b.accounts.takeover(pt.PlaidAccountID)
			date, err := time.Parse(time.DateOnly, pt.Date)
			if link == nil || pt.Amount == nil || err != nil {
				continue
			}
			// A posting whose pending entry is here settles that one.
			if pending, err := b.find(*link.AccountID, pt.PendingTransactionID); err != nil {
				return err
			} else if pending != nil {
				continue
			}
			ref, err := b.account(pt.PlaidAccountID)
			if err != nil {
				return err
			}
			reported[pt.PlaidAccountID] = append(reported[pt.PlaidAccountID], historyRow{pt.PlaidTransactionID, date, pt.Name, ref.Symbol, pt.Amount.Neg(), pt.source})
		}
	}
	for id := range b.accounts.links {
		link := b.accounts.takeover(id)
		if link == nil || model.IsPortfolioAccountType(link.AccountType) {
			continue
		}
		matched, err := linkHistory(b.ctx, b.tx, *link, reported[id], complete)
		if err != nil {
			return err
		}
		for id := range matched {
			b.taken[id] = true
		}
	}
	return nil
}

// try books one record. A record that cannot be booked is kept for the owner
// to retry, and does not hold up the others (ADR-0011).
func (b *bankImport) try(pt PlaidTransaction, correction bool) error {
	cause := b.tx.Transaction(func(*gorm.DB) error { return b.book(pt, correction) })
	if cause == nil {
		return nil
	}
	code := rowErrorCode(cause)
	pt.source.outcome(model.SourceFailed, code)
	pt.source.row.TransactionID, pt.source.saved = nil, false // rolled back
	digest, err := pt.source.digest()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(syncErrorPayload{PlaidTransaction: pt, SourceProviderID: pt.source.row.SourceKey, SourceDigest: digest})
	if err != nil {
		return err
	}
	if err := repository.NewPlaidSyncErrorRepository(b.tx).Create(b.ctx, &model.PlaidSyncError{
		UserID: b.item.UserID, PlaidItemID: b.item.ID, PlaidTransactionID: strPtr(pt.PlaidTransactionID), RawPayload: raw,
		ErrorCode: code, ErrorMessage: capErrorMessage(apierror.PublicMessage(cause)), OccurredAt: time.Now().UTC(),
	}); err != nil {
		return fmt.Errorf("plaid: write DLQ row: %w", err)
	}
	b.result.Failed++
	b.log.rowFailed(code)
	return nil
}

// rowErrorCode groups failures by what can be done about them.
func rowErrorCode(err error) string {
	msg := err.Error()
	_, invalid := errors.AsType[invalidBankRow](err)
	switch {
	case errors.Is(err, errNoBankAccount):
		return model.PlaidSyncErrorCodeMapping
	case errors.Is(err, errBankAmountRange), strings.Contains(msg, "numeric field overflow"), strings.Contains(msg, "value out of range"):
		return model.PlaidSyncErrorCodeDecimalOverflow
	case invalid:
		return model.PlaidSyncErrorCodeValidation
	default:
		return model.PlaidSyncErrorCodeDB
	}
}

// book puts one record in the ledger: a new entry, a correction of the one it
// belongs to, or nothing when it is already there.
func (b *bankImport) book(pt PlaidTransaction, correction bool) error {
	ref, err := b.account(pt.PlaidAccountID)
	if err != nil {
		return err
	}
	pt.source.bind(ref.ID, nil)
	entry, err := b.find(ref.ID, pt.PlaidTransactionID)
	switch {
	case err != nil:
		return err
	case entry == nil:
		return b.bookNew(pt, ref)
	case entry.DeletedAt.Valid:
		return b.revive(*entry, pt)
	}
	pt.source.bind(ref.ID, entry)
	if err := b.dropPending(pt, *entry); err != nil {
		return err
	}
	switch {
	case correction && !pt.source.alreadyBooked(*entry), !correction && supersedes(pt, *entry):
		return b.correct(*entry, pt)
	default:
		pt.source.outcome(model.SourceIgnored, sources.DuplicateAdded)
		return nil
	}
}

// dropPending removes a pending entry the bank only now says became a posted
// one that is already here.
func (b *bankImport) dropPending(pt PlaidTransaction, posted model.Transaction) error {
	pending, err := b.find(*pt.source.row.AccountID, pt.PendingTransactionID)
	if err != nil || pending == nil || pending.DeletedAt.Valid || pending.ID == posted.ID {
		return err
	}
	return b.remove(RemovedPlaidTransaction{PlaidTransactionID: pt.PendingTransactionID, PlaidAccountID: pt.PlaidAccountID})
}

// supersedes reports whether a repeated record says something newer than the
// entry: it settled a pending one, or the bank changed it while Offbook was
// not looking. An old version sent again must not undo a correction.
func supersedes(pt PlaidTransaction, entry model.Transaction) bool {
	return (entry.Pending && !pt.Pending) || pt.source.revised
}

// find returns the entry a bank ID stands for, also when it is deleted or the
// owner moved it to another account.
func (b *bankImport) find(accountID int64, id string) (*model.Transaction, error) {
	if id == "" {
		return nil, nil
	}
	return b.findIn([]int64{accountID}, id)
}

func (b *bankImport) findIn(accountIDs []int64, id string) (*model.Transaction, error) {
	found, err := sources.New(b.tx).Entries(b.ctx, b.item.UserID, accountIDs, []string{id})
	for _, booked := range found {
		if booked.Entry.ID != 0 {
			return &booked.Entry, err
		}
	}
	return nil, err
}

func (b *bankImport) bookNew(pt PlaidTransaction, ref accountRef) error {
	if pt.PendingTransactionID != "" && pt.PendingTransactionID != pt.PlaidTransactionID {
		b.pendingCleared[ref.ID] = true
		pending, err := b.find(ref.ID, pt.PendingTransactionID)
		if err != nil {
			return err
		}
		if pending != nil {
			return b.settle(*pending, pt)
		}
		if err := service.WithdrawProviderEvidence(b.tx, b.item.UserID, []int64{ref.ID}, pt.PendingTransactionID); err != nil {
			return err
		}
	}
	row, err := MapPlaidTransaction(pt, b.item.UserID, ref.ID, ref.AssetID)
	if err != nil {
		return err
	}
	if held, err := service.ReviewProviderActivity(b.ctx, b.tx, &pt.source.row, &row, nil, b.lookalikes(pt), false); err != nil {
		return err
	} else if held != nil {
		return pt.source.hold(b.ctx, b.tx, held)
	}
	b.filer.File(&row, pt.bank())
	if err := b.rows.Create(b.ctx, &row); err != nil {
		return err
	}
	b.result.Inserted++
	if !row.Pending {
		b.fresh[ref.ID] = append(b.fresh[ref.ID], row.ID)
	}
	return b.booked(pt, row, "")
}

// lookalikes are the records still to come that could be the same statement
// line as this one.
func (b *bankImport) lookalikes(pt PlaidTransaction) []service.Arrival {
	var out []service.Arrival
	seen := map[string]bool{pt.PlaidTransactionID: true}
	for _, next := range b.waiting {
		if next.Pending || seen[next.PlaidTransactionID] || next.PlaidAccountID != pt.PlaidAccountID || next.Date != pt.Date ||
			next.Amount == nil || !next.Amount.Equal(*pt.Amount) {
			continue
		}
		seen[next.PlaidTransactionID] = true
		out = append(out, service.Arrival{ID: next.PlaidTransactionID, PendingID: next.PendingTransactionID, Description: next.Name})
	}
	return out
}

// settle turns a pending entry into the posted one, which has another ID, so
// that what the owner did to it stays (#690, #696).
func (b *bankImport) settle(pending model.Transaction, pt PlaidTransaction) error {
	merged, err := b.merge(pending, pt)
	if err != nil {
		return err
	}
	if pending.DeletedAt.Valid {
		ReviveSoftDeleted(pending, &merged, time.Now())
	}
	if err := b.tx.Unscoped().Save(&merged).Error; err != nil {
		return err
	}
	if pending.DeletedAt.Valid {
		b.result.Resurrected++
	} else {
		b.result.Modified++
	}
	return b.booked(pt, merged, "replaced_pending")
}

func (b *bankImport) correct(entry model.Transaction, pt PlaidTransaction) error {
	merged, err := b.merge(entry, pt)
	if err != nil {
		return err
	}
	if !merged.Amount.Equal(entry.Amount) || !merged.TransactionDate.Equal(entry.TransactionDate) {
		if supported, err := service.HasSupportingEvidence(b.tx, b.item.UserID, entry.ID); err != nil {
			return err
		} else if supported {
			pt.source.outcome(model.SourceReview, "conflicting_evidence")
			return nil
		}
	}
	if entry.Pending && !merged.Pending {
		b.pendingCleared[entry.AccountID] = true
	}
	if err := b.tx.Save(&merged).Error; err != nil {
		return err
	}
	b.result.Modified++
	return b.booked(pt, merged, "modified")
}

// revive brings a deleted entry back because the bank reports it again. One
// the owner deleted stays deleted when the bank only repeats its history.
func (b *bankImport) revive(entry model.Transaction, pt PlaidTransaction) error {
	bySync := entry.DeletedBy != nil && *entry.DeletedBy == model.DeletedBySync
	if (b.replay || b.taken[pt.PlaidTransactionID]) && !bySync {
		pt.source.bind(*pt.source.row.AccountID, &entry)
		pt.source.outcome(model.SourceIgnored, "linked_ledger_entry_deleted")
		return nil
	}
	merged, err := b.merge(entry, pt)
	if err != nil {
		return err
	}
	if !pt.Pending && (entry.Pending || pt.PendingTransactionID != "") {
		b.pendingCleared[entry.AccountID] = true
	}
	ReviveSoftDeleted(entry, &merged, time.Now())
	if err := b.tx.Unscoped().Save(&merged).Error; err != nil {
		return err
	}
	b.result.Resurrected++
	return b.booked(pt, merged, "restored")
}

func (b *bankImport) booked(pt PlaidTransaction, entry model.Transaction, reason string) error {
	if err := b.refreshMoved(entry, *pt.source.row.AccountID); err != nil {
		return err
	}
	b.log.imported(pt, 1)
	return pt.source.claim(b.ctx, b.tx, &entry, nil, reason)
}

// refreshMoved updates the balance of an entry the owner moved to an account
// this connection does not reconcile.
func (b *bankImport) refreshMoved(entry model.Transaction, reported int64) error {
	if entry.AccountID == reported {
		return nil
	}
	return refreshInvestmentPosition(b.ctx, b.tx, b.rows, b.item.UserID, observedPositionKey{entry.AccountID, entry.AssetID})
}

// remove deletes an entry the bank took back, unless a statement also shows
// it.
func (b *bankImport) remove(removal RemovedPlaidTransaction) error {
	id := removal.PlaidTransactionID
	if id == "" {
		removal.source.outcome(model.SourceFailed, "missing_provider_id")
		return nil
	}
	b.result.Removed++
	if removal.PlaidAccountID != "" && !b.accounts.open(removal.PlaidAccountID) {
		return nil
	}
	accounts := b.tx.Model(&model.Account{}).Where("user_id = ? AND (plaid_item_id = ? OR plaid_item_id IS NULL)", b.item.UserID, b.item.PlaidItemID)
	if removal.PlaidAccountID != "" {
		accounts = accounts.Where("plaid_account_id = ?", removal.PlaidAccountID)
	}
	var owned []int64
	if err := accounts.Pluck("id", &owned).Error; err != nil {
		return err
	}
	if err := service.WithdrawProviderEvidence(b.tx, b.item.UserID, owned, id); err != nil {
		return err
	}
	entry, err := b.findIn(owned, id)
	if err != nil {
		return err
	}
	if entry == nil || entry.DeletedAt.Valid {
		// A posted charge may have taken the entry over from this ID.
		last, err := sources.New(b.tx).Last(b.ctx, b.item.UserID, owned, id)
		if err != nil {
			return err
		}
		if entry != nil && entry.DeletedBy != nil && *entry.DeletedBy == model.DeletedByStatement {
			// Undoing the statement must not bring back what the bank took back.
			if err := deleteSynced(b.tx.Unscoped(), entry.ID); err != nil {
				return err
			}
		}
		reason := "no_live_ledger_entry"
		if last != nil {
			removal.source.bind(last.AccountID, last)
			if !last.DeletedAt.Valid {
				reason = "replaced_pending"
			}
		}
		removal.source.outcome(model.SourceRemoved, reason)
		return nil
	}
	removal.source.bind(entry.AccountID, entry)
	if supported, err := service.HasSupportingEvidence(b.tx, b.item.UserID, entry.ID); err != nil {
		return err
	} else if supported {
		removal.source.outcome(model.SourceRemoved, "other_evidence")
		return nil
	}
	if entry.Pending {
		b.pendingCleared[entry.AccountID] = true
	}
	removal.source.outcome(model.SourceRemoved, "")
	if err := deleteSynced(b.tx, entry.ID); err != nil || slices.Contains(owned, entry.AccountID) {
		return err
	}
	return b.refreshMoved(*entry, 0)
}

// accountRef is what an entry needs to know about its account.
type accountRef struct {
	ID      int64
	AssetID int64
	Symbol  string
}

var errNoBankAccount = errors.New("no local account for this bank account")

func (b *bankImport) account(id string) (accountRef, error) {
	return resolveAccount(b.ctx, b.tx, b.item, id, b.refs)
}

// resolveAccount finds the account behind a connection's account ID.
func resolveAccount(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, id string, cache map[string]accountRef) (accountRef, error) {
	if ref, ok := cache[id]; ok {
		return ref, nil
	}
	var ref accountRef
	err := tx.WithContext(ctx).Raw(`SELECT a.id, a.primary_quote_asset_id AS asset_id, q.symbol
		FROM accounts a JOIN assets q ON q.id = a.primary_quote_asset_id
		WHERE a.user_id = ? AND a.plaid_account_id = ? AND (a.plaid_item_id = ? OR a.plaid_item_id IS NULL) AND a.deleted_at IS NULL`,
		item.UserID, id, item.PlaidItemID).Scan(&ref).Error
	if err != nil {
		return ref, fmt.Errorf("plaid: lookup account: %w", err)
	}
	if ref.ID == 0 {
		return ref, errNoBankAccount
	}
	cache[id] = ref
	return ref, nil
}
