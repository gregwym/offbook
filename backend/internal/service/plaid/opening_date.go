package plaid

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// The opening is part of the ledger history; the observation documents when
// Plaid reported the balance. Keep their dates independent.
func alignPlaidOpeningDates(ctx context.Context, tx *gorm.DB, userID int64, itemID string) error {
	err := tx.WithContext(ctx).Exec(`
		WITH openings AS (
			SELECT opening.id,
				LEAST((o.as_of AT TIME ZONE 'UTC')::date, (
					SELECT t.transaction_date FROM transactions t
					WHERE t.user_id = opening.user_id AND t.account_id = opening.account_id
						AND t.asset_id = opening.asset_id AND t.deleted_at IS NULL AND NOT t.pending
						AND t.source = 'plaid' AND t.plaid_transaction_id IS NOT NULL AND t.kind IN ?
					ORDER BY t.transaction_date
					LIMIT 1
				)) AS start_date
			FROM transactions opening
			JOIN accounts a ON a.id = opening.account_id AND a.user_id = opening.user_id
			JOIN account_balance_observations o ON o.id = opening.caused_by_observation_id
				AND o.user_id = opening.user_id AND o.account_id = opening.account_id AND o.asset_id = opening.asset_id
			WHERE opening.user_id = ? AND a.plaid_item_id = ? AND a.is_active AND a.deleted_at IS NULL
				AND opening.deleted_at IS NULL AND opening.kind = ? AND opening.source = 'system' AND opening.import_job_id IS NULL
				AND o.source = 'plaid' AND o.import_job_id IS NULL
				AND NOT EXISTS (
					SELECT 1 FROM account_balance_observations peer
					WHERE peer.user_id = o.user_id AND peer.account_id = o.account_id AND peer.asset_id = o.asset_id
						AND peer.as_of = o.as_of AND peer.id <> o.id AND peer.source = 'plaid' AND peer.import_job_id IS NULL
				)
				AND NOT EXISTS (
					SELECT 1 FROM account_balance_observations earlier
					WHERE earlier.user_id = o.user_id AND earlier.account_id = o.account_id AND earlier.asset_id = o.asset_id
						AND earlier.as_of <= o.as_of AND (earlier.source <> 'plaid' OR earlier.import_job_id IS NOT NULL)
				)
		)
		UPDATE transactions t SET transaction_date = openings.start_date, updated_at = NOW()
		FROM openings WHERE t.id = openings.id AND t.transaction_date IS DISTINCT FROM openings.start_date
	`, []string{model.KindFlow, model.KindTradeLeg}, userID, itemID, model.KindOpeningBalance).Error
	if err != nil {
		return fmt.Errorf("plaid: align opening balance dates: %w", err)
	}
	return nil
}
