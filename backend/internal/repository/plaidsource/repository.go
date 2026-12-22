// Package plaidsource keeps provider evidence out of the ledger and report repositories.
package plaidsource

import (
	"context"
	"errors"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/repository"
)

const piiEntity = "plaid_source_row"

const DuplicateAdded = "duplicate_added"

type Row struct {
	ID                int64      `json:"id"`
	UserID            int64      `json:"-"`
	PlaidItemID       int64      `json:"-"`
	AccountID         *int64     `json:"-"`
	ProviderAccountID string     `json:"-"`
	ProviderID        string     `json:"provider_id"`
	Product           string     `json:"product"`
	Event             string     `json:"event"`
	BookedDate        string     `json:"booked_date"`
	PayloadDigest     string     `json:"-"`
	FirstRequestID    string     `json:"request_id"`
	FirstSeenAt       time.Time  `json:"first_seen_at"`
	LastSeenAt        time.Time  `json:"last_seen_at"`
	ReplaySeenAt      *time.Time `json:"-"`
	Outcome           string     `json:"outcome"`
	Reason            string     `json:"reason,omitempty"`
	TransactionID     *int64     `json:"transaction_id,omitempty"`
	CashTransactionID *int64     `json:"cash_transaction_id,omitempty"`
}

func (Row) TableName() string { return "plaid_source_rows" }

type Detail struct {
	SupplementalDescription *BankDescription `json:"supplemental_description,omitempty"`
	Row
	Payload  string  `json:"payload"`
	Security string  `json:"security,omitempty"`
	Entries  []Entry `json:"entries"`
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
	db  *gorm.DB
	pii repository.PIIRepository
}

func New(db *gorm.DB) *Repository {
	return &Repository{db: db, pii: repository.NewPIIRepository(db)}
}

// Save runs on the same transaction as the ledger and the Plaid cursor.
func (r *Repository) Save(ctx context.Context, row Row, payload, security string) error {
	db := r.db.WithContext(ctx)
	key := []clause.Column{
		{Name: "plaid_item_id"}, {Name: "product"}, {Name: "provider_account_id"},
		{Name: "provider_id"}, {Name: "payload_digest"},
	}
	// Synchronization can see a previously added payload again without
	// applying it. Keep that sighting from reordering accepted revisions.
	if row.Product == "bank" && (row.Reason == "modified" || row.Outcome == "removed") {
		// All pages arrive before the first save. Order corrections and
		// removals by apply time, keeping the original receipt times intact.
		applied := time.Now().UTC()
		row.ReplaySeenAt = &applied
	} else if row.Reason != DuplicateAdded && row.Reason != "cursor_already_advanced" {
		row.ReplaySeenAt = &row.LastSeenAt
	}
	insert := db.Clauses(clause.OnConflict{Columns: key, DoNothing: true}).Create(&row)
	if insert.Error != nil {
		return insert.Error
	}
	if insert.RowsAffected == 0 {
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
		if row.Reason != DuplicateAdded {
			updates["outcome"] = row.Outcome
			updates["reason"] = row.Reason
			// Repeated pending additions are sightings, not revisions. Preserve
			// the correction label and replay time for this exact payload.
			if row.Product != "bank" || row.Outcome != "pending_review" || row.Event != "added" {
				updates["event"] = row.Event
				updates["replay_seen_at"] = row.ReplaySeenAt
			}
		}
		return db.Model(&Row{}).
			Where("user_id = ? AND plaid_item_id = ? AND product = ? AND provider_account_id = ? AND provider_id = ? AND payload_digest = ? AND last_seen_at <= ?",
				row.UserID, row.PlaidItemID, row.Product, row.ProviderAccountID, row.ProviderID, row.PayloadDigest, row.LastSeenAt).
			Updates(updates).Error
	}
	if err := r.pii.Set(ctx, piiEntity, row.ID, "payload", payload); err != nil {
		return err
	}
	if security != "" {
		return r.pii.Set(ctx, piiEntity, row.ID, "security", security)
	}
	return nil
}

// LinkRetry updates the exact failed revision without changing when Plaid sent it.
func (r *Repository) LinkRetry(ctx context.Context, source Row, accountID int64, ledgerID string) error {
	return r.db.WithContext(ctx).Exec(`UPDATE plaid_source_rows AS s
		SET account_id = t.account_id, transaction_id = t.id, outcome = 'booked', reason = 'retried', replay_seen_at = NOW()
		FROM transactions AS t
		WHERE s.user_id = ? AND s.plaid_item_id = ? AND s.product = 'bank'
		  AND s.provider_account_id = ? AND s.provider_id = ? AND s.payload_digest = ? AND s.outcome = 'failed'
		  AND t.user_id = s.user_id AND t.account_id = ? AND t.plaid_transaction_id = ?
		  AND t.source = 'plaid' AND t.deleted_at IS NULL`,
		source.UserID, source.PlaidItemID, source.ProviderAccountID, source.ProviderID, source.PayloadDigest, accountID, ledgerID).Error
}

// IsLatest reports whether the bank sent nothing newer for this record.
func (r *Repository) IsLatest(ctx context.Context, row Row) (bool, error) {
	var latest string
	err := r.db.WithContext(ctx).Model(&Row{}).Select("payload_digest").
		Where("user_id = ? AND plaid_item_id = ? AND product = ? AND provider_account_id = ? AND provider_id = ?",
			row.UserID, row.PlaidItemID, row.Product, row.ProviderAccountID, row.ProviderID).
		Order("COALESCE(replay_seen_at, first_seen_at) DESC, id DESC").Limit(1).Scan(&latest).Error
	return latest != "" && latest == row.PayloadDigest, err
}

type Filter struct {
	ProviderID    string
	TransactionID int64
	From          string
	To            string
	Unbooked      bool
	Limit         int
	Offset        int
}

func (r *Repository) List(ctx context.Context, userID, accountID int64, f Filter) ([]Row, int64, error) {
	q := r.db.WithContext(ctx).Model(&Row{}).Where("user_id = ? AND account_id = ?", userID, accountID)
	if f.ProviderID != "" {
		q = q.Where("provider_id = ?", f.ProviderID)
	}
	if f.TransactionID != 0 {
		q = q.Where("(transaction_id = ? OR cash_transaction_id = ?)", f.TransactionID, f.TransactionID)
	}
	if f.From != "" {
		q = q.Where("booked_date >= ?", f.From)
	}
	if f.To != "" {
		q = q.Where("booked_date <= ?", f.To)
	}
	if f.Unbooked {
		q = q.Where("outcome NOT IN ?", []string{"booked", "removed", "cancelled"})
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	rows := []Row{}
	err := q.Order("booked_date DESC, last_seen_at DESC, id DESC").Limit(f.Limit).Offset(f.Offset).Find(&rows).Error
	return rows, total, err
}

func (r *Repository) Find(ctx context.Context, userID, accountID, id int64) (Detail, error) {
	var row Row
	err := r.db.WithContext(ctx).Where("user_id = ? AND account_id = ? AND id = ?", userID, accountID, id).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Detail{}, repository.ErrNotFound
	}
	if err != nil {
		return Detail{}, err
	}
	fields, err := r.pii.Records(ctx, piiEntity, row.ID)
	if err != nil {
		return Detail{}, err
	}
	detail := Detail{Row: row, Entries: []Entry{}}
	for _, field := range fields {
		switch field.FieldName {
		case "payload":
			detail.Payload = field.Value
		case "security":
			detail.Security = field.Value
		case "original_description":
			detail.SupplementalDescription = &BankDescription{Text: field.Value, ReceivedAt: field.CreatedAt}
		}
	}
	var ids []int64
	for _, id := range []*int64{row.TransactionID, row.CashTransactionID} {
		if id != nil {
			ids = append(ids, *id)
		}
	}
	if len(ids) != 0 {
		err = r.db.WithContext(ctx).Table("transactions AS t").
			Select("t.id, a.symbol, t.amount, t.transaction_date::text AS date, t.kind, t.deleted_at IS NOT NULL AS deleted").
			Joins("JOIN assets a ON a.id = t.asset_id").
			Where("t.user_id = ? AND t.account_id = ? AND t.id IN ?", userID, accountID, ids).
			Order("t.id").Scan(&detail.Entries).Error
	}
	return detail, err
}
