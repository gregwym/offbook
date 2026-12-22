package plaid

import (
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// Two connections to the same account give the same purchase different IDs.
// When a connection takes an account over, the entries it reports that are
// already in the ledger get its IDs, so that later corrections, removals and
// repeats find them. The notes, categories and deletions on them stay.

// historyRow is a record a connection reports, in the ledger's own terms.
type historyRow struct {
	id     string
	date   time.Time
	text   string
	asset  string
	amount decimal.Decimal
}

// historyEntry is an entry another connection imported.
type historyEntry struct {
	ID       int64
	PlaidID  string
	Date     time.Time
	Text     string
	Asset    string
	Amount   decimal.Decimal
	Pending  bool
	Deleted  bool
	assigned bool
}

// The banks behind two connections can date the same purchase differently by
// a few days, for example over a weekend.
const historyDateSlack = 5 * 24 * time.Hour

// linkHistory matches the rows one to one with entries another connection
// imported and returns the IDs that now belong to one. With the full history
// in hand, a pending entry this connection does not report has been settled
// under other terms or dropped, so it leaves the ledger.
func linkHistory(tx *gorm.DB, link accountLink, rows []historyRow, complete bool) (map[string]bool, error) {
	// The other connection never saw what happened after the switch.
	last := link.RelinkedAt.AddDate(0, 0, 1)
	rows = slices.DeleteFunc(slices.Clone(rows), func(r historyRow) bool { return r.id == "" || r.date.After(last) })
	rows, err := unknownRows(tx, link, rows)
	if err != nil {
		return nil, err
	}
	var entries []historyEntry
	err = tx.Raw(`SELECT t.id, t.plaid_transaction_id AS plaid_id, t.transaction_date AS date, COALESCE(t.description, '') AS text,
			a.symbol AS asset, t.amount, t.pending, t.deleted_at IS NOT NULL AS deleted
		FROM transactions t JOIN assets a ON a.id = t.asset_id
		WHERE t.user_id = @user AND t.account_id = @account AND t.source = 'plaid' AND t.created_at <= @since
			AND t.plaid_transaction_id IS NOT NULL AND t.plaid_transaction_id NOT LIKE '%:cash'
			AND (t.deleted_at IS NULL OR t.deleted_by IS DISTINCT FROM 'sync')
			AND NOT EXISTS (SELECT 1 FROM plaid_source_rows s WHERE s.plaid_item_id = @item
				AND s.provider_account_id = @external AND s.provider_id = t.plaid_transaction_id)
		ORDER BY t.transaction_date, t.id`, map[string]any{
		"user": link.UserID, "account": *link.AccountID, "since": *link.RelinkedAt, "item": link.PlaidItemID, "external": link.ExternalID,
	}).Scan(&entries).Error
	if err != nil {
		return nil, err
	}

	matched := make(map[string]bool)
	for id, entry := range matchHistory(rows, entries) {
		if err := renameEntry(tx, link, entry.PlaidID, id); err != nil {
			return nil, err
		}
		matched[id] = true
	}
	if complete {
		for _, entry := range entries {
			if entry.Pending && !entry.Deleted && !entry.assigned {
				if err := deleteSynced(tx, entry.ID); err != nil {
					return nil, err
				}
			}
		}
	}
	return matched, nil
}

// unknownRows leaves out rows whose ID the account already has.
func unknownRows(tx *gorm.DB, link accountLink, rows []historyRow) ([]historyRow, error) {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.id)
	}
	known := make(map[string]bool)
	for batch := range slices.Chunk(ids, 500) {
		var found []string
		if err := tx.Unscoped().Model(&model.Transaction{}).
			Where("user_id = ? AND account_id = ? AND plaid_transaction_id IN ?", link.UserID, *link.AccountID, batch).
			Pluck("plaid_transaction_id", &found).Error; err != nil {
			return nil, err
		}
		for _, id := range found {
			known[id] = true
		}
	}
	return slices.DeleteFunc(rows, func(r historyRow) bool { return known[r.id] }), nil
}

// matchHistory pairs rows with entries of the same amount: first those with
// the same day and text, then the same day, then the nearest day. Two equal
// purchases are interchangeable, so any order between them is right.
func matchHistory(rows []historyRow, entries []historyEntry) map[string]*historyEntry {
	type value struct{ asset, amount string }
	byValue := make(map[value][]*historyEntry)
	for i := range entries {
		key := value{entries[i].Asset, entries[i].Amount.String()}
		byValue[key] = append(byValue[key], &entries[i])
	}
	matched := make(map[string]*historyEntry)
	for _, distance := range []func(historyRow, *historyEntry) (time.Duration, bool){
		func(r historyRow, e *historyEntry) (time.Duration, bool) {
			return 0, r.date.Equal(e.Date) && strings.EqualFold(r.text, e.Text)
		},
		func(r historyRow, e *historyEntry) (time.Duration, bool) { return 0, r.date.Equal(e.Date) },
		func(r historyRow, e *historyEntry) (time.Duration, bool) {
			gap := r.date.Sub(e.Date).Abs()
			return gap, gap <= historyDateSlack
		},
	} {
		for _, row := range rows {
			if matched[row.id] != nil {
				continue
			}
			var best *historyEntry
			var nearest time.Duration
			for _, entry := range byValue[value{row.asset, row.amount.String()}] {
				if gap, ok := distance(row, entry); ok && !entry.assigned && (best == nil || gap < nearest) {
					best, nearest = entry, gap
				}
			}
			if best != nil {
				best.assigned, matched[row.id] = true, best
			}
		}
	}
	return matched
}

// renameEntry gives an entry, and the cash side of a trade, another
// connection's ID.
func renameEntry(tx *gorm.DB, link accountLink, old, id string) error {
	err := tx.Exec(`UPDATE transactions SET
			plaid_transaction_id = @new || substr(plaid_transaction_id, length(@old) + 1),
			external_id = CASE WHEN external_id IN (@old, @old || ':cash', @old || ':sec')
				THEN @new || substr(external_id, length(@old) + 1) ELSE external_id END
		WHERE user_id = @user AND account_id = @account AND plaid_transaction_id IN (@old, @old || ':cash')`,
		map[string]any{"user": link.UserID, "account": *link.AccountID, "old": old, "new": id}).Error
	if err != nil {
		return err
	}
	return tx.Exec(`UPDATE activity_evidence SET source_key = ? WHERE user_id = ? AND account_id = ? AND source = 'plaid' AND source_key = ?`,
		id, link.UserID, *link.AccountID, old).Error
}

func deleteSynced(tx *gorm.DB, id int64) error {
	return tx.Model(&model.Transaction{}).Where("id = ?", id).
		UpdateColumns(map[string]any{"deleted_at": time.Now().UTC(), "deleted_by": model.DeletedBySync}).Error
}
