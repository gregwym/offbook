package records

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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

// reverse replays the receipt backwards. Going one row at a time through the
// states the database already held keeps every constraint satisfied. Deleted
// rows come back first, because the database clears links to a row only after
// it notes that the row is gone.
func (s *session) reverse(receiptID int64) error {
	rows, err := changesOf(s.tx, receiptID, "after IS NOT NULL, CASE WHEN after IS NULL THEN id ELSE -id END")
	if err != nil {
		return err
	}
	if err := s.splitsAsLeft(rows); err != nil {
		return err
	}
	var positions []changeRow
	categories := slices.ContainsFunc(rows, func(r changeRow) bool { return r.TableName == "categories" })
	if categories {
		// The list is shared, so this can reach into everyone's records.
		if ok, err := repository.NewCategoryRepository(s.tx).IsAdmin(s.ctx, s.userID); err != nil {
			return err
		} else if !ok {
			return service.ErrCategoryAdminRequired
		}
	}
	for _, r := range rows {
		// Positions follow from the ledger and are worked out at the end.
		if r.TableName == "positions" {
			positions = append(positions, r)
			continue
		}
		if r.TableName == "budgets" || r.TableName == "savings_goals" {
			// Who may change a shared plan can be different by now. Merging
			// categories also moves the budgets of other households, and the
			// administrator who did that can put them back.
			_, err := s.plan(r.TableName, r.RowID)
			if merged := categories && r.TableName == "budgets"; merged && errors.Is(err, ErrRecordNotFound) {
				err = nil
			}
			if err != nil {
				return err
			}
		}
		if err := s.reverseRow(r); err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && strings.HasPrefix(pg.Code, "23") {
				return service.NewInputError("%s %d cannot be restored next to records added since", r.TableName, r.RowID)
			}
			return err
		}
	}
	for _, r := range positions {
		if err := s.reversePosition(r); err != nil {
			return err
		}
	}
	return nil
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

func (s *session) reverseRow(r changeRow) error {
	table := clause.Table{Name: r.TableName}
	if r.After == nil {
		return s.tx.Exec("INSERT INTO ? SELECT * FROM jsonb_populate_record(NULL::?, ?::jsonb)", table, table, string(r.Before)).Error
	}

	// Later edits win, whether the receipt added the row or changed it.
	var changed []string
	if err := s.tx.Raw(`SELECT e.key FROM jsonb_each(?::jsonb) e
		WHERE e.key <> 'updated_at' AND e.value IS DISTINCT FROM (SELECT to_jsonb(t) FROM ? t WHERE t.id = ?) -> e.key ORDER BY e.key`,
		string(r.After), table, r.RowID).Scan(&changed).Error; err != nil {
		return err
	}
	if len(changed) > 0 {
		// Quotes are shared reference data that a refresh may have replaced.
		if r.TableName == "prices" {
			return nil
		}
		return service.NewInputError("%s %d changed again after this receipt (%s)", r.TableName, r.RowID, strings.Join(changed, ", "))
	}
	if r.Before != nil {
		return s.restore(table, r)
	}
	return s.remove(table, r)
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
			return service.NewInputError("category %d is in use; delete it with a replacement instead", r.RowID)
		}
	case "accounts":
		var entries int64
		if err := s.tx.Model(&model.Transaction{}).Where("account_id = ?", r.RowID).Count(&entries).Error; err != nil {
			return err
		}
		if entries > 0 {
			return service.NewInputError("account %d has entries added since; delete it instead", r.RowID)
		}
	}
	if !slices.Contains(softDeleted, r.TableName) {
		return s.tx.Exec("DELETE FROM ? WHERE id = ?", table, r.RowID).Error
	}
	by := ""
	if r.TableName == "transactions" {
		by = ", deleted_by = 'user'"
	}
	return s.tx.Exec("UPDATE ? SET deleted_at = now(), updated_at = now()"+by+" WHERE id = ?", table, r.RowID).Error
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
		" FROM jsonb_populate_record(NULL::?, ?::jsonb) AS old WHERE t.id = ?", args...).Error
}

// reversePosition folds the quantity from the ledger again and puts back the
// cost basis unless something newer replaced it.
func (s *session) reversePosition(r changeRow) error {
	if err := s.tx.Exec(`UPDATE positions SET cost_basis = (?::jsonb ->> 'cost_basis')::numeric
		WHERE id = ? AND ?::jsonb -> 'cost_basis' IS NOT NULL AND to_jsonb(cost_basis) IS NOT DISTINCT FROM
			NULLIF(?::jsonb -> 'cost_basis', 'null'::jsonb)`,
		string(orEmpty(r.Before)), r.RowID, string(orEmpty(r.After)), string(orEmpty(r.After))).Error; err != nil {
		return err
	}
	var p model.Position
	if err := s.tx.Unscoped().First(&p, r.RowID).Error; err != nil {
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
