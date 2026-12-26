package repository

import (
	"context"
	"crypto/rand"
	"strconv"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// OpenReceipt starts a receipt. The database notes every row that tx changes
// from here on, so all of it can be undone (ADR 0042).
func OpenReceipt(ctx context.Context, tx *gorm.DB, r *model.ChangeReceipt) error {
	tx = tx.WithContext(ctx)
	if err := LockLedger(ctx, tx, r.UserID); err != nil {
		return err
	}
	if r.OperationHash == nil {
		r.OperationHash = make([]byte, 32)
		_, _ = rand.Read(r.OperationHash)
	}
	if r.RequestDigest == nil {
		r.RequestDigest = r.OperationHash
	}
	if err := tx.Omit("UndoneBy").Create(r).Error; err != nil {
		return err
	}
	// UTC keeps the timestamps inside the noted rows comparable.
	return tx.Exec(`SELECT set_config('timezone', 'UTC', TRUE), set_config('offbook.receipt_id', ?, TRUE)`, strconv.FormatInt(r.ID, 10)).Error
}

// CloseReceipt ends it and counts the entries that changed. When nothing at all
// changed it takes the receipt away, so there is nothing to undo.
func CloseReceipt(ctx context.Context, tx *gorm.DB, r *model.ChangeReceipt) (int, error) {
	tx = tx.WithContext(ctx)
	if err := tx.Exec(`SELECT set_config('offbook.receipt_id', '', TRUE)`).Error; err != nil {
		return 0, err
	}
	var changed struct{ Entries, Rows int }
	if err := tx.Raw(`SELECT count(DISTINCT row_id) FILTER (WHERE table_name = 'transactions') AS entries, count(*) AS rows
		FROM record_changes WHERE receipt_id = ?`, r.ID).Scan(&changed).Error; err != nil {
		return 0, err
	}
	if changed.Rows > 0 {
		return changed.Entries, nil
	}
	err := tx.Delete(r).Error
	r.ID = 0
	return 0, err
}
