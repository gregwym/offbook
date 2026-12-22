package plaid

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

var (
	ErrPendingReplacementDependsOnOriginal = errors.New("undo or finish the pending replacement before disconnecting the original connection")
	ErrUndoReplacementRequired             = errors.New("use Undo replacement to restore the original connection before disconnecting this replacement")
	ErrUndoReplacementChanged              = errors.New("this replacement can no longer be undone because the account connections or import status changed")
	ErrOriginalConnectionUnavailable       = errors.New("the original connection cannot access all of its accounts; reauthorize it and try again")
)

type restorableBinding struct {
	Prior               accountLink `gorm:"embedded"`
	OriginalPlaidItemID string
	OriginalAvailable   bool
	ReplacementLinkID   int64
	PersistentID        *string
}

// Keep the prior binding if its connection was disconnected during this
// replacement. Connections disconnected before it began are older history.
func pendingReplacementBindings(db *gorm.DB, userID int64) *gorm.DB {
	return db.Table("accounts AS a").
		Joins(`JOIN plaid_items AS replacement ON replacement.user_id = a.user_id AND replacement.plaid_item_id = a.plaid_item_id
			AND replacement.deleted_at IS NULL AND replacement.status = 'active'`).
		Joins(`JOIN plaid_account_links AS current ON current.plaid_item_id = replacement.id AND current.user_id = a.user_id
			AND current.account_id = a.id AND current.external_id = a.plaid_account_id`).
		Joins(`JOIN plaid_account_links AS prior ON prior.user_id = a.user_id AND prior.account_id = a.id AND prior.retired`).
		Joins(`JOIN plaid_items AS original ON original.id = prior.plaid_item_id AND original.user_id = a.user_id
			AND original.id <> replacement.id`).
		Where(`a.user_id = ? AND a.deleted_at IS NULL AND a.is_active
			AND NOT current.retired AND current.relinked_at IS NOT NULL AND NOT current.history_verified
			AND COALESCE(replacement.cursor, '') = ''
			AND (original.deleted_at IS NULL OR original.deleted_at >= replacement.created_at)`, userID)
}

type replacementUndo struct {
	originalID          int64
	originalPlaidItemID string
	accounts            map[int64][]restorableBinding
}

// A pending replacement must keep its account bindings even if its original
// connection cannot be determined for every account.
func lookupReplacement(db *gorm.DB, replacement model.PlaidItem) (*replacementUndo, bool, error) {
	var bindings []restorableBinding
	if err := pendingReplacementBindings(db, replacement.UserID).Where("replacement.id = ?", replacement.ID).
		Select(`prior.*, original.plaid_item_id AS original_plaid_item_id,
			(original.deleted_at IS NULL AND original.status = 'active') AS original_available,
			current.id AS replacement_link_id, a.plaid_persistent_id AS persistent_id`).Scan(&bindings).Error; err != nil || len(bindings) == 0 {
		return nil, false, err
	}
	undo := &replacementUndo{
		originalID:          bindings[0].Prior.PlaidItemID,
		originalPlaidItemID: bindings[0].OriginalPlaidItemID,
		accounts:            make(map[int64][]restorableBinding),
	}
	for _, binding := range bindings {
		if binding.Prior.PlaidItemID != undo.originalID || !binding.OriginalAvailable {
			return nil, true, nil
		}
		if binding.Prior.RelinkedAt == nil || binding.Prior.HistoryVerified {
			id := *binding.Prior.AccountID
			undo.accounts[id] = append(undo.accounts[id], binding)
		}
	}
	var count int64
	if err := db.Model(&model.Account{}).Where("user_id = ? AND plaid_item_id = ? AND is_active", replacement.UserID, replacement.PlaidItemID).
		Count(&count).Error; err != nil || int64(len(undo.accounts)) != count {
		return nil, true, err
	}
	return undo, true, nil
}

// UndoReplacement transfers the whole pending replacement back to one original
// connection. An ordinary sync or Plaid Link callback cannot initiate this.
func (s *Service) UndoReplacement(ctx context.Context, userID int64, replacementID string) (string, error) {
	ctx = logging.WithPrivateLogs(ctx)
	if !s.Configured() || s.db == nil {
		return "", ErrNotConfigured
	}
	replacement, err := findDisconnectItem(ctx, s.itemRepo, userID, replacementID)
	if err != nil {
		return "", err
	}
	undo, _, err := lookupReplacement(s.db.WithContext(ctx), *replacement)
	if err != nil {
		return "", err
	}
	if undo == nil {
		return "", ErrUndoReplacementChanged
	}
	originalID := undo.originalPlaidItemID
	original, err := findDisconnectItem(ctx, s.itemRepo, userID, originalID)
	if err != nil {
		return "", err
	}
	token, err := s.box.Decrypt(original.AccessTokenEnc)
	if err != nil {
		return "", err
	}
	defer zeroBytes(token)
	visible, err := s.client.FetchAccounts(ctx, string(token))
	if err != nil {
		return "", ErrOriginalConnectionUnavailable
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
			return err
		}
		items := repository.NewPlaidItemRepository(tx)
		replacement, err := findDisconnectItem(ctx, items, userID, replacementID)
		if err != nil {
			return err
		}
		undo, _, err := lookupReplacement(tx, *replacement)
		if err != nil {
			return err
		}
		if undo == nil || undo.originalID != original.ID {
			return ErrUndoReplacementChanged
		}
		if err := restoreBindings(tx, originalID, undo.accounts, visible.Accounts); err != nil {
			return err
		}
		if err := items.SoftDelete(ctx, userID, replacement.ID); err != nil {
			return err
		}
		return queueArchivedBankHistory(tx, userID, replacement.ID)
	})
	return originalID, err
}

func restoreBindings(tx *gorm.DB, originalID string, accounts map[int64][]restorableBinding, visible []DiscoveredAccount) error {
	seen := make(map[string]bool, len(accounts))
	for _, candidates := range accounts {
		binding, externalID := restoredBinding(candidates, visible)
		if externalID == "" || seen[externalID] {
			return ErrOriginalConnectionUnavailable
		}
		seen[externalID] = true
		prior := binding.Prior
		update := tx.Model(&model.Account{}).Where("user_id = ? AND id = ? AND is_active", prior.UserID, *prior.AccountID).
			Updates(map[string]any{"plaid_item_id": originalID, "plaid_account_id": externalID})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return ErrUndoReplacementChanged
		}
		if err := tx.Model(&accountLink{}).Where("id = ?", binding.ReplacementLinkID).Update("retired", true).Error; err != nil {
			return err
		}
		prior.Retired = false
		if externalID == prior.ExternalID {
			if err := tx.Model(&prior).Update("retired", false).Error; err != nil {
				return err
			}
			continue
		}
		prior.ID, prior.ExternalID = 0, externalID
		if err := tx.Create(&prior).Error; err != nil {
			return err
		}
		if err := tx.Model(&transactionLink{}).Where("user_id = ? AND account_link_id = ?", prior.UserID, binding.Prior.ID).
			Update("account_link_id", prior.ID).Error; err != nil {
			return err
		}
	}
	return nil
}

func restoredBinding(candidates []restorableBinding, accounts []DiscoveredAccount) (restorableBinding, string) {
	var exact restorableBinding
	var persistent string
	var count int
	for _, account := range accounts {
		for _, candidate := range candidates {
			if account.PlaidAccountID != candidate.Prior.ExternalID {
				continue
			}
			if exact.Prior.ID != 0 {
				return restorableBinding{}, ""
			}
			exact = candidate
		}
		if account.PersistentID != "" && candidates[0].PersistentID != nil && account.PersistentID == *candidates[0].PersistentID {
			count++
			persistent = account.PlaidAccountID
		}
	}
	if exact.Prior.ID != 0 {
		return exact, exact.Prior.ExternalID
	}
	if len(candidates) == 1 && count == 1 {
		return candidates[0], persistent
	}
	return restorableBinding{}, ""
}
