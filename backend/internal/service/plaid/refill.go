package plaid

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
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

var ErrRefillChanged = errors.New("plaid originals changed since preview")

type OriginalRefill struct {
	AccountID     int64  `json:"account_id"`
	Preview       string `json:"preview,omitempty"`
	Applied       bool   `json:"applied"`
	Ledger        int    `json:"ledger_entries"`
	Returned      int    `json:"returned"`
	FirstDate     string `json:"earliest_returned,omitempty"`
	Descriptions  int    `json:"fill_descriptions"`
	Originals     int    `json:"add_originals"`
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
		return refillBinding{}, ErrDebugSourceUnavailable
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
			return refillBinding{}, ErrDebugSourceUnavailable
		}
		b.LinkID = link.ID
	}
	return b, nil
}

// RefillOriginals drains a separate read from the start. A provider error
// anywhere in the pagination sequence precedes all local writes.
func (s *Service) RefillOriginals(ctx context.Context, userID, accountID int64, preview string) (OriginalRefill, error) {
	ctx = logging.WithPrivateLogs(ctx)
	out := OriginalRefill{AccountID: accountID}
	if !s.Configured() || s.db == nil || accountID <= 0 {
		return out, ErrDebugSourceUnavailable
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
		return out, ErrDebugSourceBusy
	}
	if item.LastSyncStatus == "reauth_required" || item.Status != "active" {
		return out, ErrDebugSourceUnavailable
	}
	if item.Cursor == nil || *item.Cursor == "" {
		return out, ErrDebugSourceProduct
	}
	rows, err := s.originalHistory(ctx, item, binding.ExternalID)
	if err != nil {
		return out, err
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := lockPlaidLedger(ctx, tx, userID); err != nil {
			return err
		}
		current, err := refillAccount(tx, userID, accountID, preview != "")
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
		return out.reconcile(ctx, tx, userID, binding, rows, preview)
	})
	if err != nil {
		return OriginalRefill{}, err
	}
	if out.Applied {
		service.NotifyClassificationWork()
	}
	return out, nil
}

func (s *Service) originalHistory(ctx context.Context, item *model.PlaidItem, external string) ([]PlaidTransaction, error) {
	client, ok := s.client.(plaidDebugClient)
	if !ok {
		return nil, ErrDebugSourceUnavailable
	}
	token, err := s.box.Decrypt(item.AccessTokenEnc)
	if err != nil {
		return nil, ErrDebugSourceUnavailable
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
			return nil, ErrDebugSourceUnavailable
		}
		cursor = page.NextCursor
	}
	rows = slices.DeleteFunc(rows, func(pt PlaidTransaction) bool { return removed[pt.PlaidTransactionID] })
	slices.SortFunc(rows, func(a, b PlaidTransaction) int { return strings.Compare(a.PlaidTransactionID, b.PlaidTransactionID) })
	return rows, nil
}

type refillTarget struct {
	sourceID      int64
	transactionID int64
	row           *sourceCapture
	text          string
}

func (out *OriginalRefill) reconcile(ctx context.Context, tx *gorm.DB, userID int64, b refillBinding, rows []PlaidTransaction, preview string) error {
	var entries []model.Transaction
	query := tx.Where("user_id = ? AND account_id = ? AND source = 'plaid' AND plaid_transaction_id IS NOT NULL", userID, b.AccountID)
	if preview != "" {
		query = query.Clauses(clause.Locking{Strength: "SHARE"})
	}
	if err := query.Order("id").Find(&entries).Error; err != nil {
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
	var changes []refillTarget
	h := sha256.New()
	enc := json.NewEncoder(h)
	if err := enc.Encode([]any{userID, b}); err != nil {
		return err
	}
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
		if err := enc.Encode([]any{id, entry.UpdatedAt, old.ID, old.PayloadDigest, digest}); err != nil {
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
			fill, err := repo.FillDescription(ctx, userID, b.AccountID, old.ID, text, false)
			if err != nil {
				return err
			}
			if !fill {
				out.Complete++
				continue
			}
			out.Descriptions++
		}
		changes = append(changes, refillTarget{sourceID: old.ID, transactionID: id, row: src, text: text})
		if err := enc.Encode([]int64{id, old.ID}); err != nil {
			return err
		}
	}
	if err := enc.Encode(out); err != nil {
		return err
	}
	digest := hex.EncodeToString(h.Sum(nil))
	if preview == "" {
		if len(changes) > 0 {
			out.Preview = digest
		}
		return nil
	}
	if preview != digest || len(changes) == 0 {
		return ErrRefillChanged
	}
	var classIDs []int64
	for _, change := range changes {
		if change.sourceID == 0 {
			if err := repo.Save(ctx, change.row.row, string(change.row.payload), ""); err != nil {
				return err
			}
			if change.transactionID > 0 && !slices.Contains(classIDs, change.transactionID) {
				classIDs = append(classIDs, change.transactionID)
			}
			continue
		}
		filled, err := repo.FillDescription(ctx, userID, b.AccountID, change.sourceID, change.text, true)
		if err != nil {
			return err
		}
		if !filled {
			return ErrRefillChanged
		}
		if change.transactionID > 0 && !slices.Contains(classIDs, change.transactionID) {
			classIDs = append(classIDs, change.transactionID)
		}
	}
	if len(classIDs) > 0 {
		if _, err := repository.EnqueueClassificationTransactions(ctx, tx, userID, classIDs, time.Now().UTC()); err != nil {
			return err
		}
	}
	out.Applied = true
	return nil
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
