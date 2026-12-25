package plaid

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// sourceCapture is one record of this sync on its way to the ledger.
type sourceCapture struct {
	row      model.SourceRecord
	payload  json.RawMessage
	security json.RawMessage
	original string // the record in Offbook's terms, when it waits or matched

	prior     *model.SourceRecord // the saved original this one repeats
	unchanged bool                // prior is the version in the ledger
	revised   bool                // earlier versions are saved, but not this one
	retry     bool                // the version is saved, and failed before
	saved     bool
}

func newSourceCapture(product, event, account, id, date, request string, at time.Time, payload json.RawMessage) *sourceCapture {
	return &sourceCapture{
		row: model.SourceRecord{
			Source: model.SourcePlaid, Product: product, Event: event, ProviderAccountID: account, SourceKey: id, BookedDate: date,
			FirstRequestID: request, FirstSeenAt: at, LastSeenAt: at,
		},
		payload: payload,
	}
}

// bind names the account of a record, and the entry when it has one.
func (s *sourceCapture) bind(accountID int64, entry *model.Transaction) {
	if s == nil {
		return
	}
	s.row.AccountID = &accountID
	if entry == nil {
		return
	}
	s.row.TransactionID = &entry.ID
	if s.row.BookedDate == "" {
		s.row.BookedDate = entry.TransactionDate.Format(time.DateOnly)
	}
}

func (s *sourceCapture) outcome(outcome, reason string) {
	if s != nil {
		s.row.Outcome, s.row.Reason, s.row.Current = outcome, reason, false
	}
}

// claim makes this record the one that stands for an entry. A trade has a
// holding side and a cash side. It is saved at once, because later records of the same
// sync look the entry up by it.
func (s *sourceCapture) claim(ctx context.Context, tx *gorm.DB, entry, cash *model.Transaction, reason string) error {
	s.outcome(model.SourceBooked, reason)
	s.row.Current, s.row.TransactionID = true, &entry.ID
	s.row.AssetID, s.row.Amount = entry.AssetID, entry.Amount
	if cash != nil {
		s.row.CashTransactionID = &cash.ID
	}
	return s.save(ctx, tx)
}

// hold keeps a record that is not booked: it matched an entry of a file, or
// waits for the owner.
func (s *sourceCapture) hold(ctx context.Context, tx *gorm.DB, original *ingestion.ParsedRow) error {
	text, err := json.Marshal(original)
	if err != nil {
		return err
	}
	s.original = string(text)
	return s.save(ctx, tx)
}

// prepareSourceCaptures sets what holds unless the import says otherwise: a
// record of an account that follows another connection is only kept, and one
// of an account the owner still has to place waits.
func prepareSourceCaptures(captures []*sourceCapture, accounts itemAccounts) {
	for _, source := range captures {
		id := source.row.ProviderAccountID
		if link := accounts.links[id]; link.AccountID != nil {
			source.bind(*link.AccountID, nil)
		}
		if accounts.standsBy(id) {
			source.outcome(model.SourceIgnored, "account_retired")
		} else {
			source.outcome(model.SourceReview, "account_or_history_review")
		}
	}
}

type bankProviderKey struct{ account, id string }

// bankUndos holds the entries that an undone import took away or a card
// statement left out, by the bank IDs that stand for them.
type bankUndos map[bankProviderKey]model.Transaction

// loadBankUndos never infers a match by amount.
func loadBankUndos(tx *gorm.DB, item *model.PlaidItem, streams ...[]PlaidTransaction) (bankUndos, error) {
	var rows []struct {
		model.Transaction
		PlaidAccountID string
		SourceKey      string
	}
	err := tx.Raw(`SELECT t.id, t.account_id, t.transaction_date, a.plaid_account_id, s.source_key
		FROM transactions t JOIN accounts a ON a.id = t.account_id AND a.user_id = t.user_id
		JOIN source_records s ON s.transaction_id = t.id AND s.user_id = t.user_id AND s.account_id = t.account_id
			AND s.source = 'plaid' AND s.product = 'bank' AND s.reason <> ? AND (s.current OR s.plaid_item_id = ?)
		WHERE t.user_id = ? AND t.source = 'plaid' AND t.deleted_at IS NOT NULL AND t.deleted_by IN ?
			AND a.deleted_at IS NULL AND a.plaid_account_id IS NOT NULL
			AND (a.plaid_item_id = ? OR a.plaid_item_id IS NULL)`,
		sources.HistoryCapture, item.ID, item.UserID, []string{model.DeletedByImportUndo, model.DeletedByStatement}, item.PlaidItemID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	undone := make(bankUndos, len(rows))
	for _, r := range rows {
		undone[bankProviderKey{r.PlaidAccountID, r.SourceKey}] = r.Transaction
	}
	// Either version of the same posted ID may carry the pending ID. Gather
	// links from the entire drain before deciding whether to post any version.
	for _, stream := range streams {
		for _, pt := range stream {
			if pt.PendingTransactionID == "" || pt.PlaidTransactionID == "" {
				continue
			}
			pending := bankProviderKey{pt.PlaidAccountID, pt.PendingTransactionID}
			posted := bankProviderKey{pt.PlaidAccountID, pt.PlaidTransactionID}
			_, known := undone[posted]
			if original, ok := undone[pending]; ok && !known {
				undone[posted] = original
			}
		}
	}
	return undone, nil
}

func (u bankUndos) ignore(pt PlaidTransaction) bool {
	original, ok := u[bankProviderKey{pt.PlaidAccountID, pt.PlaidTransactionID}]
	if !ok || pt.PlaidTransactionID == "" {
		return false
	}
	// Persist the link for later revisions that omit the pending ID.
	pt.source.bind(original.AccountID, &original)
	pt.source.outcome(model.SourceIgnored, "linked_ledger_entry_deleted")
	return true
}

func appendBankSources(captures []*sourceCapture, page SyncTransactionsPage) []*sourceCapture {
	for _, rows := range [][]PlaidTransaction{page.Added, page.Modified} {
		for _, row := range rows {
			if row.source != nil {
				captures = append(captures, row.source)
			}
		}
	}
	for _, row := range page.Removed {
		if row.source != nil {
			captures = append(captures, row.source)
		}
	}
	return captures
}

// persistSourceCaptures saves what the import did not save on its way.
func persistSourceCaptures(ctx context.Context, tx *gorm.DB, captures []*sourceCapture) error {
	for _, source := range captures {
		if source.saved {
			continue
		}
		if err := source.save(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}

func (s *sourceCapture) save(ctx context.Context, tx *gorm.DB) error {
	repo, row := sources.New(tx), &s.row
	text := sources.Saved{Payload: string(s.payload), Security: string(s.security), Original: s.original}
	if s.retry {
		if err := repo.Retried(ctx, row, text); err != nil {
			return fmt.Errorf("plaid: save retried source record: %w", err)
		}
		s.saved = true
		return nil
	}
	if old := s.prior; old != nil && old.AccountID != nil && row.AccountID != nil && *old.AccountID == *row.AccountID && row.Reason != "cursor_already_advanced" {
		description, err := sources.OriginalDescription(text.Payload)
		if err != nil {
			return err
		}
		if _, err := repo.FillDescription(ctx, row.UserID, *row.AccountID, old.ID, description); err != nil {
			return err
		}
		if s.unchanged && row.Reason == sources.DuplicateAdded && row.TransactionID != nil && *row.TransactionID == *old.TransactionID {
			s.saved = true
			return nil
		}
	}
	digest, err := s.digest()
	if err != nil {
		return err
	}
	row.Digest = digest
	if err := repo.Save(ctx, row, text); err != nil {
		return fmt.Errorf("plaid: save source record: %w", err)
	}
	s.saved = true
	return nil
}

func providerPayloadDigest(payload, security json.RawMessage) (string, error) {
	// Ignore JSON formatting and object key order without converting a
	// provider decimal to binary floating point.
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return "", err
	}
	// The mapping uses security identity, while market quotations can change
	// on every poll independently from the transaction.
	var identity *struct {
		ID         string `json:"security_id"`
		Symbol     string `json:"ticker_symbol"`
		Name       string `json:"name"`
		Type       string `json:"type"`
		Currency   string `json:"iso_currency_code"`
		Equivalent bool   `json:"is_cash_equivalent"`
	}
	if len(security) != 0 {
		if err := json.Unmarshal(security, &identity); err != nil {
			return "", err
		}
	}
	canonical, err := json.Marshal([]any{document, identity})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(canonical)
	return hex.EncodeToString(digest[:]), nil
}
