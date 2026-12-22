package plaid

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
)

type sourceCapture struct {
	row      plaidsource.Row
	payload  json.RawMessage
	security json.RawMessage
	ledgerID string
	replaces string
	prior    *plaidsource.Row // the saved original this one repeats
	current  bool             // prior is the version in the ledger
	revised  bool             // earlier versions are saved, but not this one
}

func newSourceCapture(product, event, account, id, date, request string, at time.Time, payload json.RawMessage) *sourceCapture {
	return &sourceCapture{
		row: plaidsource.Row{
			Product: product, Event: event, ProviderAccountID: account, ProviderID: id, BookedDate: date,
			FirstRequestID: request, FirstSeenAt: at, LastSeenAt: at,
		},
		payload: payload,
	}
}

func (s *sourceCapture) bind(accountID int64, ledgerID string) {
	if s != nil {
		s.row.AccountID = &accountID
		s.ledgerID = ledgerID
	}
}

func (s *sourceCapture) outcome(outcome, reason string) {
	if s != nil {
		s.row.Outcome = outcome
		s.row.Reason = reason
	}
}

// prepareSourceCaptures sets what holds unless the import says otherwise: a
// record of an account that follows another connection is only kept, and one
// of an account the owner still has to place waits.
func prepareSourceCaptures(sources []*sourceCapture, accounts itemAccounts) {
	for _, source := range sources {
		id := source.row.ProviderAccountID
		if link := accounts.links[id]; link.AccountID != nil {
			source.bind(*link.AccountID, source.row.ProviderID)
		}
		if accounts.standsBy(id) {
			source.outcome("ignored", "account_retired")
		} else {
			source.outcome("pending_review", "account_or_history_review")
		}
	}
}

type sourceLedgerKey struct {
	accountID int64
	plaidID   string
}

type bankProviderKey struct{ account, id string }
type bankUndos map[bankProviderKey]sourceLedgerKey

// Recover the original ledger ID for each withdrawn bank entry and any
// replacement IDs linked to it by earlier syncs. Never infer a match by amount.
func loadBankUndos(tx *gorm.DB, item *model.PlaidItem, streams ...[]PlaidTransaction) (bankUndos, error) {
	var rows []struct {
		AccountID          int64
		PlaidAccountID     string
		PlaidTransactionID string
		ProviderID         string
	}
	err := tx.Raw(`SELECT DISTINCT t.account_id, a.plaid_account_id, t.plaid_transaction_id, s.provider_id
		FROM transactions t JOIN accounts a ON a.id = t.account_id AND a.user_id = t.user_id
		LEFT JOIN plaid_source_rows s ON s.transaction_id = t.id AND s.user_id = t.user_id
			AND s.account_id = t.account_id AND s.product = 'bank' AND s.plaid_item_id = ? AND s.reason <> 'history_capture'
		WHERE t.user_id = ? AND t.source = 'plaid' AND t.deleted_at IS NOT NULL AND t.deleted_by = ?
			AND t.plaid_transaction_id IS NOT NULL AND a.deleted_at IS NULL AND a.plaid_account_id IS NOT NULL
			AND (a.plaid_item_id = ? OR a.plaid_item_id IS NULL)`, item.ID, item.UserID, model.DeletedByImportUndo, item.PlaidItemID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	undone := make(bankUndos, len(rows))
	for _, r := range rows {
		original := sourceLedgerKey{r.AccountID, r.PlaidTransactionID}
		undone[bankProviderKey{r.PlaidAccountID, r.PlaidTransactionID}] = original
		if r.ProviderID != "" {
			undone[bankProviderKey{r.PlaidAccountID, r.ProviderID}] = original
		}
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
	pt.source.bind(original.accountID, original.plaidID)
	pt.source.outcome("ignored", "linked_ledger_entry_deleted")
	return true
}

func appendBankSources(sources []*sourceCapture, page SyncTransactionsPage) []*sourceCapture {
	for _, rows := range [][]PlaidTransaction{page.Added, page.Modified} {
		for _, row := range rows {
			if row.source != nil {
				sources = append(sources, row.source)
			}
		}
	}
	for _, row := range page.Removed {
		if row.source != nil {
			sources = append(sources, row.source)
		}
	}
	return sources
}

func persistSourceCaptures(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, sources []*sourceCapture) error {
	if len(sources) == 0 {
		return nil
	}
	ids, accounts := make([]string, 0, len(sources)*2), make([]int64, 0, len(sources))
	adopted := make(map[string][]*sourceCapture)
	for _, source := range sources {
		if source.row.AccountID == nil || source.ledgerID == "" {
			continue
		}
		accountID := *source.row.AccountID
		accounts = append(accounts, accountID)
		ids = append(ids, source.ledgerID)
		if source.row.Product == "investment" {
			ids = append(ids, source.ledgerID+":cash")
		}
		if source.replaces != "" {
			adopted[source.replaces] = append(adopted[source.replaces], source)
		}
	}
	slices.Sort(ids)
	slices.Sort(accounts)
	accounts = slices.Compact(accounts)
	ledger := make(map[sourceLedgerKey]model.Transaction)
	for batch := range slices.Chunk(slices.Compact(ids), 500) {
		var rows []model.Transaction
		err := tx.WithContext(ctx).Unscoped().
			Select("id", "account_id", "plaid_transaction_id", "transaction_date", "deleted_at").
			Where("user_id = ? AND account_id IN ? AND source = 'plaid' AND plaid_transaction_id IN ?", item.UserID, accounts, batch).
			Order("deleted_at IS NOT NULL, id DESC").Find(&rows).Error
		if err != nil {
			return err
		}
		for _, row := range rows {
			key := sourceLedgerKey{row.AccountID, *row.PlaidTransactionID}
			if _, exists := ledger[key]; !exists {
				ledger[key] = row
			}
		}
	}

	repo := plaidsource.New(tx)
	for _, source := range sources {
		row := source.row
		row.PlaidItemID, row.UserID = item.ID, item.UserID
		ledgerID := source.ledgerID
		// A removal for an adopted pending ID is evidence of the transition.
		// The live entry now uses the posted ID and must stay in the ledger.
		var posted *sourceCapture
		for _, candidate := range adopted[ledgerID] {
			if (row.ProviderAccountID != "" && row.ProviderAccountID != candidate.row.ProviderAccountID) ||
				(row.AccountID != nil && *row.AccountID != *candidate.row.AccountID) {
				continue
			}
			if posted != nil {
				posted = nil
				break
			}
			posted = candidate
		}
		if posted != nil {
			row.AccountID, ledgerID = posted.row.AccountID, posted.ledgerID
			if row.Event == "removed" && row.Reason == "no_live_ledger_entry" {
				row.Reason = "replaced_pending"
			}
		}
		if row.AccountID != nil {
			key := sourceLedgerKey{*row.AccountID, ledgerID}
			if ledgerRow, ok := ledger[key]; ok {
				row.TransactionID = &ledgerRow.ID
				if row.BookedDate == "" {
					row.BookedDate = ledgerRow.TransactionDate.Format(time.DateOnly)
				}
			}
			if row.Product == "investment" {
				if cash, ok := ledger[sourceLedgerKey{key.accountID, key.plaidID + ":cash"}]; ok {
					row.CashTransactionID = &cash.ID
				}
			}
		}
		if old := source.prior; old != nil && old.AccountID != nil && row.AccountID != nil && *old.AccountID == *row.AccountID && row.Reason != "cursor_already_advanced" {
			text, err := plaidsource.OriginalDescription(string(source.payload))
			if err != nil {
				return err
			}
			if _, err := repo.FillDescription(ctx, item.UserID, *row.AccountID, old.ID, text); err != nil {
				return err
			}
			if source.current && row.Reason == plaidsource.DuplicateAdded && row.TransactionID != nil && *row.TransactionID == *old.TransactionID {
				continue
			}
		}
		digest, err := source.digest()
		if err != nil {
			return err
		}
		row.PayloadDigest = digest
		if err := repo.Save(ctx, row, string(source.payload), string(source.security)); err != nil {
			return fmt.Errorf("plaid: save source record: %w", err)
		}
	}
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
