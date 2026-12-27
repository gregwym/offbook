package model

import (
	"time"

	"github.com/shopspring/decimal"
)

// SourceRecord is one version of one thing a bank connection reported, or one
// line of an imported file (ADR 0049). Several can stand behind one entry of
// the ledger: the pending and the posted charge, the same purchase from two
// connections, and the line of a statement.
type SourceRecord struct {
	ID        int64  `json:"id"`
	UserID    int64  `json:"-"`
	AccountID *int64 `json:"-"`
	// Source is plaid, csv, pdf or photo. SourceKey is the ID the bank gives a
	// record, or stands for one line of one file.
	Source          string  `json:"source"`
	SourceKey       string  `json:"source_key"`
	Digest          string  `json:"-"`
	ReferenceDigest *string `json:"-"`
	// Current: this is how the next sync, or the same file again, finds the
	// entry. An older version, a pending ID that was replaced and an import
	// that was undone are kept, but no longer count.
	Current bool `json:"current"`

	PlaidItemID       *int64 `json:"-"`
	ProviderAccountID string `json:"-"`
	Product           string `json:"product,omitempty"`
	Event             string `json:"event,omitempty"`
	FirstRequestID    string `json:"request_id,omitempty"`

	JobID *int64 `json:"job_id,omitempty"`
	Line  int    `json:"line,omitempty"`

	BookedDate string          `json:"booked_date"`
	AssetID    int64           `gorm:"default:null" json:"asset_id,omitempty"`
	Amount     decimal.Decimal `gorm:"default:null" json:"amount,omitzero"`

	Outcome           string `json:"outcome"`
	Reason            string `json:"reason,omitempty"`
	TransactionID     *int64 `json:"transaction_id,omitempty"`
	CashTransactionID *int64 `json:"cash_transaction_id,omitempty"`
	// TotalOf lists the entries when the record is the total of several.
	// TransactionID is one of them.
	TotalOf []int64 `gorm:"type:jsonb;serializer:json" json:"total_of,omitempty"`

	FirstSeenAt  time.Time  `json:"first_seen_at,omitzero"`
	LastSeenAt   time.Time  `json:"last_seen_at,omitzero"`
	ReplaySeenAt *time.Time `json:"-"`
}

func (SourceRecord) TableName() string { return "source_records" }

// Entries lists what the record stands behind, but for the cash side of a
// trade.
func (r SourceRecord) Entries() []int64 {
	if len(r.TotalOf) > 0 {
		return r.TotalOf
	}
	if r.TransactionID != nil {
		return []int64{*r.TransactionID}
	}
	return nil
}

const SourcePlaid = "plaid"

// What became of a source record.
const (
	SourceBooked    = "booked"         // it made the entry, or changed it
	SourceLinked    = "linked"         // the entry came from another record
	SourceReport    = "report"         // a balance, not an entry
	SourceReview    = "pending_review" // nobody knows yet; the reason says why
	SourceRemoved   = "removed"
	SourceCancelled = "cancelled"
	SourceIgnored   = "ignored"
	SourceSkipped   = "skipped"
	SourceFailed    = "failed"
)

// Why a record that could be an entry already in the ledger is not booked.
const (
	SourceOverlap  = "possible_overlap"
	SourceConflict = "conflict"
	SourcePending  = "pending"
)

// SourceTotal is the reason of a linked record whose entry was found by the
// shares of a whole day: the record is part of a total, or is one.
const SourceTotal = "day_total"

// SourceRepeat is the reason of a linked line that tells the event of another
// line of its file. It always has the entry of that line.
const SourceRepeat = "repeated_line"
