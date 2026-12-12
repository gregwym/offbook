package plaid

import (
	"context"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

const archivedHistoryReady = "archived_history_ready"

// An undo performed by this version makes its captured bank history available
// to the restored source. Previously retired connections stay read-only until
// their scoped recovery is selected.
func queueArchivedBankHistory(tx *gorm.DB, userID, replacementID int64) error {
	return tx.Exec(`UPDATE plaid_source_rows source SET reason = ?
		FROM plaid_account_links link
		WHERE source.user_id = ? AND source.plaid_item_id = ? AND source.product = 'bank'
			AND source.outcome = 'pending_review' AND source.reason = 'account_or_history_review'
			AND source.transaction_id IS NULL AND source.provider_account_id = link.external_id
			AND source.user_id = link.user_id AND source.plaid_item_id = link.plaid_item_id
			AND source.account_id = link.account_id AND link.retired`, archivedHistoryReady, userID, replacementID).Error
}

func (s *Service) recoverQueuedBankHistory(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, rules []categorization.CompiledRule) (int64, error) {
	var accounts []int64
	err := tx.Raw(`SELECT a.id FROM accounts a
		WHERE a.user_id = ? AND a.plaid_item_id = ? AND a.deleted_at IS NULL AND a.is_active
			AND EXISTS (SELECT 1 FROM plaid_source_rows r WHERE r.user_id = a.user_id AND r.account_id = a.id
				AND r.outcome = 'pending_review' AND r.reason = ?)
		ORDER BY a.id`, item.UserID, item.PlaidItemID, archivedHistoryReady).Scan(&accounts).Error
	if err != nil {
		return 0, err
	}
	today := time.Now().UTC().Format(time.DateOnly)
	var recovered int64
	receipt := archivedRecoveryReceipt{OriginalID: item.ID}
	for _, accountID := range accounts {
		binding, err := lockRetiredBankBinding(tx, item, accountID)
		if err != nil {
			return 0, err
		}
		if binding == nil {
			continue
		}
		plan, _, err := planArchivedBankHistory(ctx, tx, item, *binding, "0001-01-01", today, true)
		if err != nil {
			return 0, err
		}
		if plan.sources == 0 {
			continue
		}
		applied, err := s.applyArchiveBankPlan(ctx, tx, item.UserID, *binding, plan, rules)
		if err != nil {
			return 0, err
		}
		receipt.Accounts = append(receipt.Accounts, applied)
		recovered += int64(len(applied.Entries))
	}
	_, err = receipt.save(ctx, tx)
	return recovered, err
}
