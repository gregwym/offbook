package plaid

import (
	"context"
	"slices"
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
	return s.recoverBankHistory(ctx, tx, item, rules, accounts, nil)
}

func (s *Service) recoverLiveHistory(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, sources []*sourceCapture, rules []categorization.CompiledRule) (int64, error) {
	var accounts []int64
	live := make(map[bankProviderKey]string)
	for _, capture := range sources {
		r := capture.row
		if r.AccountID == nil || r.Outcome != "pending_review" || r.Event == "removed" {
			continue
		}
		live[bankProviderKey{r.ProviderAccountID, r.ProviderID}] = r.PayloadDigest
		accounts = append(accounts, *r.AccountID)
	}
	slices.Sort(accounts)
	return s.recoverBankHistory(ctx, tx, item, rules, slices.Compact(accounts), live)
}

func (s *Service) recoverBankHistory(ctx context.Context, tx *gorm.DB, item *model.PlaidItem, rules []categorization.CompiledRule, accounts []int64, live map[bankProviderKey]string) (int64, error) {
	scope := bankSourceScope{from: "0001-01-01", to: time.Now().UTC().Format(time.DateOnly), readyOnly: live == nil, live: live}
	var recovered int64
	receipt := archivedRecoveryReceipt{OriginalID: item.ID}
	for _, accountID := range accounts {
		var binding *bankBackfillAccount
		var err error
		if live == nil {
			binding, err = lockRetiredBankBinding(tx, item, accountID)
		} else {
			if err := lockBankHistory(tx, item, accountID); err != nil {
				return 0, err
			}
			binding, err = activeBankBinding(tx, item, accountID, true)
		}
		if err != nil {
			return 0, err
		}
		if binding == nil || binding.LinkID == 0 {
			continue
		}
		plan, _, err := planArchivedBankHistory(ctx, tx, item, *binding, scope)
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
	_, err := receipt.save(ctx, tx)
	return recovered, err
}
