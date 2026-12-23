package model

import "time"

// Origins say what made a receipt. Edit lists come from the assistant. The
// others change the category, name, tags or visibility of many entries.
const (
	OriginAssistant = "assistant"
	OriginBulkEdit  = "bulk_edit"
	OriginRules     = "rules"
	OriginOrganize  = "organize"
	OriginAuto      = "auto"
)

// ChangeReceipt is one change that can be undone (ADR 0042). What it changed
// is in record_changes.
type ChangeReceipt struct {
	ID            int64
	UserID        int64
	Origin        string
	OperationHash []byte
	RequestDigest []byte
	UndoOf        *int64
	UndoneBy      *int64 `gorm:"->"`
	LegacyChanges []byte `gorm:"type:jsonb"`
	CreatedAt     time.Time
}

func (ChangeReceipt) TableName() string { return "change_receipts" }
