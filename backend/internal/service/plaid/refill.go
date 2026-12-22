package plaid

import (
	"context"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service"
)

var ErrRefillChanged = service.NewInputError("this connection changed while its originals were read; try again")

// OriginalRefill counts what one refill found and filled in.
type OriginalRefill struct {
	AccountID     int64  `json:"account_id"`
	Ledger        int    `json:"ledger_entries"`
	Returned      int    `json:"returned"`
	FirstDate     string `json:"earliest_returned,omitempty"`
	Descriptions  int    `json:"filled_descriptions"`
	Originals     int    `json:"added_originals"`
	Complete      int    `json:"already_saved"`
	NoDescription int    `json:"no_bank_description"`
	Unmatched     int    `json:"unmatched_or_ambiguous"`
	Changed       int    `json:"different_revision"`
	Missing       int    `json:"ledger_without_unique_match"`
}

type refillBinding struct {
	ItemID, AccountID, AssetID, LinkID int64
	ExternalID, Currency, AccountType  string
}

func refillAccount(tx *gorm.DB, userID, accountID int64, lock bool) (refillBinding, error) {
	q := tx.Table("accounts a").Select("a.id AS account_id, a.primary_quote_asset_id AS asset_id, i.id AS item_id, a.plaid_account_id AS external_id, quote.symbol AS currency, a.account_type").
		Joins("JOIN plaid_items i ON i.user_id = a.user_id AND i.plaid_item_id = a.plaid_item_id AND i.deleted_at IS NULL AND i.status = 'active'").
		Joins("JOIN assets quote ON quote.id = a.primary_quote_asset_id").
		Where("a.user_id = ? AND a.id = ? AND a.deleted_at IS NULL AND a.is_active AND a.account_type IN ('checking','savings','credit_card')", userID, accountID)
	if lock {
		q = q.Clauses(clause.Locking{Strength: "SHARE"})
	}
	var rows []refillBinding
	if err := q.Find(&rows).Error; err != nil {
		return refillBinding{}, err
	}
	if len(rows) != 1 || rows[0].ExternalID == "" {
		return refillBinding{}, ErrSourceUnavailable
	}
	// Direct connections need no relink record. An existing decision for
	// this provider ID or a competing active binding must still be honored.
	b := rows[0]
	links := tx.Where("user_id = ? AND plaid_item_id = ?", userID, b.ItemID).
		Where("external_id = ? OR (account_id = ? AND NOT retired)", b.ExternalID, b.AccountID)
	if lock {
		links = links.Clauses(clause.Locking{Strength: "SHARE"})
	}
	var matches []accountLink
	if err := links.Find(&matches).Error; err != nil {
		return refillBinding{}, err
	}
	for _, link := range matches {
		if link.Retired || link.AccountID == nil || *link.AccountID != b.AccountID ||
			link.ExternalID != b.ExternalID || link.AccountType != b.AccountType ||
			(link.Currency != "" && link.Currency != b.Currency) ||
			(link.RelinkedAt != nil && !link.HistoryVerified) {
			return refillBinding{}, ErrSourceUnavailable
		}
		b.LinkID = link.ID
	}
	return b, nil
}

// RefillOriginals reads the account's whole Plaid history again and saves the
// originals and bank descriptions its entries lack. It never books an entry or
// moves the sync position. A provider error comes before any local write.
func (s *Service) RefillOriginals(ctx context.Context, userID, accountID int64) (OriginalRefill, error) {
	ctx = logging.WithPrivateLogs(ctx)
	out := OriginalRefill{AccountID: accountID}
	if !s.Configured() || s.db == nil || accountID <= 0 {
		return out, ErrSourceUnavailable
	}
	db := s.db.WithContext(ctx)
	binding, err := refillAccount(db, userID, accountID, false)
	if err != nil {
		return out, err
	}
	item, err := s.itemRepo.GetByID(ctx, userID, binding.ItemID)
	if err != nil {
		return out, err
	}
	if item.LastSyncStatus == "syncing" {
		return out, ErrSourceBusy
	}
	if item.LastSyncStatus == "reauth_required" || item.Status != "active" {
		return out, ErrSourceUnavailable
	}
	if item.Cursor == nil || *item.Cursor == "" {
		return out, ErrSourceProduct
	}
	rows, err := s.originalHistory(ctx, item, binding.ExternalID)
	if err != nil {
		return out, err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
			return err
		}
		current, err := refillAccount(tx, userID, accountID, true)
		if err != nil {
			return err
		}
		fresh, err := repository.NewPlaidItemRepository(tx).GetByID(ctx, userID, item.ID)
		if err != nil {
			return err
		}
		if current != binding || fresh.Cursor == nil || *fresh.Cursor != *item.Cursor || fresh.LastSyncStatus != item.LastSyncStatus || !fresh.UpdatedAt.Equal(item.UpdatedAt) {
			return ErrRefillChanged
		}
		return out.reconcile(ctx, tx, userID, binding, rows)
	})
	if err != nil {
		return OriginalRefill{}, err
	}
	if out.Originals+out.Descriptions > 0 {
		service.NotifyClassificationWork()
	}
	return out, nil
}

func (s *Service) originalHistory(ctx context.Context, item *model.PlaidItem, external string) ([]PlaidTransaction, error) {
	client, ok := s.client.(sourceClient)
	if !ok {
		return nil, ErrSourceUnavailable
	}
	token, err := s.box.Decrypt(item.AccessTokenEnc)
	if err != nil {
		return nil, ErrSourceUnavailable
	}
	defer zeroBytes(token)
	if _, err := checkedSourceItem(ctx, client, string(token), item.PlaidItemID, "transactions"); err != nil {
		return nil, err
	}
	var rows []PlaidTransaction
	removed := map[string]bool{}
	cursor := ""
	for {
		page, err := s.client.SyncTransactions(ctx, string(token), cursor, 0)
		if err != nil {
			return nil, err
		}
		for _, batch := range [][]PlaidTransaction{page.Added, page.Modified} {
			for _, pt := range batch {
				if pt.PlaidAccountID == external && pt.PlaidTransactionID != "" && pt.source != nil {
					rows = append(rows, pt)
				}
			}
		}
		for _, r := range page.Removed {
			if r.PlaidAccountID == "" || r.PlaidAccountID == external {
				removed[r.PlaidTransactionID] = true
			}
		}
		if !page.HasMore {
			break
		}
		if page.NextCursor == "" || page.NextCursor == cursor {
			return nil, ErrSourceUnavailable
		}
		cursor = page.NextCursor
	}
	rows = slices.DeleteFunc(rows, func(pt PlaidTransaction) bool { return removed[pt.PlaidTransactionID] })
	slices.SortFunc(rows, func(a, b PlaidTransaction) int { return strings.Compare(a.PlaidTransactionID, b.PlaidTransactionID) })
	return rows, nil
}

func (out *OriginalRefill) reconcile(ctx context.Context, tx *gorm.DB, userID int64, b refillBinding, rows []PlaidTransaction) error {
	var entries []model.Transaction
	if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).
		Where("user_id = ? AND account_id = ? AND source = 'plaid' AND plaid_transaction_id IS NOT NULL", userID, b.AccountID).Order("id").Find(&entries).Error; err != nil {
		return err
	}
	out.Ledger = len(entries)
	out.Returned = len(rows)
	var aliases []transactionLink
	if b.LinkID != 0 {
		if err := tx.Where("user_id = ? AND account_link_id = ?", userID, b.LinkID).Find(&aliases).Error; err != nil {
			return err
		}
	}
	var originals []plaidsource.Row
	if err := tx.Where("user_id = ? AND product = 'bank' AND (account_id = ? OR (plaid_item_id = ? AND provider_account_id IN ('', ?)))", userID, b.AccountID, b.ItemID, b.ExternalID).
		Order("COALESCE(replay_seen_at,first_seen_at) DESC, id DESC").Find(&originals).Error; err != nil {
		return err
	}
	matched := uniqueRefillEntries(entries, aliases, rows)
	saved := map[string]plaidsource.Row{}
	hasArchive := map[int64]bool{}
	for _, row := range originals {
		if row.TransactionID != nil {
			hasArchive[*row.TransactionID] = true
		}
		if row.PlaidItemID != b.ItemID || (row.ProviderAccountID != b.ExternalID && row.ProviderAccountID != "") {
			continue
		}
		if _, ok := saved[row.ProviderID]; !ok {
			saved[row.ProviderID] = row
		}
	}
	repo := plaidsource.New(tx)
	var changed []int64
	out.Missing = out.Ledger
	for _, pt := range rows {
		if out.FirstDate == "" || pt.Date < out.FirstDate {
			out.FirstDate = pt.Date
		}
		entry := matched[pt.PlaidTransactionID]
		id := entry.ID
		src := pt.source
		old := saved[pt.PlaidTransactionID]
		digest, err := providerPayloadDigest(src.payload, nil)
		if err != nil {
			return err
		}
		if id == 0 {
			out.Unmatched++
			continue
		}
		out.Missing--
		if pt.Amount == nil || !pt.Amount.Neg().Equal(entry.Amount) || entry.Pending != pt.Pending || pt.Date != entry.TransactionDate.Format(time.DateOnly) ||
			pt.Currency != b.Currency || entry.AssetID != b.AssetID {
			out.Changed++
			continue
		}
		text, err := plaidsource.OriginalDescription(string(src.payload))
		if err != nil {
			return err
		}
		if text == "" {
			out.NoDescription++
		}
		if old.ID == 0 {
			if hasArchive[id] {
				out.Changed++
				continue
			}
			src.row.UserID, src.row.PlaidItemID = userID, b.ItemID
			src.row.AccountID, src.row.TransactionID = &b.AccountID, &id
			src.row.Outcome, src.row.Reason = "booked", plaidsource.HistoryCapture
			src.row.PayloadDigest = digest
			if err := repo.Save(ctx, src.row, string(src.payload), ""); err != nil {
				return err
			}
			out.Originals++
		} else {
			if old.Event == "removed" || old.AccountID == nil || *old.AccountID != b.AccountID || old.ProviderAccountID != b.ExternalID ||
				old.TransactionID == nil || *old.TransactionID != id || old.Reason == "cursor_already_advanced" {
				out.Changed++
				continue
			}
			same, err := src.matchesRevision(ctx, repo, old, digest)
			if err != nil {
				return err
			}
			if !same {
				out.Changed++
				continue
			}
			if text == "" {
				continue
			}
			filled, err := repo.FillDescription(ctx, userID, b.AccountID, old.ID, text)
			if err != nil {
				return err
			}
			if !filled {
				out.Complete++
				continue
			}
			out.Descriptions++
		}
		changed = append(changed, id)
	}
	if len(changed) == 0 {
		return nil
	}
	_, err := repository.EnqueueClassificationTransactions(ctx, tx, userID, changed, time.Now().UTC())
	return err
}

// Resolve all references before selecting a row. A reviewed alias and a
// direct ID must agree, and two provider rows cannot claim one ledger entry.
func uniqueRefillEntries(entries []model.Transaction, aliases []transactionLink, rows []PlaidTransaction) map[string]model.Transaction {
	byID := map[int64]model.Transaction{}
	direct := map[string]int64{}
	for _, entry := range entries {
		byID[entry.ID] = entry
		key := *entry.PlaidTransactionID
		if _, exists := direct[key]; exists {
			direct[key] = 0
		} else {
			direct[key] = entry.ID
		}
	}
	matches := map[string]int64{}
	for _, link := range aliases {
		id, exists := direct[link.ExternalID]
		if exists && id == 0 {
			matches[link.ExternalID] = 0
			continue
		}
		if link.CanonicalID != nil {
			canonical := direct[*link.CanonicalID]
			if canonical == 0 || (id != 0 && id != canonical) {
				matches[link.ExternalID] = 0
				continue
			}
			id = canonical
		}
		if link.TransactionID != nil {
			if byID[*link.TransactionID].ID == 0 || (id != 0 && *link.TransactionID != id) {
				matches[link.ExternalID] = 0
				continue
			}
			id = *link.TransactionID
		}
		if !link.ConfirmedNew && link.TransactionID == nil && link.CanonicalID == nil {
			id = 0
		}
		matches[link.ExternalID] = id
	}
	claims := map[int64]int{}
	for _, pt := range rows {
		key := pt.PlaidTransactionID
		if _, ok := matches[key]; !ok {
			matches[key] = direct[key]
		}
		claims[matches[key]]++
	}
	result := make(map[string]model.Transaction)
	for _, pt := range rows {
		key := pt.PlaidTransactionID
		if id := matches[key]; id != 0 && claims[id] == 1 {
			result[key] = byID[id]
		}
	}
	return result
}
