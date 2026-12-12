package plaid

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

const archivedHistoryReceipt = "archived_history_receipt"

var ErrArchiveHistoryChanged = errors.New("archived history changed; check the recovery preview again")

type ArchivedBankSelection struct {
	AccountID     int64  `json:"account_id" binding:"gt=0"`
	ReplacementID int64  `json:"replacement_id" binding:"gt=0"`
	From          string `json:"from" binding:"required"`
	To            string `json:"to" binding:"required"`
	Preview       string `json:"preview" binding:"required"`
}

type ArchivedBankRecovery struct {
	ReceiptID int64 `json:"receipt_id"`
	Inserted  int   `json:"inserted"`
}

type archivedRecoveryReceipt struct {
	OriginalID int64
	Accounts   []archivedRecoveryAccount
}

type archivedRecoveryAccount struct {
	AccountID int64
	Entries   []archivedRecoveryEntry
	Opening   archivedRecoveryOpening
}

type archivedRecoveryEntry struct {
	SourceID      int64
	TransactionID int64
	UpdatedAt     time.Time
}

type archivedRecoveryOpening struct {
	Before *model.Transaction
	After  *model.Transaction
}

func archivePlanDigest(binding bankBackfillAccount, plan archivedBankPlan) (string, error) {
	data, err := json.Marshal(struct {
		Binding       bankBackfillAccount
		Entries       []SourcePreviewEntry
		Balances      []SourceBalancePoint
		Ledger        []model.Transaction
		Observations  []model.AccountBalanceObservation
		ProtectedFrom string
	}{binding, plan.previewEntries(binding.Currency), plan.balances, plan.ledger, plan.observations, plan.protectedFrom})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

// Ordinary edits don't take the Plaid sync lock. Lock the parent first so
// foreign-key checks also serialize new rows, then lock existing inputs before
// reading the protection date (which includes soft-deleted transactions).
func lockRetiredBankBinding(tx *gorm.DB, item *model.PlaidItem, accountID int64) (*bankBackfillAccount, error) {
	account := tx.Exec("SELECT id FROM accounts WHERE user_id = ? AND id = ? AND deleted_at IS NULL FOR UPDATE", item.UserID, accountID)
	if account.Error != nil || account.RowsAffected != 1 {
		return nil, account.Error
	}
	binding, err := retiredBankBinding(tx, item, accountID)
	if err != nil || binding == nil {
		return nil, err
	}
	if err := tx.Exec("SELECT id FROM transactions WHERE user_id = ? AND account_id = ? ORDER BY id FOR UPDATE", item.UserID, accountID).Error; err != nil {
		return nil, err
	}
	if err := tx.Exec("SELECT id FROM account_balance_observations WHERE user_id = ? AND account_id = ? ORDER BY id FOR SHARE", item.UserID, accountID).Error; err != nil {
		return nil, err
	}
	return binding, nil
}

func (s *Service) RecoverArchivedBankHistory(ctx context.Context, userID int64, itemID string, selections []ArchivedBankSelection) (ArchivedBankRecovery, error) {
	ctx = logging.WithPrivateLogs(ctx)
	var out ArchivedBankRecovery
	rules, err := s.loadUserRules(ctx, userID)
	if err != nil {
		return out, err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockPlaidLedger(ctx, tx, userID); err != nil {
			return err
		}
		item, err := findDisconnectItem(ctx, repository.NewPlaidItemRepository(tx), userID, itemID)
		if err != nil {
			return err
		}
		if item.Status != "active" {
			return ErrArchiveHistoryChanged
		}
		receipt := archivedRecoveryReceipt{OriginalID: item.ID}
		accounts := make(map[int64]bool)
		for _, selection := range selections {
			if accounts[selection.AccountID] {
				return ErrArchiveHistoryChanged
			}
			accounts[selection.AccountID] = true
			first, firstErr := time.Parse(time.DateOnly, selection.From)
			last, lastErr := time.Parse(time.DateOnly, selection.To)
			if firstErr != nil || lastErr != nil || first.After(last) {
				return ErrArchiveHistoryChanged
			}
			binding, err := lockRetiredBankBinding(tx, item, selection.AccountID)
			if err != nil {
				return err
			}
			if binding == nil || binding.ReplacementID != selection.ReplacementID {
				return ErrArchiveHistoryChanged
			}
			plan, _, err := planArchivedBankHistory(ctx, tx, item, *binding, selection.From, selection.To, false)
			if err != nil {
				return err
			}
			digest, err := archivePlanDigest(*binding, plan)
			if err != nil {
				return err
			}
			if plan.sources == 0 || digest != selection.Preview {
				return ErrArchiveHistoryChanged
			}
			applied, err := s.applyArchiveBankPlan(ctx, tx, item.UserID, *binding, plan, rules)
			if err != nil {
				return err
			}
			receipt.Accounts = append(receipt.Accounts, applied)
			out.Inserted += len(applied.Entries)
		}
		if out.Inserted == 0 {
			return ErrArchiveHistoryChanged
		}
		out.ReceiptID, err = receipt.save(ctx, tx)
		return err
	})
	if err != nil {
		return ArchivedBankRecovery{}, err
	}
	return out, nil
}

func (r archivedRecoveryReceipt) save(ctx context.Context, tx *gorm.DB) (int64, error) {
	if len(r.Accounts) == 0 {
		return 0, nil
	}
	// Use the lowest source ID so a lost response can be reconciled from the booked rows.
	id := r.Accounts[0].Entries[0].SourceID
	for _, account := range r.Accounts {
		for _, entry := range account.Entries {
			id = min(id, entry.SourceID)
		}
	}
	manifest, err := json.Marshal(r)
	if err != nil {
		return 0, err
	}
	return id, repository.NewPIIRepository(tx).Set(ctx, "plaid_source_row", id, archivedHistoryReceipt, string(manifest))
}

func (s *Service) applyArchiveBankPlan(ctx context.Context, tx *gorm.DB, userID int64, binding bankBackfillAccount,
	plan archivedBankPlan, rules []categorization.CompiledRule,
) (archivedRecoveryAccount, error) {
	out := archivedRecoveryAccount{AccountID: binding.AccountID}
	repo := repository.NewTransactionRepository(tx)
	var entries []model.Transaction
	var sourceIDs []int64
	for _, change := range plan.entries {
		if change.sourceID == 0 {
			out.Opening = archivedRecoveryOpening{Before: change.before, After: change.after}
			continue
		}
		entry, err := MapPlaidTransaction(plan.inputs[change.sourceID], userID, binding.AccountID, binding.AssetID, s.catMapper, rules)
		if err != nil {
			return out, err
		}
		entries = append(entries, entry)
		sourceIDs = append(sourceIDs, change.sourceID)
	}
	// Bound SQL parameters per insert while keeping all accounts in the same transaction.
	for batch := range slices.Chunk(entries, 250) {
		count, err := repo.CreateBatch(ctx, batch)
		if err != nil {
			return out, err
		}
		if count != int64(len(batch)) {
			return out, ErrArchiveHistoryChanged
		}
	}
	if opening := out.Opening.After; opening != nil {
		if opening.ID == 0 {
			if err := repo.Create(ctx, opening); err != nil {
				return out, err
			}
		} else {
			updated := tx.Model(opening).Where("user_id = ? AND account_id = ? AND updated_at = ?", userID, binding.AccountID, out.Opening.Before.UpdatedAt).
				Updates(map[string]any{"amount": opening.Amount, "transaction_date": opening.TransactionDate})
			if updated.Error != nil {
				return out, updated.Error
			}
			if updated.RowsAffected != 1 {
				return out, ErrArchiveHistoryChanged
			}
		}
		if err := tx.Where("user_id = ? AND account_id = ?", userID, binding.AccountID).First(opening, opening.ID).Error; err != nil {
			return out, err
		}
	}
	err := tx.Raw(`UPDATE plaid_source_rows s SET outcome = 'booked', reason = 'archived_history', transaction_id = t.id
		FROM transactions t WHERE s.id IN ? AND s.user_id = ? AND s.account_id = ? AND s.transaction_id IS NULL
			AND t.user_id = s.user_id AND t.account_id = s.account_id AND t.plaid_transaction_id = s.provider_id AND t.deleted_at IS NULL
		RETURNING s.id AS source_id, t.id AS transaction_id, t.updated_at`, sourceIDs, userID, binding.AccountID).Scan(&out.Entries).Error
	if err == nil && len(out.Entries) != len(sourceIDs) {
		err = ErrArchiveHistoryChanged
	}
	return out, err
}

func (s *Service) UndoRecoveredBankHistory(ctx context.Context, userID int64, itemID string, receiptID int64) error {
	ctx = logging.WithPrivateLogs(ctx)
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockPlaidLedger(ctx, tx, userID); err != nil {
			return err
		}
		item, err := findDisconnectItem(ctx, repository.NewPlaidItemRepository(tx), userID, itemID)
		if err != nil {
			return err
		}
		var count int64
		if err := tx.Table("plaid_source_rows").Where("id = ? AND user_id = ? AND outcome = 'booked' AND reason = 'archived_history'",
			receiptID, userID).Count(&count).Error; err != nil {
			return err
		}
		if count != 1 {
			return ErrItemNotFound
		}
		raw, err := repository.NewPIIRepository(tx).Get(ctx, "plaid_source_row", receiptID, archivedHistoryReceipt)
		if errors.Is(err, repository.ErrNotFound) {
			return ErrItemNotFound
		}
		if err != nil {
			return err
		}
		var receipt archivedRecoveryReceipt
		if err := json.Unmarshal([]byte(raw), &receipt); err != nil {
			return err
		}
		if receipt.OriginalID != item.ID || len(receipt.Accounts) == 0 {
			return ErrItemNotFound
		}
		for _, account := range receipt.Accounts {
			if err := undoArchivedBankAccount(tx, userID, account); err != nil {
				return err
			}
		}
		return nil
	})
}

func undoArchivedBankAccount(tx *gorm.DB, userID int64, account archivedRecoveryAccount) error {
	byID := make(map[int64]archivedRecoveryEntry)
	var entryIDs, sourceIDs []int64
	for _, entry := range account.Entries {
		entryIDs = append(entryIDs, entry.TransactionID)
		sourceIDs = append(sourceIDs, entry.SourceID)
		byID[entry.TransactionID] = entry
	}
	var rows []model.Transaction
	query := tx.Where("user_id = ? AND account_id = ? AND id IN ?", userID, account.AccountID, entryIDs)
	if err := query.Clauses(clause.Locking{Strength: "UPDATE"}).Find(&rows).Error; err != nil {
		return err
	}
	if len(rows) != len(entryIDs) {
		return ErrArchiveHistoryChanged
	}
	for _, row := range rows {
		if row.TransferPairID != nil || !row.UpdatedAt.Equal(byID[row.ID].UpdatedAt) {
			return ErrArchiveHistoryChanged
		}
	}
	// A split or transfer may carry edits in another table.
	var splits int64
	if err := tx.Table("transaction_splits").Where("transaction_id IN ?", entryIDs).Count(&splits).Error; err != nil {
		return err
	}
	if splits != 0 {
		return ErrArchiveHistoryChanged
	}
	now := time.Now().UTC()
	if opening := account.Opening.After; opening != nil {
		var changes map[string]any
		if account.Opening.Before == nil {
			changes = map[string]any{"deleted_at": now, "deleted_by": model.DeletedByImportUndo}
		} else {
			before := account.Opening.Before
			changes = map[string]any{"amount": before.Amount, "transaction_date": before.TransactionDate}
		}
		res := tx.Model(&model.Transaction{}).Where("id = ? AND user_id = ? AND account_id = ? AND updated_at = ?",
			opening.ID, userID, account.AccountID, opening.UpdatedAt).Updates(changes)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrArchiveHistoryChanged
		}
	}
	withdrawn := tx.Model(&model.Transaction{}).Where("user_id = ? AND account_id = ? AND id IN ?", userID, account.AccountID, entryIDs).
		Updates(map[string]any{"deleted_at": now, "deleted_by": model.DeletedByImportUndo})
	if withdrawn.Error != nil {
		return withdrawn.Error
	}
	if int(withdrawn.RowsAffected) != len(entryIDs) {
		return ErrArchiveHistoryChanged
	}
	result := tx.Table("plaid_source_rows").Where("id IN ? AND user_id = ? AND account_id = ? AND outcome = 'booked' AND reason = 'archived_history'",
		sourceIDs, userID, account.AccountID).Updates(map[string]any{"outcome": "ignored", "reason": "archived_history_undone"})
	if result.Error != nil {
		return result.Error
	}
	if int(result.RowsAffected) != len(sourceIDs) {
		return ErrArchiveHistoryChanged
	}
	return nil
}
