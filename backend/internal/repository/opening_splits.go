package repository

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// A company that spins off a part has its old prices restated with a ratio such
// as 1281 for 1000, and the units stay. A split is between small numbers on at
// least one side: 8 for 1, 3 for 2, 1 for 50. The limit is our own choice.
const maxSplitSide = 20

type marketSplit struct {
	Day           time.Time
	After, Before decimal.Decimal
}

// openingSplitPieces finds the openings that hold the units of a stock split.
//
// The sync works an opening out backwards: what the bank reports today, less
// the trades it lists. A bank that does not list a split leaves its units in
// the opening, as if they had been there from the start. The market names the
// day and the ratio of the split, so the units held before it are known, and
// the units it added count from that day. The pieces of an opening always add
// up to it. A split that the account has an entry for is no part of the
// opening. Nothing is split when the trades do not fit the ratio, such as those
// of a bank that restates old trades in new units. days are the openings that
// openingDaysSQL moves; any other counts from its own day. An opening that the
// owner confirmed is left alone.
func openingSplitPieces(ctx context.Context, db *gorm.DB, days []ledgerDayRow, sets []AccountSet) ([]openingPiece, error) {
	users, args := accountSetUsers(sets)
	if users == "FALSE" {
		return nil, nil
	}
	countsFrom := make(map[int64]time.Time, len(days))
	for _, day := range days {
		countsFrom[day.ID] = day.CountsFrom
	}
	var found []struct {
		ID, AccountID, AssetID int64
		Amount                 decimal.Decimal
		TransactionDate        time.Time
		EffectiveOn            time.Time
		UnitsAfter             decimal.Decimal
		UnitsBefore            decimal.Decimal
	}
	err := db.WithContext(ctx).Raw(`
		SELECT o.id, o.account_id, o.asset_id, o.amount, o.transaction_date, market.effective_on, market.units_after, market.units_before
		FROM transactions o
		JOIN accounts a ON a.id = o.account_id AND a.account_type IN ('investment', 'crypto')
		JOIN account_balance_observations report ON report.id = o.caused_by_observation_id AND report.source = 'plaid'
		LEFT JOIN (`+AssetMatchesSQL+`) m ON m.account_id = o.account_id AND m.asset_id = o.asset_id
		JOIN stock_splits market ON market.asset_id = COALESCE(m.chosen_asset_id, o.asset_id)
		  AND market.effective_on < (report.as_of AT TIME ZONE 'UTC')::date
		  AND LEAST(market.units_after, market.units_before) <= ?
		WHERE o.deleted_at IS NULL AND o.kind = ? AND o.source = 'system' AND o.acknowledged_at IS NULL AND `+users+`
		  AND NOT EXISTS (
		    SELECT 1 FROM transactions s
		    JOIN categories c ON c.id = s.category_id
		    LEFT JOIN categories parent ON parent.id = c.parent_id
		    WHERE s.account_id = o.account_id AND s.asset_id = o.asset_id AND s.deleted_at IS NULL AND s.kind = 'flow'
		      AND '`+model.StockSplitsCategorySlug+`' IN (c.slug, parent.slug)
		      AND s.transaction_date BETWEEN market.effective_on - 14 AND market.effective_on + 14)
		ORDER BY o.id, market.effective_on
	`, append([]any{maxSplitSide, model.KindOpeningBalance}, args...)...).Scan(&found).Error
	if err != nil || len(found) == 0 {
		return nil, err
	}

	var holdings AccountAssets
	for _, f := range found {
		holdings.Add(f.AccountID, f.AssetID)
	}
	where, whereArgs := holdings.where("t.account_id", "t.asset_id")
	type move struct {
		AccountID, AssetID int64
		Day                time.Time
		Amount             decimal.Decimal
	}
	var all []move
	if err := db.WithContext(ctx).Raw(`
		SELECT t.account_id, t.asset_id, t.transaction_date AS day, SUM(t.amount) AS amount
		FROM transactions t WHERE t.deleted_at IS NULL AND t.kind <> ? AND `+where+`
		GROUP BY 1, 2, 3 ORDER BY 3`, append([]any{model.KindOpeningBalance}, whereArgs...)...).Scan(&all).Error; err != nil {
		return nil, err
	}
	type holding struct{ account, asset int64 }
	moves := map[holding][]move{}
	for _, m := range all {
		key := holding{m.AccountID, m.AssetID}
		moves[key] = append(moves[key], m)
	}

	var out []openingPiece
	for i := 0; i < len(found); {
		o := found[i]
		rows := moves[holding{o.AccountID, o.AssetID}]
		began, moved := countsFrom[o.ID]
		if !moved {
			began = o.TransactionDate
		}
		if len(rows) > 0 && rows[0].Day.Before(began) {
			began = rows[0].Day
		}
		var splits []marketSplit
		for ; i < len(found) && found[i].ID == o.ID; i++ {
			if found[i].EffectiveOn.After(began) {
				splits = append(splits, marketSplit{found[i].EffectiveOn, found[i].UnitsAfter, found[i].UnitsBefore})
			}
		}
		traded := func(from, until time.Time) decimal.Decimal {
			sum := decimal.Zero
			for _, m := range rows {
				if !m.Day.Before(from) && m.Day.Before(until) {
					sum = sum.Add(m.Amount)
				}
			}
			return sum
		}
		out = append(out, splitOpening(openingPiece{ID: o.ID, Day: began, Amount: o.Amount}, splits, traded)...)
	}
	return out, nil
}

// splitOpening takes the units that the splits added out of an opening, going
// back from the last split. traded adds up the other entries in [from, until).
// It returns nothing when there is nothing to take out.
func splitOpening(opening openingPiece, splits []marketSplit, traded func(from, until time.Time) decimal.Decimal) []openingPiece {
	if len(splits) == 0 {
		return nil
	}
	held := opening.Amount.Add(traded(opening.Day, splits[len(splits)-1].Day))
	rest := opening.Amount
	var added []openingPiece
	for i := len(splits) - 1; i >= 0; i-- {
		split := splits[i]
		if held.IsNegative() {
			return nil
		}
		before := held.Mul(split.Before).DivRound(split.After, 10)
		from := opening.Day
		if i > 0 {
			from = splits[i-1].Day
		}
		units := held.Sub(before)
		held = before.Sub(traded(from, split.Day))
		// The broker pays cash for a fraction of a new unit, so what was held
		// before can seem short by less than one.
		if i == 0 && held.IsNegative() && held.Neg().Mul(split.After).LessThan(split.Before) {
			units, held = units.Add(held), decimal.Zero
		}
		if units.IsZero() { // Nothing was held on that day.
			continue
		}
		rest = rest.Sub(units)
		added = append(added, openingPiece{ID: opening.ID, Day: split.Day, Amount: units, Split: true})
	}
	if held.IsNegative() || len(added) == 0 {
		return nil
	}
	if !rest.IsZero() {
		added = append(added, openingPiece{ID: opening.ID, Day: opening.Day, Amount: rest})
	}
	return added
}
