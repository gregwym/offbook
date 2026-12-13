package plaid

import (
	"context"
	"crypto/sha256"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// Reconciliation checkpoints describe observations. Offsets can lack one,
// so return their review IDs independently of the checkpoint page.
func (s *CorrectionReceipts) AdjustmentsToReview(ctx context.Context, userID, accountID, assetID int64, from, to string) ([]int64, error) {
	db := s.db.WithContext(ctx)
	var rows []receiptRow
	err := db.Table("correction_receipts r").Select("r.*").
		Where("r.user_id=? AND r.undo_of IS NULL AND r.changes @> ?::jsonb", userID, fmt.Sprintf(`[{"action":"offset","account_id":%d}]`, accountID)).
		Where("NOT EXISTS (SELECT FROM correction_receipts u WHERE u.user_id=r.user_id AND u.undo_of=r.id)").
		Order("r.id DESC").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, r := range rows {
		for _, ch := range r.Changes {
			if ch.Action != "offset" || ch.AccountID != accountID || (assetID != 0 && ch.AssetID != assetID) || ch.After == nil ||
				ch.After.Date < from || (to != "" && ch.After.Date > to) {
				continue
			}
			if ch.offsetNeedsReview(db, userID) {
				ids = append(ids, ch.TransactionID)
			}
		}
	}
	return ids, nil
}

func (ch *CorrectionChange) offsetNeedsReview(tx *gorm.DB, userID int64) bool {
	if ch.After == nil || ch.After.Amount == nil {
		return true
	}
	_, err := offsetUndoLines(tx.Statement.Context, tx, userID, []CorrectionChange{*ch})
	if err == nil {
		return false
	}
	// An explicit withdrawal has its own receipt, unlike an unrelated web edit.
	var id int64
	err = tx.Raw(`SELECT r.id FROM correction_receipts r
        WHERE r.user_id=? AND r.undo_of IS NULL AND r.changes @> ?::jsonb
        AND NOT EXISTS (SELECT FROM correction_receipts u WHERE u.user_id=r.user_id AND u.undo_of=r.id)
        AND EXISTS (SELECT FROM transactions t WHERE t.user_id=r.user_id AND t.id=? AND t.deleted_at IS NOT NULL)`,
		userID, fmt.Sprintf(`[{"action":"withdraw_adjustment","transaction_id":%d}]`, ch.TransactionID), ch.TransactionID).Scan(&id).Error
	ch.WithdrawnBy = id
	return err != nil || id == 0
}

// A stale offset may be deliberately removed. Bind the new approval to the
// current evidence, even when a provider revision did not move the ledger.
func withdrawalEvidence(tx *gorm.DB, userID int64, line *CorrectionLine) error {
	var link struct{ OriginalID, SourceID int64 }
	err := tx.Raw(`SELECT (c->>'original_id')::bigint AS original_id, (c->>'source_id')::bigint AS source_id
        FROM correction_receipts r, jsonb_array_elements(r.changes) c
        WHERE r.user_id=? AND r.undo_of IS NULL AND c->>'action'='offset' AND c->>'transaction_id'=?`,
		userID, fmt.Sprint(line.TransactionID)).Scan(&link).Error
	if err != nil {
		return err
	}
	line.OriginalID, line.SourceID = link.OriginalID, link.SourceID
	var evidence string
	// Include earlier restorations so an old approval cannot remove the same row again.
	err = tx.Raw(`SELECT jsonb_build_array(
        (SELECT max(u.id) FROM correction_receipts r JOIN correction_receipts u ON u.user_id=r.user_id AND u.undo_of=r.id
         WHERE r.user_id=? AND r.changes @> ?::jsonb),
        (SELECT jsonb_build_array(t.id,t.updated_at,t.deleted_at,t.amount,t.asset_id,t.transaction_date,t.transfer_pair_id)
         FROM transactions t WHERE t.user_id=? AND t.account_id=? AND t.id=?),
        (SELECT jsonb_build_array(o.id,o.observed_quantity,o.as_of,o.source)
         FROM account_balance_observations o WHERE o.user_id=? AND o.account_id=? AND o.asset_id=? AND o.id=?),
        (SELECT jsonb_agg(jsonb_build_array(s.id,s.booked_date,s.event,s.outcome,s.reason,s.transaction_id)
                          ORDER BY s.replay_seen_at DESC NULLS LAST,s.id DESC)
         FROM plaid_source_rows s WHERE s.user_id=? AND s.account_id=? AND
         (s.transaction_id=? OR EXISTS (SELECT FROM plaid_source_rows a WHERE a.user_id=s.user_id AND a.id=?
          AND (s.plaid_item_id,s.product,s.provider_account_id,s.provider_id)=(a.plaid_item_id,a.product,a.provider_account_id,a.provider_id))))
        )::text`, userID, fmt.Sprintf(`[{"action":"withdraw_adjustment","transaction_id":%d}]`, line.TransactionID),
		userID, line.AccountID, link.OriginalID, userID, line.AccountID, line.AssetID, line.ObservationID,
		userID, line.AccountID, link.OriginalID, link.SourceID).Scan(&evidence).Error
	if err != nil {
		return err
	}
	line.Evidence = fmt.Sprintf("%x", sha256.Sum256([]byte(evidence)))
	return nil
}

func restoreAdjustmentLines(ctx context.Context, tx *gorm.DB, userID int64, changes []CorrectionChange) ([]CorrectionLine, error) {
	var lines []CorrectionLine
	for _, ch := range changes {
		before := ch.Before
		if ch.Action != "withdraw_adjustment" || before == nil || before.RemovedAt == nil || before.Version == nil {
			return nil, ErrCorrectionConflict
		}
		var r model.Transaction
		err := tx.Unscoped().Take(&r, "user_id=? AND id=? AND deleted_at=? AND deleted_by=?", userID, ch.TransactionID, *before.RemovedAt, model.DeletedByUser).Error
		if err != nil {
			return nil, ErrCorrectionConflict
		}
		a, err := repository.NewAccountRepository(tx).GetByID(ctx, userID, r.AccountID)
		if err != nil {
			return nil, err
		}
		if !a.IsActive || r.Kind != model.KindAdjustment || r.Source != "system" || r.Pending || r.TransferPairID != nil || r.ImportJobID != nil ||
			r.AccountID != ch.AccountID || r.AssetID != ch.AssetID || !r.UpdatedAt.Equal(*before.Version) ||
			!r.Amount.Equal(*before.Amount) || r.TransactionDate.Format(time.DateOnly) != before.Date {
			return nil, ErrCorrectionConflict
		}
		if r.CausedByObservationID != nil {
			var n int64
			if err := tx.Model(&model.Transaction{}).Where("user_id=? AND account_id=? AND asset_id=? AND caused_by_observation_id=? AND kind=?",
				userID, r.AccountID, r.AssetID, *r.CausedByObservationID, model.KindAdjustment).Count(&n).Error; err != nil {
				return nil, err
			}
			if n > 0 {
				return nil, ErrCorrectionConflict
			}
		}
		line := CorrectionLine{CorrectionItem: CorrectionItem{Action: "restore_adjustment", TransactionID: r.ID},
			AccountID: r.AccountID, AssetID: r.AssetID, Date: before.Date, UpdatedAt: r.UpdatedAt.UTC(), Delta: r.Amount, ObservationID: r.CausedByObservationID}
		if err := withdrawalEvidence(tx, userID, &line); err != nil {
			return nil, err
		}
		if line.Evidence != before.Evidence {
			return nil, ErrCorrectionConflict
		}
		lines = append(lines, line)
	}
	return lines, nil
}

func restoreAdjustment(tx *gorm.DB, userID int64, line CorrectionLine) (CorrectionChange, error) {
	// The preview was rebuilt under row locks, including the soft-deleted rows.
	upd := tx.Unscoped().Model(&model.Transaction{}).Where("id=? AND user_id=? AND deleted_at IS NOT NULL AND deleted_by=?", line.TransactionID, userID, model.DeletedByUser).
		UpdateColumns(map[string]any{"deleted_by": nil, "deleted_at": nil})
	if upd.Error != nil {
		return CorrectionChange{}, upd.Error
	}
	if upd.RowsAffected != 1 {
		return CorrectionChange{}, ErrCorrectionConflict
	}
	return CorrectionChange{Action: "withdraw_adjustment", AccountID: line.AccountID, AssetID: line.AssetID, TransactionID: line.TransactionID,
		After: &CorrectionValue{Date: line.Date, Amount: &line.Delta, Version: &line.UpdatedAt}}, nil
}
