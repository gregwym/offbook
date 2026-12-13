package plaid

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// Amounts in the approval must be exact strings. Only planner values are posted.
type CorrectionOrder struct {
	OperationID string                     `json:"operation_id" jsonschema:"Unique for this operation. Reuse only for an identical retry."`
	Digest      string                     `json:"digest"`
	Lines       []correctionFields[string] `json:"lines"`
}

func (r *receiptRow) checkActiveCorrection(tx *gorm.DB) {
	if r.UndoOf != nil || r.UndoneBy != nil {
		return
	}
	switch r.Changes[0].Action {
	case "opening":
		_, err := openingUndo(tx, r.UserID, r.Changes)
		r.NeedsReview = err != nil
	case "recover_source":
		_, err := recoveryUndoLines(tx.Statement.Context, tx, r.UserID, r.Changes)
		r.NeedsReview = err != nil
	case "offset":
		for i := range r.Changes {
			if r.Changes[i].offsetNeedsReview(tx, r.UserID) {
				r.NeedsReview = true
			}
		}
	}
}

// Never infer the undo set from the submitted lines. Recheck both sides
// against the receipt, including the latest institution revision.
func offsetUndoLines(ctx context.Context, tx *gorm.DB, userID int64, changes []CorrectionChange) ([]CorrectionLine, error) {
	var lines []CorrectionLine
	for _, ch := range changes {
		if ch.Action != "offset" || ch.OriginalVersion == nil || ch.After == nil || ch.After.Version == nil {
			return nil, ErrCorrectionConflict
		}
		orig, err := correctionLine(ctx, tx, userID, CorrectionItem{Action: "offset", TransactionID: ch.OriginalID}, true)
		if err != nil {
			return nil, err
		}
		offset, err := correctionLine(ctx, tx, userID, CorrectionItem{Action: "withdraw_adjustment", TransactionID: ch.TransactionID}, true)
		if err != nil {
			return nil, err
		}
		if !orig.UpdatedAt.Equal(*ch.OriginalVersion) || !offset.UpdatedAt.Equal(*ch.After.Version) ||
			orig.SourceID != ch.SourceID || orig.AccountID != ch.AccountID || offset.AccountID != ch.AccountID ||
			orig.AssetID != ch.AssetID || offset.AssetID != ch.AssetID || orig.Date != ch.After.Date || offset.Date != ch.After.Date ||
			!orig.Delta.Equal(*ch.After.Amount) || !offset.OriginalAmount.Equal(*ch.After.Amount) {
			return nil, ErrCorrectionConflict
		}
		lines = append(lines, offset)
	}
	return lines, nil
}

func lockCorrectionAccounts(tx *gorm.DB, userID int64, accounts []int64) error {
	slices.Sort(accounts)
	for _, id := range slices.Compact(accounts) {
		locked := tx.Exec("SELECT id FROM accounts WHERE user_id=? AND id=? AND deleted_at IS NULL AND is_active FOR UPDATE", userID, id)
		if locked.Error != nil {
			return locked.Error
		}
		if locked.RowsAffected != 1 {
			return ErrCorrectionSelection
		}
		if err := tx.Exec("SELECT id FROM transactions WHERE user_id=? AND account_id=? ORDER BY id FOR UPDATE", userID, id).Error; err != nil {
			return err
		}
		if err := tx.Exec("SELECT id FROM account_balance_observations WHERE user_id=? AND account_id=? ORDER BY id FOR SHARE", userID, id).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *CorrectionReceipts) ApplyCorrection(ctx context.Context, userID int64, in CorrectionOrder, undoOf int64) (CorrectionReceipt, error) {
	return s.applyOrder(ctx, userID, in, undoOf, "offset")
}

func (s *CorrectionReceipts) RecoverBankEntries(ctx context.Context, userID int64, in CorrectionOrder) (CorrectionReceipt, error) {
	return s.applyOrder(ctx, userID, in, 0, "recover_source")
}

func (s *CorrectionReceipts) WithdrawAdjustments(ctx context.Context, userID int64, in CorrectionOrder) (CorrectionReceipt, error) {
	return s.applyOrder(ctx, userID, in, 0, "withdraw_adjustment")
}

func (s *CorrectionReceipts) applyOrder(ctx context.Context, userID int64, in CorrectionOrder, undoOf int64, action string) (CorrectionReceipt, error) {
	// Check the tool boundary even for a retry that would return a stored receipt.
	if undoOf == 0 {
		for _, line := range in.Lines {
			if line.Action != action {
				return CorrectionReceipt{}, ErrCorrectionSelection
			}
		}
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return CorrectionReceipt{}, err
	}
	return s.Record(ctx, userID, in.OperationID, sha256.Sum256(raw), undoOf, func(tx *gorm.DB) ([]CorrectionChange, error) {
		ctx := tx.Statement.Context
		var items []CorrectionItem
		var accounts []int64
		for _, l := range in.Lines {
			accounts = append(accounts, l.AccountID)
			if undoOf == 0 {
				items = append(items, CorrectionItem{ResolveConfirmedNew: l.ConfirmedNewLinkID != 0, Statement: l.Statement, Action: l.Action, TransactionID: l.TransactionID, SourceID: l.SourceID})
			}
		}
		if err := lockCorrectionAccounts(tx, userID, accounts); err != nil {
			return nil, err
		}
		prepared := &bankRecoveryPlan{}
		plan, err := previewCorrections(ctx, tx, userID, items, undoOf, prepared)
		if err != nil {
			return nil, err
		}
		expected, err := json.Marshal(plan.Lines)
		if err != nil {
			return nil, err
		}
		approved, err := json.Marshal(in.Lines)
		if err != nil {
			return nil, err
		}
		if plan.Digest != in.Digest || !bytes.Equal(expected, approved) {
			return nil, ErrCorrectionConflict
		}
		if plan.Lines[0].Action == "recover_source" || plan.Lines[0].Action == "undo_recovery" {
			return prepared.apply(ctx, tx, userID, plan)
		}
		rows := repository.NewTransactionRepository(tx)
		var changes []CorrectionChange
		for _, line := range plan.Lines {
			switch line.Action {
			case "revise_opening", "withdraw_opening", "restore_opening":
				change, err := changeOpening(tx, userID, line)
				if err != nil {
					return nil, err
				}
				changes = append(changes, change)
				continue
			case "restore_adjustment":
				change, err := restoreAdjustment(tx, userID, line)
				if err != nil {
					return nil, err
				}
				changes = append(changes, change)
				continue
			case "withdraw_adjustment":
				if err := rows.SoftDelete(ctx, userID, line.TransactionID); err != nil {
					return nil, err
				}
				var removed model.Transaction
				if e := tx.Unscoped().Select("deleted_at").Take(&removed, "user_id=? AND id=?", userID, line.TransactionID).Error; e != nil {
					return nil, e
				}
				changes = append(changes, CorrectionChange{
					OriginalID: line.OriginalID, SourceID: line.SourceID,
					Action: line.Action, AccountID: line.AccountID, AssetID: line.AssetID, TransactionID: line.TransactionID,
					Before: &CorrectionValue{RemovedAt: &removed.DeletedAt.Time, Evidence: line.Evidence, Date: line.Date, Amount: &line.OriginalAmount, Version: &line.UpdatedAt},
				})
				continue
			}
			if line.Action != "offset" {
				return nil, ErrCorrectionSelection
			}
			dt, err := time.Parse(time.DateOnly, line.Date)
			if err != nil {
				return nil, err
			}
			desc := "Offset of a selected ledger entry"
			entry := model.Transaction{UserID: userID, AccountID: line.AccountID, AssetID: line.AssetID,
				Amount: line.Delta, Kind: model.KindAdjustment, Source: "system", TransactionDate: dt, Description: &desc}
			if err := rows.Create(ctx, &entry); err != nil {
				return nil, err
			}
			if err := tx.Take(&entry, entry.ID).Error; err != nil {
				return nil, err
			}
			changes = append(changes, CorrectionChange{Action: line.Action, AccountID: line.AccountID, AssetID: line.AssetID, SourceID: line.SourceID,
				TransactionID: entry.ID, OriginalID: line.TransactionID, OriginalVersion: &line.UpdatedAt,
				After: &CorrectionValue{Date: line.Date, Amount: &entry.Amount, Version: &entry.UpdatedAt}})
		}
		for _, p := range plan.Positions {
			if err := refreshInvestmentPosition(ctx, tx, rows, userID, observedPositionKey{p.AccountID, p.AssetID}); err != nil {
				return nil, err
			}
		}
		return changes, nil
	})
}
