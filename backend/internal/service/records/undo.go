package records

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// softDeleted tables keep removed rows, so undoing a create hides the row and
// links to it stay valid.
var softDeleted = []string{"accounts", "transactions", "categories", "categorization_rules", "budgets", "savings_goals"}

// appendOnly tables have no updated_at column.
var appendOnly = []string{"transaction_splits", "account_balance_observations", "savings_goal_contributions", "prices"}

// changedSince is why a row cannot go back to what it was: something newer
// replaced it or depends on it.
type changedSince struct{ error }

func (e changedSince) Unwrap() error { return e.error }

func since(format string, args ...any) error {
	return changedSince{service.NewInputError(format, args...)}
}

// reverse replays the receipt backwards. Going one row at a time through the
// states the database already held keeps every constraint satisfied. Deleted
// rows come back first, because the database clears links to a row only after
// it notes that the row is gone. A row that changed since stops an assistant's
// edit list. In a change to many entries it only stays as it is.
func (s *session) reverse(receiptID int64) error {
	rows, err := changesOf(s.tx, receiptID, "after IS NOT NULL, CASE WHEN after IS NULL THEN id ELSE -id END")
	if err != nil {
		return err
	}
	if err := s.splitsAsLeft(rows); err != nil {
		return err
	}
	var positions []changeRow
	if slices.ContainsFunc(rows, func(r changeRow) bool { return r.TableName == "categories" }) {
		// The list is shared, so this can reach into everyone's records.
		if ok, err := repository.NewCategoryRepository(s.tx).IsAdmin(s.ctx, s.userID); err != nil {
			return err
		} else if !ok {
			return service.ErrCategoryAdminRequired
		}
	}
	touched, err := s.balancesOf(rows)
	if err != nil {
		return err
	}
	// Statements come back before the entries that follow from them.
	slices.SortStableFunc(rows, func(a, b changeRow) int { return cmp.Compare(restoredFirst(a), restoredFirst(b)) })
	for _, r := range rows {
		// Positions follow from the ledger and are worked out at the end.
		if r.TableName == "positions" {
			positions = append(positions, r)
			continue
		}
		if derived, err := s.derived(r); err != nil {
			return err
		} else if derived {
			continue
		}
		if r.TableName == "budgets" || r.TableName == "savings_goals" {
			// Who may change a shared plan can be different by now.
			if _, err := s.plan(r.TableName, r.RowID); err != nil {
				return fmt.Errorf("%s %d: %w", r.TableName, r.RowID, err)
			}
		}
		if err := s.reverseRow(r); err != nil {
			if errors.As(err, new(changedSince)) && s.origin != model.OriginAssistant {
				continue
			}
			var pg *pgconn.PgError
			if errors.As(err, &pg) && strings.HasPrefix(pg.Code, "23") {
				return service.NewInputError("%s %d cannot be restored next to records added since", r.TableName, r.RowID)
			}
			return err
		}
	}
	after, err := s.balancesOf(rows)
	if err != nil {
		return err
	}
	for key := range maps.Keys(after) {
		touched[key] = true
	}
	for _, key := range slices.SortedFunc(maps.Keys(touched), balanceKey.compare) {
		if err := s.settle(key); err != nil {
			return err
		}
	}
	for _, r := range positions {
		if err := s.reversePosition(r); err != nil {
			return err
		}
	}
	return service.SettleSplits(s.ctx, s.tx, s.userID)
}

// splitsAsLeft checks that the splits the receipt replaced or removed were not
// replaced again. The lines of an entry are one decision, and the old ones
// next to newer ones would count its amount twice.
func (s *session) splitsAsLeft(rows []changeRow) error {
	var removed, known []int64
	for _, r := range rows {
		if r.TableName != "transaction_splits" {
			continue
		}
		known = append(known, r.RowID)
		if r.After == nil {
			removed = append(removed, r.ID)
		}
	}
	if len(removed) == 0 {
		return nil
	}
	var entries []int64
	if err := s.tx.Raw(`SELECT DISTINCT transaction_id FROM transaction_splits WHERE id NOT IN ?
		AND transaction_id IN (SELECT (before ->> 'transaction_id')::bigint FROM record_changes WHERE id IN ?) ORDER BY 1`,
		known, removed).Scan(&entries).Error; err != nil {
		return err
	}
	if len(entries) > 0 {
		return service.NewInputError("transactions %d was split again after this receipt", entries[0])
	}
	return nil
}

// rowColumn is the primary key column a table's rows are noted under.
func rowColumn(table string) string {
	if table == "user_settings" {
		return "user_id"
	}
	return "id"
}

func (s *session) reverseRow(r changeRow) error {
	table := clause.Table{Name: r.TableName}
	key := rowColumn(r.TableName)
	if err := s.liveCategory(&r); err != nil {
		return err
	}
	if r.After == nil {
		return s.tx.Exec("INSERT INTO ? SELECT * FROM jsonb_populate_record(NULL::?, ?::jsonb)", table, table, string(r.Before)).Error
	}

	// Later edits win, whether the receipt added the row or changed it. The
	// lock keeps one from being saved between the comparison and the undo.
	var changed []string
	if err := s.tx.Raw(`WITH stored AS (SELECT to_jsonb(t) AS row FROM ? t WHERE t.`+key+` = ? FOR UPDATE)
		SELECT e.key FROM jsonb_each(?::jsonb) e
		WHERE e.key <> 'updated_at' AND e.value IS DISTINCT FROM (SELECT row FROM stored) -> e.key ORDER BY e.key`,
		table, r.RowID, string(r.After)).Scan(&changed).Error; err != nil {
		return err
	}
	if len(changed) > 0 {
		// Quotes are shared reference data that a refresh may have replaced.
		if r.TableName == "prices" {
			return nil
		}
		return since("%s %d changed again after this receipt (%s)", r.TableName, r.RowID, strings.Join(changed, ", "))
	}
	if r.Before != nil {
		return s.restore(table, r)
	}
	return s.remove(table, r)
}

// liveCategory points a row at what replaced its old category, when that was
// deleted since.
func (s *session) liveCategory(r *changeRow) error {
	if r.Before == nil {
		return nil
	}
	return s.tx.Raw(`WITH RECURSIVE went AS (
			SELECT id, deleted_at, replaced_by FROM categories WHERE id = (?::jsonb ->> 'category_id')::bigint
			UNION SELECT c.id, c.deleted_at, c.replaced_by FROM categories c JOIN went w ON w.deleted_at IS NOT NULL AND c.id = w.replaced_by)
		SELECT CASE WHEN EXISTS (SELECT 1 FROM went) THEN
			jsonb_set(?::jsonb, '{category_id}', coalesce((SELECT to_jsonb(id) FROM went WHERE deleted_at IS NULL), 'null'))
			ELSE ?::jsonb END`, string(r.Before), string(r.Before), string(r.Before)).Row().Scan(&r.Before)
}

// remove takes away a row the receipt added, unless later records need it.
func (s *session) remove(table clause.Table, r changeRow) error {
	switch r.TableName {
	case "categories":
		usage, err := repository.NewCategoryRepository(s.tx).GlobalUsage(s.ctx, r.RowID)
		if err != nil {
			return err
		}
		if usage != (repository.CategoryUsage{}) {
			return since("category %d is in use; delete it with a replacement instead", r.RowID)
		}
	case "accounts":
		var entries int64
		if err := s.tx.Model(&model.Transaction{}).Where("account_id = ?", r.RowID).Count(&entries).Error; err != nil {
			return err
		}
		if entries > 0 {
			return since("account %d has entries added since; delete it instead", r.RowID)
		}
	}
	if !slices.Contains(softDeleted, r.TableName) {
		return s.tx.Exec("DELETE FROM ? WHERE "+rowColumn(r.TableName)+" = ?", table, r.RowID).Error
	}
	by := ""
	if r.TableName == "transactions" {
		// A split that the app added along with the entry was not the owner's.
		by = ", deleted_by = CASE WHEN source = 'system' AND kind = 'flow' THEN 'sync' ELSE 'user' END"
	}
	return s.tx.Exec("UPDATE ? SET deleted_at = now(), updated_at = now()"+by+" WHERE "+rowColumn(r.TableName)+" = ?", table, r.RowID).Error
}

// restore puts back the columns an update changed.
func (s *session) restore(table clause.Table, r changeRow) error {
	var before map[string]json.RawMessage
	if err := json.Unmarshal(r.Before, &before); err != nil {
		return err
	}
	sets := make([]string, 0, len(before)+1)
	args := []any{table}
	for column := range before {
		sets = append(sets, "? = old.?")
		args = append(args, clause.Column{Name: column}, clause.Column{Name: column})
	}
	if !slices.Contains(appendOnly, r.TableName) {
		sets = append(sets, "updated_at = now()")
	}
	args = append(args, table, string(r.Before), r.RowID)
	return s.tx.Exec("UPDATE ? AS t SET "+strings.Join(sets, ", ")+
		" FROM jsonb_populate_record(NULL::?, ?::jsonb) AS old WHERE t."+rowColumn(r.TableName)+" = ?", args...).Error
}

// reversePosition folds the quantity from the ledger again and puts back the
// cost basis. The trades that are left decide what it is, because later ones
// can have changed it too. A cost they cannot tell, such as the bank's, stays as
// it was put back when the units are the same again.
func (s *session) reversePosition(r changeRow) error {
	if err := s.tx.Exec(`UPDATE positions SET cost_basis = (?::jsonb ->> 'cost_basis')::numeric,
			quantity = COALESCE((?::jsonb ->> 'quantity')::numeric, quantity)
		WHERE id = ? AND ?::jsonb -> 'cost_basis' IS NOT NULL AND to_jsonb(cost_basis) IS NOT DISTINCT FROM
			NULLIF(?::jsonb -> 'cost_basis', 'null'::jsonb)`,
		string(orEmpty(r.Before)), string(orEmpty(r.Before)), r.RowID, string(orEmpty(r.After)), string(orEmpty(r.After))).Error; err != nil {
		return err
	}
	var p model.Position
	if err := s.tx.Unscoped().First(&p, r.RowID).Error; err != nil {
		return err
	}
	var after map[string]json.RawMessage
	if err := json.Unmarshal(orEmpty(r.After), &after); err != nil {
		return err
	}
	if _, costed := after["cost_basis"]; costed {
		_, err := service.RefreshTraded(s.ctx, s.tx, p.UserID, p.AccountID, p.AssetID)
		return err
	}
	quantity, err := repository.NewTransactionRepository(s.tx).FoldQuantity(s.ctx, p.UserID, p.AccountID, p.AssetID)
	if err != nil {
		return err
	}
	return repository.NewPositionRepository(s.tx).Upsert(s.ctx, &model.Position{
		UserID: p.UserID, AccountID: p.AccountID, AssetID: p.AssetID, Quantity: quantity,
	})
}

func orEmpty(raw []byte) []byte {
	if raw == nil {
		return []byte("{}")
	}
	return raw
}

// readable turns a stored row into plain values. Decimals become exact strings
// without trailing zeros; whole-number columns stay numbers.
func readable(raw []byte) (map[string]any, error) {
	if raw == nil {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var row map[string]any
	if err := decoder.Decode(&row); err != nil {
		return nil, fmt.Errorf("records: read stored row: %w", err)
	}
	for key, value := range row {
		number, ok := value.(json.Number)
		if !ok || !strings.Contains(number.String(), ".") {
			continue
		}
		exact, err := decimal.NewFromString(number.String())
		if err != nil {
			return nil, err
		}
		row[key] = exact.String()
	}
	return row, nil
}
