package plaid

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// Only newly booked history can move an automatic opening. Later live reports are
// evidence, never a reason to absorb new spending into the opening.
func reconcileCard(ctx context.Context, db *gorm.DB, a model.Account, report *decimal.Decimal, fresh []string, notReady bool) error {
	rows := repository.NewTransactionRepository(db)
	asset := a.PrimaryQuoteAssetID
	now := time.Now().UTC()
	fold, err := rows.FoldQuantityThrough(ctx, a.UserID, a.ID, asset, now)
	if err != nil {
		return err
	}
	anchored, err := rows.HasBalanceHistory(ctx, a.UserID, a.ID, asset)
	if err != nil {
		return err
	}
	var opening model.Transaction
	if !anchored && report != nil {
		activity, err := rows.ListByAccountAndAsset(ctx, a.UserID, a.ID, asset)
		if err != nil {
			return err
		}
		if notReady && len(activity) == 0 {
			report = nil
		} else {
			date := now
			for _, r := range activity {
				if r.TransactionDate.Format(time.DateOnly) > now.Format(time.DateOnly) {
					continue
				}
				if r.Pending {
					fold = fold.Sub(r.Amount)
				} else if r.TransactionDate.Before(date) {
					date = r.TransactionDate
				}
			}
			description := "Opening balance"
			opening = model.Transaction{UserID: a.UserID, AccountID: a.ID, AssetID: asset, Kind: model.KindOpeningBalance, Source: "system", Description: &description, TransactionDate: date, Amount: report.Sub(fold)}
		}
	}
	if report != nil {
		o := model.AccountBalanceObservation{UserID: a.UserID, AccountID: a.ID, AssetID: asset, AsOf: now, Source: "plaid", ObservedQuantity: *report}
		if err := repository.NewBalanceObservationRepository(db).Insert(ctx, &o); err != nil {
			return err
		}
		if opening.Kind == model.KindOpeningBalance {
			opening.CausedByObservationID = &o.ID
			if err := rows.Create(ctx, &opening); err != nil {
				return err
			}
		}
	}
	if anchored && len(fresh) > 0 {
		// Keep the original report and entry ID, including for a zero opening.
		err = db.Exec(`UPDATE transactions o SET amount=o.amount-h.net,
     transaction_date=least(o.transaction_date,h.first_day), updated_at=now()
   FROM (
    SELECT p.id, sum(t.amount) net, min(t.transaction_date) first_day
    FROM transactions p JOIN account_balance_observations b ON b.id=p.caused_by_observation_id
    JOIN transactions t ON t.account_id=p.account_id AND t.asset_id=p.asset_id AND t.user_id=p.user_id
    WHERE p.user_id=? AND p.account_id=? AND p.asset_id=? AND p.kind='opening_balance'
      AND p.source='system' AND p.import_job_id IS NULL AND b.source='plaid'
      AND NOT EXISTS (SELECT FROM account_balance_observations s
        WHERE s.account_id=p.account_id AND s.asset_id=p.asset_id
        AND (s.source <> 'plaid' OR (s.as_of,s.id)<(b.as_of,b.id)))
      AND NOT EXISTS (SELECT FROM transactions other WHERE other.account_id=p.account_id
        AND other.asset_id=p.asset_id AND other.kind IN ('opening_balance','adjustment') AND other.id<>p.id)
      AND NOT EXISTS (SELECT FROM correction_receipts r WHERE r.user_id=p.user_id
        AND r.changes @> jsonb_build_array(jsonb_build_object('action','opening','transaction_id',p.id)))
      AND p.deleted_at IS NULL AND t.deleted_at IS NULL AND NOT t.pending
      AND t.plaid_transaction_id IN ? AND t.transaction_date < (b.as_of AT TIME ZONE 'UTC')::date
    GROUP BY p.id
   ) h WHERE o.id=h.id AND o.deleted_at IS NULL`, a.UserID, a.ID, asset, fresh).Error
		if err != nil {
			return err
		}
	}
	qty, err := rows.FoldQuantity(ctx, a.UserID, a.ID, asset)
	if err != nil {
		return err
	}
	return repository.NewPositionRepository(db).Upsert(ctx, &model.Position{UserID: a.UserID, AccountID: a.ID, AssetID: asset, Quantity: qty})
}
