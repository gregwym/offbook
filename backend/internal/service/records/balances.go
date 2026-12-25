package records

import (
	"cmp"
	"encoding/json"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

// Statements decide the opening and the adjustments of a cash account
// (ADR 0051). A change or an undo leaves those to be worked out again.

// balanceKey is one asset in one account.
type balanceKey struct{ UserID, AccountID, AssetID int64 }

func (k balanceKey) compare(o balanceKey) int {
	return cmp.Or(cmp.Compare(k.UserID, o.UserID), cmp.Compare(k.AccountID, o.AccountID), cmp.Compare(k.AssetID, o.AssetID))
}

func (s *session) settle(k balanceKey) error {
	settled, err := service.Settled(s.ctx, s.tx, k.UserID, k.AccountID, k.AssetID)
	if err != nil || !settled {
		return err
	}
	return service.RefreshBalance(s.ctx, s.tx, k.UserID, k.AccountID, k.AssetID)
}

func (s *session) report(id int64) (model.AccountBalanceObservation, error) {
	var o model.AccountBalanceObservation
	return o, one(s.owned("account_balance_observations", id).Limit(1).Find(&o))
}

func restoredFirst(r changeRow) int {
	if r.After == nil {
		switch r.TableName {
		case "account_balance_observations":
			return 0
		case "balance_anchors":
			return 1
		}
	}
	return 2
}

// balancesOf lists the balances that the changed entries and reports count in,
// as they are now.
func (s *session) balancesOf(rows []changeRow) (map[balanceKey]bool, error) {
	out := map[balanceKey]bool{}
	for _, table := range []string{"transactions", "account_balance_observations"} {
		var ids []int64
		for _, r := range rows {
			if r.TableName != table {
				continue
			}
			ids = append(ids, r.RowID)
			if r.After == nil {
				var k struct {
					UserID    int64 `json:"user_id"`
					AccountID int64 `json:"account_id"`
					AssetID   int64 `json:"asset_id"`
				}
				if err := json.Unmarshal(r.Before, &k); err != nil {
					return nil, err
				}
				out[balanceKey(k)] = true
			}
		}
		if len(ids) == 0 {
			continue
		}
		var keys []balanceKey
		if err := s.tx.Table(table).Distinct("user_id", "account_id", "asset_id").Where("id IN ?", ids).Find(&keys).Error; err != nil {
			return nil, err
		}
		for _, k := range keys {
			out[k] = true
		}
	}
	return out, nil
}

// derived reports whether a changed row is an opening or an adjustment that
// statements decide.
func (s *session) derived(r changeRow) (bool, error) {
	if r.TableName != "transactions" {
		return false, nil
	}
	row := struct {
		UserID    int64  `json:"user_id"`
		AccountID int64  `json:"account_id"`
		AssetID   int64  `json:"asset_id"`
		Kind      string `json:"kind"`
		Source    string `json:"source"`
	}{}
	switch {
	case r.After == nil:
		if err := json.Unmarshal(r.Before, &row); err != nil {
			return false, err
		}
	case r.Before == nil:
		if err := json.Unmarshal(r.After, &row); err != nil {
			return false, err
		}
	default:
		found := s.tx.Table("transactions").Where("id = ?", r.RowID).Limit(1).Find(&row)
		if found.Error != nil {
			return false, found.Error
		}
		if found.RowsAffected == 0 {
			// Only settling takes an entry out of the table.
			return true, nil
		}
	}
	if row.Kind != model.KindOpeningBalance && (row.Kind != model.KindAdjustment || row.Source != "system") {
		return false, nil
	}
	return service.Settled(s.ctx, s.tx, row.UserID, row.AccountID, row.AssetID)
}
