package plaid

import (
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/merchant"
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

// matchHistory pairs rows with entries of the same amount. The same name on
// the same day comes first. Then the same day is enough, because banks word a
// purchase differently, unless the owner deleted the entry: a purchase under
// another name must not vanish with it. On other days within the slack only
// the same name counts: as many pairs as can, then the nearest. Two equal
// purchases are interchangeable, so any order between them is right.
func matchHistory(rows []historyRow, entries []historyEntry) map[string]*historyEntry {
	type value struct{ asset, amount string }
	name := func(text string) string { return strings.ToLower(merchant.CleanDescription(text)) }
	open := make(map[value][]*historyEntry)
	for i := range entries {
		key := value{entries[i].Asset, entries[i].Amount.String()}
		open[key] = append(open[key], &entries[i])
	}
	matched := make(map[string]*historyEntry)
	pair := func(row historyRow, entry *historyEntry) { entry.assigned, matched[row.id] = true, entry }
	for _, anyName := range []bool{false, true} {
		for _, row := range rows {
			if matched[row.id] != nil {
				continue
			}
			for _, entry := range open[value{row.asset, row.amount.String()}] {
				if !entry.assigned && row.date.Equal(entry.Date) && (name(row.text) == name(entry.Text) || anyName && !entry.Deleted) {
					pair(row, entry)
					break
				}
			}
		}
	}
	type purchase struct {
		value
		name string
	}
	left := make(map[purchase][]historyRow)
	for _, row := range rows {
		if matched[row.id] == nil {
			key := purchase{value{row.asset, row.amount.String()}, name(row.text)}
			left[key] = append(left[key], row)
		}
	}
	for key, rows := range left {
		pairNearby(rows, slices.DeleteFunc(slices.Clone(open[key.value]), func(e *historyEntry) bool {
			return e.assigned || name(e.Text) != key.name
		}), pair)
	}
	return matched
}

// pairNearby makes as many pairs within historyDateSlack as the dates allow,
// and among those choices the one with the smallest total distance. In date
// order the best pairs never cross, so each step only decides whether the next
// row and the next entry belong together or one of them is left out.
func pairNearby(rows []historyRow, entries []*historyEntry, pair func(historyRow, *historyEntry)) {
	slices.SortStableFunc(rows, func(x, y historyRow) int { return x.date.Compare(y.date) })
	slices.SortStableFunc(entries, func(x, y *historyEntry) int { return x.Date.Compare(y.Date) })
	type plan struct {
		pairs int
		gap   time.Duration
	}
	better := func(x, y plan) bool { return x.pairs > y.pairs || (x.pairs == y.pairs && x.gap < y.gap) }
	// best[i][j] is the best plan for rows[i:] and entries[j:].
	best := make([][]plan, len(rows)+1)
	for i := range best {
		best[i] = make([]plan, len(entries)+1)
	}
	together := func(i, j int) (plan, bool) {
		gap := rows[i].date.Sub(entries[j].Date).Abs()
		next := best[i+1][j+1]
		return plan{next.pairs + 1, next.gap + gap}, gap <= historyDateSlack
	}
	for i := len(rows) - 1; i >= 0; i-- {
		for j := len(entries) - 1; j >= 0; j-- {
			best[i][j] = best[i+1][j]
			if better(best[i][j+1], best[i][j]) {
				best[i][j] = best[i][j+1]
			}
			if p, ok := together(i, j); ok && better(p, best[i][j]) {
				best[i][j] = p
			}
		}
	}
	for i, j := 0, 0; i < len(rows) && j < len(entries); {
		switch best[i][j] {
		case best[i+1][j]:
			i++
		case best[i][j+1]:
			j++
		default:
			pair(rows[i], entries[j])
			i, j = i+1, j+1
		}
	}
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
