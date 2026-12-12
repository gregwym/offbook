package plaid

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type historicalCashActivity struct {
	ID              int64
	AccountID       int64
	AssetID         int64
	TransactionDate time.Time
	Amount          decimal.Decimal
}

func changedPlaidTransactionIDs(added, modified []PlaidTransaction, removed []RemovedPlaidTransaction) []string {
	ids := make(map[string]struct{}, len(added)+len(modified)+len(removed))
	for _, row := range added {
		ids[row.PlaidTransactionID] = struct{}{}
		ids[row.PendingTransactionID] = struct{}{}
	}
	for _, row := range modified {
		ids[row.PlaidTransactionID] = struct{}{}
	}
	for _, row := range removed {
		ids[row.PlaidTransactionID] = struct{}{}
	}
	delete(ids, "")
	out := make([]string, 0, len(ids))
	for id := range ids {
		out = append(out, id)
	}
	return out
}

// Snapshot only rows this batch may change, on cash positions whose opening was
// established by Plaid. Same-day rows are handled by the current reconciliation.
func readHistoricalCashActivity(ctx context.Context, tx *gorm.DB, userID int64, itemID, today string, ids []string) (map[int64]historicalCashActivity, error) {
	rows := make(map[int64]historicalCashActivity)
	for batch := range slices.Chunk(ids, 1000) {
		var matches []historicalCashActivity
		err := tx.WithContext(ctx).Raw(`
			SELECT t.id, t.account_id, t.asset_id, t.transaction_date, t.amount
			FROM transactions t
			JOIN accounts a ON a.id = t.account_id AND a.user_id = t.user_id
			WHERE t.user_id = ? AND t.plaid_transaction_id IN ? AND t.deleted_at IS NULL
				AND t.transaction_date < ?::date AND t.source = 'plaid'
				AND a.plaid_item_id = ? AND a.deleted_at IS NULL AND a.is_active
				AND a.account_type NOT IN ('investment', 'crypto') AND t.asset_id = a.primary_quote_asset_id
				AND EXISTS (
					SELECT 1 FROM transactions opening
					JOIN account_balance_observations o ON o.id = opening.caused_by_observation_id
						AND o.user_id = opening.user_id AND o.account_id = opening.account_id AND o.asset_id = opening.asset_id
					WHERE opening.user_id = t.user_id AND opening.account_id = t.account_id AND opening.asset_id = t.asset_id
						AND opening.deleted_at IS NULL AND opening.kind = 'opening_balance'
						AND opening.source = 'system' AND opening.import_job_id IS NULL
						AND o.source = 'plaid' AND o.import_job_id IS NULL
						AND NOT EXISTS (
							SELECT 1 FROM account_balance_observations earlier
							WHERE earlier.user_id = t.user_id AND earlier.account_id = t.account_id AND earlier.asset_id = t.asset_id
								AND earlier.as_of <= o.as_of AND (earlier.source <> 'plaid' OR earlier.import_job_id IS NOT NULL)
						)
				)
		`, userID, batch, today, itemID).Scan(&matches).Error
		if err != nil {
			return nil, fmt.Errorf("plaid: read historical card activity: %w", err)
		}
		for _, row := range matches {
			rows[row.ID] = row
		}
	}
	return rows, nil
}

func rebaseCashBalances(ctx context.Context, tx *gorm.DB, userID int64, before, after map[int64]historicalCashActivity) error {
	movements := make(map[observedPositionKey][]balanceMovement)
	record := func(row historicalCashActivity, amount decimal.Decimal) {
		key := observedPositionKey{row.AccountID, row.AssetID}
		movements[key] = append(movements[key], balanceMovement{row.TransactionDate, amount})
	}
	for id, row := range before {
		if current, ok := after[id]; ok && row.AccountID == current.AccountID && row.AssetID == current.AssetID &&
			row.TransactionDate.Equal(current.TransactionDate) && row.Amount.Equal(current.Amount) {
			delete(after, id)
			continue
		}
		record(row, row.Amount.Neg())
	}
	for _, row := range after {
		record(row, row.Amount)
	}
	for key, changes := range movements {
		if err := rebasePlaidBalance(ctx, tx, userID, key, changes, false); err != nil {
			return err
		}
	}
	return nil
}
