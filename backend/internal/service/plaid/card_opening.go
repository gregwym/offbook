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
		if err := extendAutomaticOpening(ctx, db, a.UserID, a.ID, asset, fresh, true); err != nil {
			return err
		}
	}
	qty, err := rows.FoldQuantity(ctx, a.UserID, a.ID, asset)
	if err != nil {
		return err
	}
	return repository.NewPositionRepository(db).Upsert(ctx, &model.Position{UserID: a.UserID, AccountID: a.ID, AssetID: asset, Quantity: qty})
}

// Called inside the sync transaction for bank and credit card accounts.
// Investment openings use extendInvestmentOpenings, which also checks both
// trade legs and the original holdings report. A match records a cutoff, not
// an edited opening. Offset only history earlier than every matched statement.
func extendAutomaticOpening(ctx context.Context, db *gorm.DB, uid, aid, asset int64, fresh []string, card bool) error {
	var h struct {
		ReportID, OpeningID int64
		FirstDay            time.Time
		Net                 decimal.Decimal
	}
	result := db.WithContext(ctx).Raw(`WITH reports AS (
		SELECT id, source, (as_of AT TIME ZONE 'UTC')::date AS day, card_resolution->>'action' AS action
		FROM account_balance_observations WHERE user_id=@owner AND account_id=@account AND asset_id=@asset
	), first_report AS (
		SELECT id, day FROM reports WHERE source='plaid' ORDER BY id LIMIT 1
	), entries AS (
		SELECT id, transaction_date, source, import_job_id, caused_by_observation_id, kind, deleted_at, acknowledged_at
		FROM transactions WHERE user_id=@owner AND account_id=@account AND asset_id=@asset
		  AND kind IN ('opening_balance','adjustment')
	)
	SELECT b.id AS report_id, coalesce(p.id,0) AS opening_id,
	       sum(t.amount) AS net, min(t.transaction_date) AS first_day
	FROM first_report b
	LEFT JOIN entries p ON p.kind='opening_balance'
	JOIN transactions t ON t.user_id=@owner AND t.account_id=@account AND t.asset_id=@asset
	WHERE t.deleted_at IS NULL AND NOT t.pending AND t.plaid_transaction_id IN @fresh
	  AND t.transaction_date < b.day AND p.acknowledged_at IS NULL
 -- A snapshot without an activity start does not prove coverage.
      AND (@card OR (p.transaction_date < b.day AND
          (t.transaction_date < p.transaction_date OR EXISTS (
            SELECT FROM ingestion_jobs j, jsonb_array_elements(j.reconciliation->'booked') AS entry
            JOIN transactions covered ON covered.id=(entry->>'id')::bigint AND covered.deleted_at IS NULL
            WHERE j.user_id=t.user_id AND j.account_id=t.account_id
              AND entry->>'opening_id'=p.id::text AND t.transaction_date < (entry->>'anchor')::date
          ))))
	  AND NOT EXISTS (SELECT FROM reports s WHERE s.source <> 'plaid'
	    AND (s.action IS DISTINCT FROM 'match' OR s.id < b.id OR t.transaction_date >= s.day))
	  AND NOT EXISTS (SELECT FROM entries e WHERE e.id IS DISTINCT FROM p.id)
	  AND (p.id IS NULL OR (p.source='system' AND p.import_job_id IS NULL AND p.deleted_at IS NULL
	    AND p.caused_by_observation_id=b.id AND NOT EXISTS (SELECT FROM ingestion_jobs j,
              jsonb_array_elements(j.reconciliation->'changes') AS change
              WHERE j.user_id=t.user_id AND j.account_id=t.account_id AND j.undone_at IS NULL
              AND change->>'proof' IS NOT NULL AND change->>'id'=p.id::text)
            AND NOT EXISTS (SELECT FROM correction_receipts r
	      WHERE r.user_id=t.user_id AND r.changes @> jsonb_build_array(
	        jsonb_build_object('action','opening','transaction_id',p.id)))))
	GROUP BY b.id, p.id`, map[string]any{
		"owner": uid, "account": aid, "asset": asset, "fresh": fresh, "card": card,
	}).Scan(&h)
	if result.Error != nil || result.RowsAffected == 0 {
		return result.Error
	}
	if h.OpeningID == 0 {
		// A matching first report in older versions represented a zero opening
		// without a row. A withdrawn opening still has a deleted row above.
		description := "Opening balance"
		return repository.NewTransactionRepository(db).Create(ctx, &model.Transaction{
			UserID: uid, AccountID: aid, AssetID: asset,
			Kind: model.KindOpeningBalance, Source: "system", Description: &description,
			TransactionDate: h.FirstDay, Amount: h.Net.Neg(), CausedByObservationID: &h.ReportID,
		})
	}
	return db.WithContext(ctx).Model(&model.Transaction{}).
		Where("user_id=? AND account_id=? AND asset_id=? AND id=?", uid, aid, asset, h.OpeningID).
		Updates(map[string]any{
			"amount":           gorm.Expr("amount - ?", h.Net),
			"transaction_date": gorm.Expr("least(transaction_date, ?::date)", h.FirstDay),
		}).Error
}
