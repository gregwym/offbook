package repository

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// splitEntryNear finds the entries s that stand for the market's split in a
// holding. A broker can record a split days before or after the price changed.
// holding is the alias of a row with an account_id and an asset_id.
func splitEntryNear(holding, day string) string {
	return `SELECT 1 FROM transactions s
		    JOIN categories c ON c.id = s.category_id
		    LEFT JOIN categories parent ON parent.id = c.parent_id
		    WHERE s.account_id = ` + holding + `.account_id AND s.asset_id = ` + holding + `.asset_id AND s.kind = '` + model.KindFlow + `'
		      AND '` + model.StockSplitsCategorySlug + `' IN (c.slug, parent.slug)
		      AND s.transaction_date BETWEEN ` + day + ` - 14 AND ` + day + ` + 14`
}

// UnitsTolerance is how far a report can be from the exact result of a split.
// Brokers report fractions of a unit with three to five digits.
var UnitsTolerance = decimal.New(1, -3)

// MissingSplit is a split that a bank's report proves and that the ledger has
// no entry for. Units is what it added, or took away when negative.
type MissingSplit struct {
	UserID, AccountID, AssetID int64
	ReportID                   int64
	Day                        time.Time
	After, Before              decimal.Decimal
	Units                      decimal.Decimal
}

// MissingSplits finds the splits since a holding was first reported that its
// bank counted and did not list. The market names the day and the ratio, and
// the newest report has to be what the ledger comes to with them. Anything
// else, such as a sale that is not booked yet, gives none. A split from before
// the first report is inside the opening, see openingSplitPieces. A split
// entry that the owner deleted is an answer too. Without userIDs it looks at
// everyone; what a holding gets follows from its own account alone.
func MissingSplits(ctx context.Context, db *gorm.DB, userIDs ...int64) ([]MissingSplit, error) {
	users, args := "TRUE", []any{MaxSplitSide}
	if len(userIDs) > 0 {
		users, args = "a.user_id IN ?", append(args, userIDs)
	}
	var found []struct {
		MissingSplit
		ReportDay time.Time
		Reported  decimal.Decimal
	}
	err := db.WithContext(ctx).Raw(`
		SELECT a.user_id, held.account_id, held.asset_id, report.id AS report_id, report.day AS report_day, report.observed_quantity AS reported,
		       market.effective_on AS day, market.units_after AS after, market.units_before AS before
		FROM positions held
		JOIN accounts a ON a.id = held.account_id AND a.deleted_at IS NULL AND a.account_type IN ('investment', 'crypto')
		  AND a.primary_quote_asset_id <> held.asset_id
		LEFT JOIN (`+AssetMatchesSQL+`) m ON m.account_id = held.account_id AND m.asset_id = held.asset_id
		JOIN stock_splits market ON market.asset_id = COALESCE(m.chosen_asset_id, held.asset_id)
		  AND LEAST(market.units_after, market.units_before) <= ?
		CROSS JOIN LATERAL (
		  SELECT o.id, (o.as_of AT TIME ZONE 'UTC')::date AS day, o.observed_quantity FROM account_balance_observations o
		  WHERE o.account_id = held.account_id AND o.asset_id = held.asset_id AND o.source = 'plaid'
		  ORDER BY o.as_of DESC, o.id DESC LIMIT 1) report
		CROSS JOIN LATERAL (
		  SELECT (o.as_of AT TIME ZONE 'UTC')::date AS day FROM account_balance_observations o
		  WHERE o.account_id = held.account_id AND o.asset_id = held.asset_id AND o.source = 'plaid'
		  ORDER BY o.as_of LIMIT 1) began
		WHERE `+users+` AND held.deleted_at IS NULL AND report.observed_quantity > 0
		  AND market.effective_on BETWEEN began.day AND report.day
		  AND NOT EXISTS (`+splitEntryNear("held", "market.effective_on")+`
		      AND (s.deleted_at IS NULL OR s.deleted_by = '`+model.DeletedByUser+`'))
		ORDER BY held.account_id, held.asset_id, market.effective_on`, args...).Scan(&found).Error
	if err != nil || len(found) == 0 {
		return nil, err
	}
	var holdings AccountAssets
	for _, f := range found {
		holdings.Add(f.AccountID, f.AssetID)
	}
	moves, err := holdingMoves(ctx, db, holdings)
	if err != nil {
		return nil, err
	}
	var out []MissingSplit
	for i := 0; i < len(found); {
		first := i
		var splits []marketSplit
		for ; i < len(found) && found[i].AccountID == found[first].AccountID && found[i].AssetID == found[first].AssetID; i++ {
			splits = append(splits, marketSplit{found[i].Day, found[i].After, found[i].Before})
		}
		f := found[first]
		for n, units := range fitSplits(splits, moves[heldAsset{f.AccountID, f.AssetID}], f.ReportDay, f.Reported) {
			if missing := found[first+n].MissingSplit; !units.IsZero() {
				missing.Units = units
				out = append(out, missing)
			}
		}
	}
	return out, nil
}

// fitSplits says what each split added so that the ledger comes to the report,
// or nothing when no run of them does. A bank can be a day behind the market,
// so the last splits can be left out.
func fitSplits(splits []marketSplit, moves []holdingMove, reportDay time.Time, reported decimal.Decimal) []decimal.Decimal {
	// An opening is what was there before the first entry, whatever its date.
	between := func(from, until time.Time) decimal.Decimal {
		sum := decimal.Zero
		for _, m := range moves {
			if !m.Opening && !m.Day.Before(from) && m.Day.Before(until) {
				sum = sum.Add(m.Amount)
			}
		}
		return sum
	}
	opening, end := decimal.Zero, reportDay.AddDate(0, 0, 1)
	for _, m := range moves {
		if m.Opening {
			opening = opening.Add(m.Amount)
		}
	}
	missing := reported.Sub(opening).Sub(between(time.Time{}, end))
	if missing.IsZero() {
		return nil
	}
	for n := len(splits); n > 0; n-- {
		for _, whole := range []bool{false, true} {
			held, from, floored := opening, time.Time{}, false
			added := make([]decimal.Decimal, n)
			for i, split := range splits[:n] {
				held = held.Add(between(from, split.Day))
				if held.IsNegative() {
					return nil
				}
				after := held.Mul(split.After).DivRound(split.Before, 10)
				// Some brokers keep whole units and pay cash for the rest.
				if whole && !after.IsInteger() {
					after, floored = after.Floor(), true
				}
				added[i] = after.Sub(held)
				held, from = after, split.Day
			}
			off := reported.Sub(held.Add(between(from, end)))
			if off.Abs().GreaterThan(UnitsTolerance) || whole && (!floored || !off.IsZero()) {
				continue
			}
			// The report has the last word, so no difference is left.
			for i := n - 1; i >= 0; i-- {
				if !added[i].IsZero() {
					added[i] = added[i].Add(off)
					return added
				}
			}
		}
	}
	return nil
}

// WithdrawSplits takes back the splits that the app wrote where an entry of
// the bank, a file or the owner now stands for the same one. It returns the
// holdings that changed.
func WithdrawSplits(ctx context.Context, db *gorm.DB, userID int64) ([]AccountAssetPair, error) {
	var out []AccountAssetPair
	err := db.WithContext(ctx).Raw(`
		UPDATE transactions own SET deleted_at = now(), updated_at = now(), deleted_by = ?
		FROM categories oc LEFT JOIN categories op ON op.id = oc.parent_id
		WHERE oc.id = own.category_id AND '`+model.StockSplitsCategorySlug+`' IN (oc.slug, op.slug)
		  AND own.user_id = ? AND own.source = 'system' AND own.kind = ? AND own.deleted_at IS NULL
		  AND EXISTS (`+splitEntryNear("own", "own.transaction_date")+` AND s.deleted_at IS NULL AND s.source <> 'system')
		RETURNING own.account_id, own.asset_id`, model.DeletedBySync, userID, model.KindFlow).Scan(&out).Error
	return out, err
}

type heldAsset struct{ account, asset int64 }

// holdingMove is what the entries of one day add to a holding.
type holdingMove struct {
	AccountID, AssetID int64
	Opening            bool
	Day                time.Time
	Amount             decimal.Decimal
}

// holdingMoves adds up the entries of these holdings by day, oldest first.
func holdingMoves(ctx context.Context, db *gorm.DB, holdings AccountAssets) (map[heldAsset][]holdingMove, error) {
	where, args := holdings.where("t.account_id", "t.asset_id")
	var all []holdingMove
	if err := db.WithContext(ctx).Raw(`
		SELECT t.account_id, t.asset_id, t.kind = ? AS opening, t.transaction_date AS day, SUM(t.amount) AS amount
		FROM transactions t WHERE t.deleted_at IS NULL AND `+where+`
		GROUP BY 1, 2, 3, 4 ORDER BY 4`, append([]any{model.KindOpeningBalance}, args...)...).Scan(&all).Error; err != nil {
		return nil, err
	}
	out := map[heldAsset][]holdingMove{}
	for _, m := range all {
		key := heldAsset{m.AccountID, m.AssetID}
		out[key] = append(out[key], m)
	}
	return out, nil
}
