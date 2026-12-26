// Package sources keeps what bank connections and files said (ADR 0049) apart
// from the ledger and report repositories.
package sources

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

const DuplicateAdded = "duplicate_added"

// record is a whole table row. Lists read only the model, so they never carry
// the text a bank or a file sent.
type record struct {
	model.SourceRecord    `gorm:"embedded"`
	Payload               string
	Security              string
	Original              string
	OriginalDescription   *string
	OriginalDescriptionAt *time.Time
}

type Detail struct {
	SupplementalDescription *BankDescription `json:"supplemental_description,omitempty"`
	Listed
	Payload  string  `json:"payload"`
	Security string  `json:"security,omitempty"`
	Entries  []Entry `json:"entries"`
}

// Listed is a record with where it came from: the bank, or the name of the
// file, and what it calls the entry.
type Listed struct {
	model.SourceRecord `gorm:"embedded"`
	Origin             string `json:"origin,omitempty"`
	Description        string `json:"description,omitempty"`
}

type Entry struct {
	ID      int64           `json:"id"`
	Symbol  string          `json:"symbol"`
	Amount  decimal.Decimal `json:"amount"`
	Date    string          `json:"date"`
	Kind    string          `json:"kind"`
	Deleted bool            `json:"deleted"`
}

type Repository struct {
	db *gorm.DB
}

func New(db *gorm.DB) *Repository {
	return &Repository{db: db}
}

// Saved is what a record says, next to what became of it.
type Saved struct {
	Payload, Security string
	// Original is the record in Offbook's own terms.
	Original string
}

// Save stores a record on the same transaction as the ledger. The same
// version again updates what became of it.
func (r *Repository) Save(ctx context.Context, row *model.SourceRecord, text Saved) error {
	db := r.db.WithContext(ctx)
	if row.Current {
		if err := release(db, row); err != nil {
			return err
		}
	}
	// Synchronization can see a previously added payload again without
	// applying it. Keep that sighting from reordering accepted revisions.
	if row.Product == "bank" && (row.Reason == "modified" || row.Outcome == model.SourceRemoved) {
		// All pages arrive before the first save. Order corrections and
		// removals by apply time, keeping the original receipt times intact.
		row.ReplaySeenAt = new(time.Now().UTC())
	} else if row.Reason != DuplicateAdded && row.Reason != "cursor_already_advanced" {
		row.ReplaySeenAt = &row.LastSeenAt
	}
	saved := record{SourceRecord: *row, Payload: text.Payload, Security: text.Security, Original: text.Original}
	if row.Source != model.SourcePlaid {
		err := db.Create(&saved).Error
		row.ID = saved.ID
		return err
	}
	insert := db.Clauses(clause.OnConflict{Columns: []clause.Column{
		{Name: "plaid_item_id"}, {Name: "product"}, {Name: "provider_account_id"}, {Name: "source_key"}, {Name: "digest"},
	}, DoNothing: true}).Create(&saved)
	if insert.Error != nil || insert.RowsAffected != 0 {
		row.ID = saved.ID
		return insert.Error
	}
	if row.Reason == "cursor_already_advanced" {
		return nil
	}
	updates := map[string]any{
		"last_seen_at":        row.LastSeenAt,
		"account_id":          gorm.Expr("COALESCE(?, account_id)", row.AccountID),
		"booked_date":         gorm.Expr("COALESCE(NULLIF(?, ''), booked_date)", row.BookedDate),
		"transaction_id":      gorm.Expr("COALESCE(?, transaction_id)", row.TransactionID),
		"cash_transaction_id": gorm.Expr("COALESCE(?, cash_transaction_id)", row.CashTransactionID),
	}
	if row.Current {
		updates["current"] = true
	}
	if row.AssetID != 0 {
		updates["asset_id"], updates["amount"] = row.AssetID, row.Amount
	}
	if text.Original != "" {
		updates["original"], updates["reference_digest"] = text.Original, row.ReferenceDigest
	}
	if row.Reason != DuplicateAdded {
		updates["outcome"] = row.Outcome
		updates["reason"] = row.Reason
		if row.Current {
			total, err := json.Marshal(row.TotalOf)
			if err != nil {
				return err
			}
			updates["total_of"] = gorm.Expr("NULLIF(?::jsonb, 'null')", string(total))
		}
		// Repeated pending additions are sightings, not revisions. Preserve
		// the correction label and replay time for this exact payload.
		if row.Product != "bank" || row.Outcome != model.SourceReview || row.Event != "added" {
			updates["event"] = row.Event
			updates["replay_seen_at"] = row.ReplaySeenAt
		}
	}
	return db.Model(&model.SourceRecord{}).
		Where("user_id = ? AND plaid_item_id = ? AND product = ? AND provider_account_id = ? AND source_key = ? AND digest = ? AND last_seen_at <= ?",
			row.UserID, row.PlaidItemID, row.Product, row.ProviderAccountID, row.SourceKey, row.Digest, row.LastSeenAt).
		Updates(updates).Error
}

// release makes room for a new current record: an ID has one, and so does an
// entry for each kind of source. Records of one connection that add up to an
// entry stand behind it together.
func release(db *gorm.DB, row *model.SourceRecord) error {
	return db.Model(&model.SourceRecord{}).
		Where(`user_id = ? AND account_id = ? AND source = ? AND current AND (source_key = ? OR (source = 'plaid' AND transaction_id = ?
			AND NOT (? AND reason = ? AND plaid_item_id = ?)))`,
			row.UserID, row.AccountID, row.Source, row.SourceKey, row.TransactionID,
			row.Reason == model.SourceTotal, model.SourceTotal, row.PlaidItemID).
		Update("current", false).Error
}

// Retried settles the exact failed version without changing when Plaid sent
// it.
func (r *Repository) Retried(ctx context.Context, row *model.SourceRecord, text Saved) error {
	db := r.db.WithContext(ctx)
	if err := release(db, row); err != nil {
		return err
	}
	if row.Outcome == model.SourceBooked {
		row.Reason = "retried"
	}
	res := db.Model(&model.SourceRecord{}).
		Where("user_id = ? AND plaid_item_id = ? AND product = 'bank' AND provider_account_id = ? AND source_key = ? AND digest = ?",
			row.UserID, row.PlaidItemID, row.ProviderAccountID, row.SourceKey, row.Digest).
		Updates(map[string]any{
			"account_id": row.AccountID, "transaction_id": row.TransactionID, "current": row.Current,
			"asset_id": row.AssetID, "amount": row.Amount, "original": text.Original, "reference_digest": row.ReferenceDigest,
			"outcome": row.Outcome, "reason": row.Reason, "replay_seen_at": gorm.Expr("NOW()"),
		})
	if res.Error != nil || res.RowsAffected != 0 {
		return res.Error
	}
	// Failures from before originals were kept.
	now := time.Now().UTC()
	row.Digest, row.Event, row.FirstSeenAt, row.LastSeenAt = "no_original", "added", now, now
	return r.Save(ctx, row, text)
}

// Booked is an entry a bank ID stands for, with the cash side of a trade.
type Booked struct {
	Record model.SourceRecord
	Entry  model.Transaction
	Cash   *model.Transaction
}

// Key is a bank ID in an account of the owner.
type Key struct {
	AccountID int64
	ID        string
}

// Entries finds what bank IDs stand for now, deleted entries included. IDs
// that were only matched to an entry of a file, or still wait for a decision,
// are not in the result. A trade the bank cancelled before Offbook saw it has
// no entry.
func (r *Repository) Entries(ctx context.Context, userID int64, accountIDs []int64, ids []string) (map[Key]Booked, error) {
	out := map[Key]Booked{}
	ids = slices.Clone(ids)
	slices.Sort(ids)
	for chunk := range slices.Chunk(slices.Compact(ids), 500) {
		var rows []model.SourceRecord
		if err := r.db.WithContext(ctx).
			Select("id", "account_id", "plaid_item_id", "source_key", "outcome", "transaction_id", "cash_transaction_id").
			Where("user_id = ? AND account_id IN ? AND source = 'plaid' AND source_key IN ? AND current AND outcome NOT IN ('linked', 'pending_review')", userID, accountIDs, chunk).
			Find(&rows).Error; err != nil {
			return nil, err
		}
		var entries []int64
		for _, row := range rows {
			for _, id := range []*int64{row.TransactionID, row.CashTransactionID} {
				if id != nil {
					entries = append(entries, *id)
				}
			}
		}
		var found []model.Transaction
		if len(entries) != 0 {
			if err := r.db.WithContext(ctx).Unscoped().Where("user_id = ? AND id IN ?", userID, entries).Find(&found).Error; err != nil {
				return nil, err
			}
		}
		byID := make(map[int64]*model.Transaction, len(found))
		for i := range found {
			byID[found[i].ID] = &found[i]
		}
		for _, row := range rows {
			b := Booked{Record: row}
			if row.TransactionID != nil && byID[*row.TransactionID] != nil {
				b.Entry = *byID[*row.TransactionID]
			}
			if row.CashTransactionID != nil {
				b.Cash = byID[*row.CashTransactionID]
			}
			if b.Entry.ID != 0 || row.Outcome == model.SourceCancelled {
				out[Key{*row.AccountID, row.SourceKey}] = b
			}
		}
	}
	return out, nil
}

// Last finds the entry a bank ID stood for before another one replaced it.
func (r *Repository) Last(ctx context.Context, userID int64, accountIDs []int64, id string) (*model.Transaction, error) {
	var entry model.Transaction
	res := r.db.WithContext(ctx).Unscoped().Select("transactions.*").
		Joins("JOIN source_records s ON s.transaction_id = transactions.id").
		Where("s.user_id = ? AND s.account_id IN ? AND s.source = 'plaid' AND s.source_key = ? AND s.outcome = 'booked'", userID, accountIDs, id).
		Order("s.current DESC, s.id DESC").Limit(1).Find(&entry)
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, res.Error
	}
	return &entry, nil
}

// IsLatest reports whether the bank sent nothing newer for this record.
func (r *Repository) IsLatest(ctx context.Context, row model.SourceRecord) (bool, error) {
	var latest string
	err := r.db.WithContext(ctx).Model(&model.SourceRecord{}).Select("digest").
		Where("user_id = ? AND plaid_item_id = ? AND product = ? AND provider_account_id = ? AND source_key = ?",
			row.UserID, row.PlaidItemID, row.Product, row.ProviderAccountID, row.SourceKey).
		Order("COALESCE(replay_seen_at, first_seen_at) DESC, id DESC").Limit(1).Scan(&latest).Error
	return latest != "" && latest == row.Digest, err
}

type Filter struct {
	SourceKey     string
	TransactionID int64
	From          string
	To            string
	Unbooked      bool
	Limit         int
	Offset        int
}

// listed adds the origin and the description to each record. The payload stays
// in the database. An entry that the owner moved to another account brings its
// records along.
func (r *Repository) listed(ctx context.Context, userID, accountID int64) *gorm.DB {
	return r.db.WithContext(ctx).Table("source_records AS s").
		Joins("LEFT JOIN ingestion_jobs j ON j.id = s.job_id").
		Joins("LEFT JOIN plaid_items i ON i.id = s.plaid_item_id").
		Where(`s.user_id = ? AND (s.account_id = ? OR EXISTS (SELECT 1 FROM transactions t
			WHERE t.id IN (s.transaction_id, s.cash_transaction_id) AND t.account_id = ?))`, userID, accountID, accountID)
}

const listedColumns = `s.*, COALESCE(j.file_name, i.institution_name, '') AS origin,
	COALESCE(NULLIF(s.original, '')::jsonb ->> 'description', NULLIF(s.payload, '')::jsonb ->> 'name', '') AS description`

func (r *Repository) List(ctx context.Context, userID, accountID int64, f Filter) ([]Listed, int64, error) {
	q := r.listed(ctx, userID, accountID)
	if f.SourceKey != "" {
		q = q.Where("s.source_key = ?", f.SourceKey)
	}
	if f.TransactionID != 0 {
		q = q.Where("(s.transaction_id = ? OR s.cash_transaction_id = ? OR s.total_of @> to_jsonb(?::bigint))", f.TransactionID, f.TransactionID, f.TransactionID)
	}
	if f.From != "" {
		q = q.Where("s.booked_date >= ?", f.From)
	}
	if f.To != "" {
		q = q.Where("s.booked_date <= ?", f.To)
	}
	if f.Unbooked {
		q = q.Where("s.outcome NOT IN ?", []string{model.SourceBooked, model.SourceLinked, model.SourceReport, model.SourceRemoved, model.SourceCancelled})
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := []Listed{}
	err := q.Select(listedColumns).Order("s.booked_date DESC, s.last_seen_at DESC, s.id DESC").Limit(f.Limit).Offset(f.Offset).Scan(&rows).Error
	return rows, total, err
}

func (r *Repository) Find(ctx context.Context, userID, accountID, id int64) (Detail, error) {
	var row struct {
		Listed                `gorm:"embedded"`
		Payload               string
		Security              string
		Original              string
		OriginalDescription   *string
		OriginalDescriptionAt *time.Time
	}
	res := r.listed(ctx, userID, accountID).Select(listedColumns).Where("s.id = ?", id).Limit(1).Scan(&row)
	if res.Error != nil {
		return Detail{}, res.Error
	}
	if res.RowsAffected == 0 {
		return Detail{}, repository.ErrNotFound
	}
	detail := Detail{Listed: row.Listed, Payload: cmp.Or(row.Payload, row.Original), Security: row.Security, Entries: []Entry{}}
	if row.OriginalDescription != nil && row.OriginalDescriptionAt != nil {
		detail.SupplementalDescription = &BankDescription{Text: *row.OriginalDescription, ReceivedAt: *row.OriginalDescriptionAt}
	}
	ids := row.Entries()
	if row.CashTransactionID != nil {
		ids = append(ids, *row.CashTransactionID)
	}
	if len(ids) == 0 {
		return detail, nil
	}
	return detail, r.db.WithContext(ctx).Table("transactions AS t").
		Select("t.id, a.symbol, t.amount, t.transaction_date::text AS date, t.kind, t.deleted_at IS NOT NULL AS deleted").
		Joins("JOIN assets a ON a.id = t.asset_id").
		Where("t.user_id = ? AND t.id IN ?", userID, ids).
		Order("t.id").Scan(&detail.Entries).Error
}
