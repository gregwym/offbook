// Package records changes ledger records through one path: a list of edits is
// applied by the ordinary domain services in one database transaction, the
// database notes every row that moved, and one receipt can undo all of it.
//
// To make another table editable, add it to tables.go and give it the
// record_change trigger in a migration. Preview, retries and undo come with it.
package records

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/logging"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// MaxEdits keeps one request to a size a person can check.
const MaxEdits = 200

// Edit is one create, update or delete of one record.
type Edit struct {
	Table  string          `json:"table" jsonschema:"Table name. Use the records view to see each table's fields."`
	Action string          `json:"action" jsonschema:"create, update or delete."`
	ID     int64           `json:"id,omitempty" jsonschema:"The record to update or delete."`
	Fields json.RawMessage `json:"fields,omitempty"`
}

// Request is a list of edits that succeed or fail together.
type Request struct {
	Edits []Edit
	// OperationID makes a retry return the first result instead of applying
	// the edits again.
	OperationID string
	// Preview reports what would change without keeping it.
	Preview bool
}

// Receipt says exactly what one request changed.
type Receipt struct {
	ID        int64     `json:"receipt_id,omitempty"`
	CreatedAt time.Time `json:"created_at,omitzero"`
	UndoOf    *int64    `json:"undo_of,omitempty"`
	UndoneBy  *int64    `json:"undone_by,omitempty"`
	Preview   bool      `json:"preview,omitempty"`
	// IDs names the record each edit created or changed, in request order.
	IDs     []int64  `json:"ids,omitempty"`
	Changes []Change `json:"changes,omitempty"`
	// OtherMembers counts changed records that belong to someone else, such as
	// their transactions in a merged category.
	OtherMembers int `json:"other_members_changes,omitempty"`
	// LegacyChanges is what a receipt from before ADR 0042 recorded.
	LegacyChanges json.RawMessage `json:"legacy_changes,omitempty"`
}

// Change is one row before and after. An update lists only what changed.
type Change struct {
	Table  string         `json:"table"`
	ID     int64          `json:"id"`
	Before map[string]any `json:"before,omitempty"`
	After  map[string]any `json:"after,omitempty"`
}

var (
	ErrOperationReused = service.NewInputError("this operation_id was already used for a different request")
	ErrReceiptNotFound = service.NewInputError("receipt not found")
	ErrLegacyReceipt   = service.NewInputError("this receipt is from an older version and cannot be undone as one step; change the records it lists instead")
	errPreview         = errors.New("records: preview")
)

type Service struct{ db *gorm.DB }

func New(db *gorm.DB) *Service { return &Service{db: db} }

// receiptRow is the stored receipt. Its changes are in record_changes.
type receiptRow struct {
	ID            int64
	UserID        int64
	OperationHash []byte
	RequestDigest []byte
	UndoOf        *int64
	UndoneBy      *int64 `gorm:"->"`
	LegacyChanges []byte `gorm:"type:jsonb"`
	CreatedAt     time.Time
}

func (receiptRow) TableName() string { return "change_receipts" }

type changeRow struct {
	ID        int64
	TableName string
	RowID     int64
	OwnerID   *int64
	Before    []byte
	After     []byte
}

// Change applies the edits in order and returns their receipt.
func (s *Service) Change(ctx context.Context, userID int64, in Request) (*Receipt, error) {
	if len(in.Edits) == 0 || len(in.Edits) > MaxEdits {
		return nil, service.NewInputError("provide between 1 and %d edits", MaxEdits)
	}
	raw, err := json.Marshal(in.Edits)
	if err != nil {
		return nil, service.NewInputError("fields must be JSON objects")
	}
	return s.run(ctx, userID, receiptRow{RequestDigest: digest(raw)}, in, func(ses *session) error {
		for i, edit := range in.Edits {
			id, err := ses.apply(edit)
			if err != nil {
				return fmt.Errorf("edit %d (%s %s): %w", i+1, edit.Action, edit.Table, err)
			}
			ses.ids = append(ses.ids, id)
		}
		return nil
	})
}

// Undo returns every row the receipt changed to what it was before. A value
// that has changed again since then stops the undo. The undo has a receipt of
// its own, so undoing that one redoes the change.
func (s *Service) Undo(ctx context.Context, userID, receiptID int64, preview bool) (*Receipt, error) {
	row := receiptRow{UndoOf: &receiptID, RequestDigest: digest(fmt.Append(nil, "undo ", receiptID))}
	return s.run(ctx, userID, row, Request{Preview: preview}, func(ses *session) error {
		return ses.reverse(receiptID)
	})
}

// run opens a receipt, applies the work and reports what the database noted.
func (s *Service) run(ctx context.Context, userID int64, row receiptRow, in Request, work func(*session) error) (*Receipt, error) {
	ctx = logging.WithPrivateLogs(ctx)
	var out *Receipt
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
			return err
		}
		previous, err := earlierRun(tx, userID, row, in.OperationID)
		if err != nil {
			return err
		}
		if previous != nil {
			out, err = describe(tx, userID, *previous)
			return err
		}
		row.UserID = userID
		if in.OperationID != "" {
			row.OperationHash = digest([]byte(in.OperationID))
		} else {
			row.OperationHash = make([]byte, 32)
			_, _ = rand.Read(row.OperationHash)
		}
		if err := tx.Omit("UndoneBy").Create(&row).Error; err != nil {
			return err
		}
		// UTC keeps the timestamps inside the noted rows comparable.
		if err := tx.Exec(`SELECT set_config('timezone', 'UTC', TRUE), set_config('offbook.receipt_id', ?, TRUE)`, strconv.FormatInt(row.ID, 10)).Error; err != nil {
			return err
		}
		ses := newSession(ctx, tx, userID, row.ID)
		if err := work(ses); err != nil {
			return err
		}
		if out, err = describe(tx, userID, row); err != nil {
			return err
		}
		out.IDs = ses.ids
		if in.Preview {
			out.ID, out.CreatedAt, out.Preview = 0, time.Time{}, true
			return errPreview
		}
		return nil
	})
	if err != nil && !errors.Is(err, errPreview) {
		return nil, err
	}
	return out, nil
}

// earlierRun finds the receipt a retry should return, or nil.
func earlierRun(tx *gorm.DB, userID int64, row receiptRow, operationID string) (*receiptRow, error) {
	if row.UndoOf != nil {
		target, err := findReceipt(tx, userID, "r.id = ?", *row.UndoOf)
		switch {
		case err != nil:
			return nil, err
		case target.LegacyChanges != nil:
			return nil, ErrLegacyReceipt
		case target.UndoneBy == nil:
			return nil, nil
		}
		return findReceipt(tx, userID, "r.id = ?", *target.UndoneBy)
	}
	if operationID == "" {
		return nil, nil
	}
	found, err := findReceipt(tx, userID, "r.operation_hash = ?", digest([]byte(operationID)))
	switch {
	case errors.Is(err, ErrReceiptNotFound):
		return nil, nil
	case err != nil:
		return nil, err
	case !bytes.Equal(found.RequestDigest, row.RequestDigest):
		return nil, ErrOperationReused
	}
	return found, nil
}

// Receipt reads one receipt by its ID or by the operation ID that made it.
func (s *Service) Receipt(ctx context.Context, userID, id int64, operationID string) (*Receipt, error) {
	db := s.db.WithContext(logging.WithPrivateLogs(ctx))
	condition, arg := "r.id = ?", any(id)
	if operationID != "" {
		condition, arg = "r.operation_hash = ?", digest([]byte(operationID))
	}
	row, err := findReceipt(db, userID, condition, arg)
	if err != nil {
		return nil, err
	}
	return describe(db, userID, *row)
}

// Receipts lists the user's receipts, newest first, without their changes.
func (s *Service) Receipts(ctx context.Context, userID int64, limit, offset int) ([]Receipt, int64, error) {
	db := s.db.WithContext(logging.WithPrivateLogs(ctx))
	var total int64
	if err := db.Model(&receiptRow{}).Where("user_id = ?", userID).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []receiptRow
	if err := receiptQuery(db).Where("r.user_id = ?", userID).Order("r.id DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]Receipt, 0, len(rows))
	for _, r := range rows {
		out = append(out, Receipt{ID: r.ID, CreatedAt: r.CreatedAt, UndoOf: r.UndoOf, UndoneBy: r.UndoneBy, LegacyChanges: r.LegacyChanges})
	}
	return out, total, nil
}

func receiptQuery(db *gorm.DB) *gorm.DB {
	return db.Table("change_receipts AS r").Select("r.*, u.id AS undone_by").
		Joins("LEFT JOIN change_receipts u ON u.user_id = r.user_id AND u.undo_of = r.id")
}

func findReceipt(db *gorm.DB, userID int64, condition string, arg any) (*receiptRow, error) {
	var row receiptRow
	err := receiptQuery(db).Where("r.user_id = ?", userID).Where(condition, arg).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrReceiptNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func changesOf(db *gorm.DB, receiptID int64, order string) ([]changeRow, error) {
	var rows []changeRow
	err := db.Table("record_changes").Where("receipt_id = ?", receiptID).Order(order).Find(&rows).Error
	return rows, err
}

func describe(db *gorm.DB, userID int64, row receiptRow) (*Receipt, error) {
	out := &Receipt{ID: row.ID, CreatedAt: row.CreatedAt, UndoOf: row.UndoOf, UndoneBy: row.UndoneBy, LegacyChanges: row.LegacyChanges}
	rows, err := changesOf(db, row.ID, "id")
	if err != nil {
		return nil, err
	}
	for _, r := range rows {
		// Categories are shared, so everyone may see who changed what in them.
		if r.OwnerID != nil && *r.OwnerID != userID && r.TableName != "categories" {
			out.OtherMembers++
			continue
		}
		change := Change{Table: r.TableName, ID: r.RowID}
		if change.Before, err = readable(r.Before); err != nil {
			return nil, err
		}
		if change.After, err = readable(r.After); err != nil {
			return nil, err
		}
		out.Changes = append(out.Changes, change)
	}
	return out, nil
}

func digest(raw []byte) []byte {
	sum := sha256.Sum256(raw)
	return sum[:]
}
