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
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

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
	ID int64 `json:"receipt_id,omitempty"`
	// Origin is what made the change: assistant for an edit list, or
	// bulk_edit, rules, organize or auto for many entries at once.
	Origin    string    `json:"origin,omitempty"`
	CreatedAt time.Time `json:"created_at,omitzero"`
	UndoOf    *int64    `json:"undo_of,omitempty"`
	UndoneBy  *int64    `json:"undone_by,omitempty"`
	Preview   bool      `json:"preview,omitempty"`
	// IDs names the record each edit created or changed, in request order.
	IDs     []int64  `json:"ids,omitempty"`
	Changes []Change `json:"changes,omitempty"`
	// Kept lists what an undo left alone, because it changed again since or is
	// in use now.
	Kept []Record `json:"kept,omitempty"`
	// OtherMembers counts changed records that belong to someone else, such as
	// their transactions in a merged category.
	OtherMembers int `json:"other_members_changes,omitempty"`
	// LegacyChanges is what a receipt from before ADR 0042 recorded.
	LegacyChanges json.RawMessage `json:"legacy_changes,omitempty"`
}

// Record names one row.
type Record struct {
	Table string `json:"table"`
	ID    int64  `json:"id"`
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

type Service struct {
	db        *gorm.DB
	household service.BookOf
}

// New needs household to find the budgets and goals a member shares.
func New(db *gorm.DB, household service.BookOf) *Service {
	return &Service{db: db, household: household}
}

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
	if len(in.Edits) == 0 {
		return nil, service.NewInputError("provide at least one edit")
	}
	raw, err := json.Marshal(in.Edits)
	if err != nil {
		return nil, service.NewInputError("fields must be JSON objects")
	}
	return s.run(ctx, userID, model.ChangeReceipt{Origin: model.OriginAssistant, RequestDigest: digest(raw)}, in, func(ses *session) error {
		for i, edit := range in.Edits {
			id, err := ses.apply(edit)
			if err != nil {
				return fmt.Errorf("edit %d (%s %s): %w", i+1, edit.Action, edit.Table, err)
			}
			ses.ids = append(ses.ids, id)
		}
		_, err := ses.transactions.Follow(ses.ctx, userID, ses.filed)
		return err
	})
}

// Undo returns every row the receipt changed to what it was before. The edits
// of an assistant are one step, so a value that has changed again since then
// stops the undo. The entries of a bulk edit, the rules or Organize have
// nothing to do with each other: the ones that changed since stay as they are.
// The undo has a receipt of its own, so undoing that one redoes the change.
func (s *Service) Undo(ctx context.Context, userID, receiptID int64, preview bool) (*Receipt, error) {
	row := model.ChangeReceipt{UndoOf: &receiptID, RequestDigest: digest(fmt.Append(nil, "undo ", receiptID))}
	return s.run(ctx, userID, row, Request{Preview: preview}, func(ses *session) error {
		return ses.reverse(receiptID)
	})
}

// run opens a receipt, applies the work and reports what the database noted.
func (s *Service) run(ctx context.Context, userID int64, row model.ChangeReceipt, in Request, work func(*session) error) (*Receipt, error) {
	var out *Receipt
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.LockLedger(ctx, tx, userID); err != nil {
			return err
		}
		previous, err := earlierRun(tx, userID, &row, in.OperationID)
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
		}
		if err := repository.OpenReceipt(ctx, tx, &row); err != nil {
			return err
		}
		ses := newSession(ctx, tx, &row)
		ses.household = s.household
		if err := work(ses); err != nil {
			return err
		}
		// Once, on the ledger that all the edits made together.
		if err := service.SettleSplits(ctx, tx, userID); err != nil {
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
func earlierRun(tx *gorm.DB, userID int64, row *model.ChangeReceipt, operationID string) (*model.ChangeReceipt, error) {
	if row.UndoOf != nil {
		target, err := findReceipt(tx, userID, "r.id = ?", *row.UndoOf)
		switch {
		case err != nil:
			return nil, err
		case target.LegacyChanges != nil:
			return nil, ErrLegacyReceipt
		case target.UndoneBy == nil:
			row.Origin = target.Origin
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
	db := s.db.WithContext(ctx)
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
	db := s.db.WithContext(ctx)
	var total int64
	if err := db.Model(&model.ChangeReceipt{}).Where("user_id = ?", userID).Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []model.ChangeReceipt
	if err := receiptQuery(db).Where("r.user_id = ?", userID).Order("r.id DESC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, err
	}
	out := make([]Receipt, 0, len(rows))
	for _, r := range rows {
		out = append(out, Receipt{ID: r.ID, Origin: r.Origin, CreatedAt: r.CreatedAt, UndoOf: r.UndoOf, UndoneBy: r.UndoneBy, LegacyChanges: r.LegacyChanges})
	}
	return out, total, nil
}

// Run is a receipt that the Rules page offers to undo.
type Run struct {
	ID        int64     `json:"id"`
	Origin    string    `json:"origin"`
	Changed   int       `json:"changed"`
	CreatedAt time.Time `json:"created_at"`
}

// LastRuns returns the last rules or Organize run, the last automatic one and
// the last bulk edit, newest first, leaving out what was undone and what
// changed no entry.
func (s *Service) LastRuns(ctx context.Context, userID int64) ([]Run, error) {
	runs := []Run{}
	err := s.db.WithContext(ctx).Raw(`
		SELECT r.id, r.origin, r.created_at,
		       (SELECT count(DISTINCT c.row_id) FROM record_changes c WHERE c.receipt_id = r.id AND c.table_name = 'transactions') AS changed
		FROM change_receipts r
		WHERE r.id IN (SELECT max(id) FROM change_receipts r
		               WHERE user_id = ? AND origin IN ? AND undo_of IS NULL
		                 AND NOT EXISTS (SELECT 1 FROM change_receipts u WHERE u.undo_of = r.id)
		                 AND EXISTS (SELECT 1 FROM record_changes c WHERE c.receipt_id = r.id AND c.table_name = 'transactions')
		               GROUP BY origin = ?, origin = ?)
		ORDER BY r.id DESC`,
		userID, []string{model.OriginRules, model.OriginOrganize, model.OriginAuto, model.OriginBulkEdit}, model.OriginAuto, model.OriginBulkEdit).Scan(&runs).Error
	return runs, err
}

func receiptQuery(db *gorm.DB) *gorm.DB {
	return db.Table("change_receipts AS r").Select("r.*, u.id AS undone_by").
		Joins("LEFT JOIN change_receipts u ON u.user_id = r.user_id AND u.undo_of = r.id")
}

func findReceipt(db *gorm.DB, userID int64, condition string, arg any) (*model.ChangeReceipt, error) {
	var row model.ChangeReceipt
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

func describe(db *gorm.DB, userID int64, row model.ChangeReceipt) (*Receipt, error) {
	out := &Receipt{ID: row.ID, Origin: row.Origin, CreatedAt: row.CreatedAt, UndoOf: row.UndoOf, UndoneBy: row.UndoneBy, LegacyChanges: row.LegacyChanges}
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
	if row.UndoOf != nil {
		out.Kept, err = keptBy(db, row)
	}
	return out, err
}

// keptBy lists the records of the undone change that the undo did not touch.
// Positions follow from the entries.
func keptBy(db *gorm.DB, undo model.ChangeReceipt) ([]Record, error) {
	var kept []Record
	err := db.Raw(`SELECT table_name AS "table", row_id AS id FROM record_changes c
		WHERE receipt_id = ? AND table_name <> 'positions' AND NOT EXISTS (
			SELECT 1 FROM record_changes u WHERE u.receipt_id = ? AND u.table_name = c.table_name AND u.row_id = c.row_id)
		GROUP BY table_name, row_id ORDER BY table_name, row_id`, *undo.UndoOf, undo.ID).Scan(&kept).Error
	return kept, err
}

func digest(raw []byte) []byte {
	sum := sha256.Sum256(raw)
	return sum[:]
}
