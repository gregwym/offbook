package plaid

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/repository"
)

var (
	ErrCorrectionConflict = errors.New("correction already recorded with different parameters or already reversed")
	ErrReceiptSelector    = errors.New("provide one operation ID or positive receipt ID")
)

// A missing side means the row did not exist. Zero is a recorded amount.
type CorrectionValue struct {
	RemovedAt *time.Time       `json:"removed_at,omitempty"`
	Evidence  string           `json:"evidence,omitempty"`
	Version   *time.Time       `json:"version,omitempty"`
	Date      string           `json:"date"`
	Amount    *decimal.Decimal `json:"amount"`
}

// Record edits retain only approved business fields. Never include private
// banking details, notes or original source payloads.
type CorrectionChange struct {
	Record             *RecordChange `json:"record,omitempty"`
	ConfirmedNewLinkID int64         `json:"confirmed_new_link_id,omitempty"`

	Statement       *StatementWindow `json:"statement,omitempty"`
	WithdrawnBy     int64            `json:"withdrawn_by,omitempty"`
	OriginalVersion *time.Time       `json:"original_version,omitempty"`
	Action          string           `json:"action"`
	AccountID       int64            `json:"account_id"`
	AssetID         int64            `json:"asset_id"`
	TransactionID   int64            `json:"transaction_id"`
	OriginalID      int64            `json:"original_id,omitempty"`
	SourceID        int64            `json:"source_id,omitempty"`
	Before          *CorrectionValue `json:"before"`
	After           *CorrectionValue `json:"after"`
}

type CorrectionReceipt struct {
	NeedsReview bool               `json:"needs_review,omitempty" gorm:"-"`
	ID          int64              `json:"receipt_id"`
	CreatedAt   time.Time          `json:"created_at" gorm:"default:now()"`
	UndoOf      *int64             `json:"undo_of,omitempty"`
	UndoneBy    *int64             `json:"undone_by,omitempty" gorm:"->"`
	Changes     []CorrectionChange `json:"changes" gorm:"serializer:json"`
}

type receiptRow struct {
	CorrectionReceipt `gorm:"embedded"`
	UserID            int64
	OperationHash     []byte
	RequestDigest     []byte
}

func validChanges(changes []CorrectionChange) bool {
	for _, c := range changes {
		if c.Action != "record" && c.Record != nil {
			return false
		}
		switch c.Action {
		case "record":
			if c.Record == nil || !c.Record.valid() {
				return false
			}
			continue
		case "opening", "offset", "withdraw_adjustment", "recover_source":
		default:
			return false
		}
		if c.AccountID <= 0 || c.AssetID <= 0 || c.TransactionID <= 0 || (c.Before == nil && c.After == nil) {
			return false
		}
		for _, v := range []*CorrectionValue{c.Before, c.After} {
			if v == nil {
				continue
			}
			if _, err := time.Parse(time.DateOnly, v.Date); err != nil || v.Amount == nil || !fitsLedgerAmount(*v.Amount) {
				return false
			}
		}
	}
	return len(changes) > 0
}

type CorrectionReceipts struct{ db *gorm.DB }

func NewCorrectionReceipts(db *gorm.DB) *CorrectionReceipts { return &CorrectionReceipts{db: db} }

func (s *CorrectionReceipts) Lookup(ctx context.Context, userID int64, operationID string, receiptID int64) (CorrectionReceipt, error) {
	db := s.db.WithContext(logging.WithPrivateLogs(ctx))
	row, err := findReceipt(db, userID, operationID, receiptID)
	if err != nil {
		return CorrectionReceipt{}, err
	}
	row.checkActiveCorrection(db)
	return row.CorrectionReceipt, nil
}

func findReceipt(db *gorm.DB, userID int64, operationID string, receiptID int64) (receiptRow, error) {
	query := db.Table("correction_receipts AS r").Select("r.*, u.id AS undone_by").
		Joins("LEFT JOIN correction_receipts AS u ON u.user_id = r.user_id AND u.undo_of = r.id").
		Where("r.user_id = ?", userID)
	switch {
	case receiptID > 0 && operationID == "":
		query = query.Where("r.id = ?", receiptID)
	case receiptID == 0 && strings.TrimSpace(operationID) != "":
		hash := sha256.Sum256([]byte(operationID))
		query = query.Where("r.operation_hash = ?", hash[:])
	default:
		return receiptRow{}, ErrReceiptSelector
	}
	var row receiptRow
	if err := query.Take(&row).Error; errors.Is(err, gorm.ErrRecordNotFound) {
		return receiptRow{}, repository.ErrNotFound
	} else if err != nil {
		return receiptRow{}, err
	}
	if !validChanges(row.Changes) {
		return receiptRow{}, errors.New("invalid stored correction")
	}
	return row, nil
}

// Record serializes retries with Plaid sync. The caller computes the digest
// from the exact request and must recheck business evidence inside apply.
// Only database work on tx can roll back together with the receipt.
func (s *CorrectionReceipts) Record(ctx context.Context, userID int64, operationID string, digest [32]byte, undoOf int64, apply func(*gorm.DB) ([]CorrectionChange, error)) (CorrectionReceipt, error) {
	var result CorrectionReceipt
	err := s.db.WithContext(logging.WithPrivateLogs(ctx)).Transaction(func(tx *gorm.DB) error {
		if err := lockPlaidLedger(ctx, tx, userID); err != nil {
			return err
		}
		existing, err := findReceipt(tx, userID, operationID, 0)
		if err == nil {
			if !bytes.Equal(existing.RequestDigest, digest[:]) || !sameTarget(existing.UndoOf, undoOf) {
				return ErrCorrectionConflict
			}
			existing.checkActiveCorrection(tx)
			result = existing.CorrectionReceipt
			return nil
		}
		if !errors.Is(err, repository.ErrNotFound) {
			return err
		}
		if undoOf != 0 {
			original, err := findReceipt(tx, userID, "", undoOf)
			if err != nil {
				return err
			}
			if original.UndoOf != nil || original.UndoneBy != nil {
				return ErrCorrectionConflict
			}
			result.UndoOf = &undoOf
		}
		changes, err := apply(tx)
		if err != nil {
			return err
		}
		if !validChanges(changes) {
			return errors.New("invalid correction changes")
		}
		result.Changes = changes
		hash := sha256.Sum256([]byte(operationID))
		row := receiptRow{CorrectionReceipt: result, UserID: userID, OperationHash: hash[:], RequestDigest: digest[:]}
		if err := tx.Table("correction_receipts").Create(&row).Error; err != nil {
			return err
		}
		result = row.CorrectionReceipt
		return nil
	})
	if err != nil {
		return CorrectionReceipt{}, err
	}
	return result, nil
}

func sameTarget(target *int64, id int64) bool {
	return target == nil && id == 0 || target != nil && *target == id
}
