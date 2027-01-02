package repository

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// openingDaysSQL is the day each opening of a linked investment account counts
// from.
//
// A bank reports what is held today, and the trades of only some past months. A
// holding with trades opens on the first of them. One without opens on the day
// it was first reported, although it was there all along: dated so, everything
// bought before the connection would look like money made on the day of the
// connection. It therefore counts from the first activity of the connection,
// where the history of its accounts starts. An imported file of the same
// account can start that history earlier. For an account that is not hidden
// only accounts like it say so. A holding that is first reported later without
// any trade did arrive later, and keeps its day, as does an opening the owner
// set. Cash openings with evidence of a bank-paid buy are split by ruleAPieces
// and left out here.
func openingDaysSQL(excluded []int64) string {
	exclude := ""
	if len(excluded) > 0 {
		ids := make([]string, len(excluded))
		for i, id := range excluded {
			ids[i] = fmt.Sprint(id)
		}
		exclude = " AND o.id NOT IN (" + strings.Join(ids, ",") + ")"
	}
	return `SELECT o.id, LEAST(o.transaction_date, CASE WHEN a.is_active THEN history.shown_day ELSE history.day END, imported.day) AS counts_from
 FROM transactions o
 JOIN accounts a ON a.id=o.account_id AND a.account_type IN ('investment','crypto')
 JOIN account_balance_observations report ON report.id=o.caused_by_observation_id AND report.source='plaid'
 JOIN (SELECT account_id, MIN(as_of) AS as_of FROM account_balance_observations WHERE source='plaid' GROUP BY account_id) connected
   ON connected.account_id=o.account_id
 LEFT JOIN (SELECT ` + connectionSQL + ` AS connection, MIN(t.transaction_date) AS day,
   MIN(t.transaction_date) FILTER (WHERE a.is_active) AS shown_day
   FROM transactions t JOIN accounts a ON a.id=t.account_id
   WHERE t.deleted_at IS NULL AND t.source='plaid' AND a.account_type IN ('investment','crypto')
   GROUP BY 1) history ON history.connection=` + connectionSQL + `
 LEFT JOIN (SELECT account_id, MIN(transaction_date) AS day FROM transactions
   WHERE deleted_at IS NULL AND source IN ('csv','pdf','photo') GROUP BY account_id) imported ON imported.account_id=o.account_id
 WHERE o.deleted_at IS NULL AND o.kind='opening_balance' AND o.source='system' AND o.acknowledged_at IS NULL
   AND NOT (report.report_kind='holding' AND report.as_of >= connected.as_of + INTERVAL '1 day')` + exclude
}

// connectionSQL tells the connections of accounts `a` apart. An account that is
// no longer linked stands alone.
const connectionSQL = `COALESCE(a.plaid_item_id, 'account ' || a.id)`

// splitDaysSQL is the day each split entry counts from: the day the split took
// effect in the market. Prices change on that day, and a broker can book the
// units some days before or after it. Two weeks are more than booking takes, and
// far less than the time between two splits of one asset. An entry without a
// market day that near counts from its own.
const splitDaysSQL = `SELECT DISTINCT ON (s.id) s.id, market.effective_on AS counts_from
 FROM transactions s
 JOIN categories c ON c.id=s.category_id
 LEFT JOIN categories parent ON parent.id=c.parent_id
 LEFT JOIN (` + AssetMatchesSQL + `) m ON m.account_id=s.account_id AND m.asset_id=s.asset_id
 JOIN stock_splits market ON market.asset_id=COALESCE(m.chosen_asset_id, s.asset_id)
   AND market.effective_on BETWEEN s.transaction_date - 14 AND s.transaction_date + 14
 WHERE s.deleted_at IS NULL AND s.kind='flow' AND s.transfer_pair_id IS NULL
   AND '` + model.StockSplitsCategorySlug + `' IN (c.slug, parent.slug)
 ORDER BY s.id, ABS(market.effective_on - s.transaction_date), market.effective_on`

// ledgerDaySQL is the day a row `t` counts from in the history of its account,
// with the join from ledgerDays. The row keeps its own date.
// ledgerAmountSQL is the amount that counts on that day: one piece of a split
// opening, or the row's own amount.
const (
	ledgerDaySQL    = `COALESCE(began.counts_from, t.transaction_date)`
	ledgerAmountSQL = `COALESCE(began.amount, t.amount)`
)

type openingPiece struct {
	ID     int64
	Day    time.Time
	Amount decimal.Decimal
	Split  bool // the units that a stock split added
}

// ledgerDays returns the join that puts `began` beside transaction `t`, with
// every opening adjusted by the one rule: openingDaysSQL for dates, and the
// split cash openings of rule A and openingSplitPieces for dates and amounts.
func ledgerDays(ctx context.Context, db *gorm.DB, sets ...AccountSet) (string, error) {
	if cache := ledgerDaysCacheFrom(ctx); cache != nil {
		return cache.join(ctx, db, sets)
	}
	rows, err := computeLedgerDays(ctx, db, sets)
	if err != nil {
		return "", err
	}
	return ledgerDaysJoin(rows), nil
}

// accountSetUsers finds the users an account set names, so rule A matches
// transfers across all of a person's accounts whichever view asks.
func accountSetUsers(sets []AccountSet) (string, []any) {
	var parts []string
	var args []any
	for _, set := range sets {
		switch {
		case set.owner != 0:
			parts = append(parts, "a.user_id = ?")
			args = append(args, set.owner)
		case len(set.ids) != 0:
			parts = append(parts, "a.user_id IN (SELECT user_id FROM accounts WHERE id IN ?)")
			args = append(args, set.ids)
		}
	}
	if len(parts) == 0 {
		return "FALSE", nil
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}

func setIncludesAccount(set AccountSet, accountID, userID int64, active bool) bool {
	switch {
	case set.owner == 0:
		return slices.Contains(set.ids, accountID)
	case set.owner != userID:
		return false
	case set.withHidden:
		return true
	default:
		return active
	}
}

// ruleAPieces finds cash openings of connected investment and crypto accounts
// whose source did not report the deposits that paid buys, and splits their
// opening into pieces that arrive on the days the money did. It returns the
// pieces and the opening ids they replace. Openings without evidence stay with
// openingDaysSQL.
func ruleAPieces(ctx context.Context, db *gorm.DB, sets ...AccountSet) ([]openingPiece, []int64, error) {
	users, userArgs := accountSetUsers(sets)
	if users == "FALSE" {
		return nil, nil, nil
	}
	var candidates []struct {
		ID        int64
		UserID    int64
		AccountID int64
		AssetID   int64
		Amount    string
		BaseDay   time.Time
		Active    bool
	}
	err := db.WithContext(ctx).Raw(`
		SELECT o.id, o.user_id, o.account_id, o.asset_id, o.amount::text AS amount,
		       LEAST(o.transaction_date,
		             CASE WHEN a.is_active THEN history.shown_day ELSE history.day END,
		             imported.day) AS base_day,
		       a.is_active AS active
		FROM transactions o
		JOIN accounts a ON a.id=o.account_id AND a.account_type IN ('investment','crypto')
		JOIN assets cash ON cash.id=o.asset_id AND cash.kind='fiat'
		JOIN account_balance_observations report ON report.id=o.caused_by_observation_id AND report.source='plaid'
		JOIN (SELECT account_id, MIN(as_of) AS as_of FROM account_balance_observations WHERE source='plaid' GROUP BY account_id) connected
		  ON connected.account_id=o.account_id
		LEFT JOIN (SELECT `+connectionSQL+` AS connection, MIN(t.transaction_date) AS day,
		  MIN(t.transaction_date) FILTER (WHERE a.is_active) AS shown_day
		  FROM transactions t JOIN accounts a ON a.id=t.account_id
		  WHERE t.deleted_at IS NULL AND t.source='plaid' AND a.account_type IN ('investment','crypto')
		  GROUP BY 1) history ON history.connection=`+connectionSQL+`
		LEFT JOIN (SELECT account_id, MIN(transaction_date) AS day FROM transactions
		  WHERE deleted_at IS NULL AND source IN ('csv','pdf','photo') GROUP BY account_id) imported ON imported.account_id=o.account_id
		WHERE o.deleted_at IS NULL AND o.kind='opening_balance' AND o.source='system' AND o.acknowledged_at IS NULL
		  AND o.amount > 0
		  AND NOT (report.report_kind='holding' AND report.as_of >= connected.as_of + INTERVAL '1 day')
		  AND `+users+`
		ORDER BY o.id
	`, userArgs...).Scan(&candidates).Error
	if err != nil || len(candidates) == 0 {
		return nil, nil, err
	}
	usedTransfers := map[int64]bool{}
	usedBuys := map[int64]bool{}
	transfersByKey := map[transferKey][]unmatchedTransfer{}
	var pieces []openingPiece
	var excluded []int64
	for _, c := range candidates {
		inScope := false
		for _, set := range sets {
			if setIncludesAccount(set, c.AccountID, c.UserID, c.Active) {
				inScope = true
				break
			}
		}
		if !c.Active && !inScope {
			continue
		}
		openingAmount, err := decimal.NewFromString(c.Amount)
		if err != nil {
			return nil, nil, err
		}
		var rows []struct {
			ID             int64
			AssetID        int64
			Kind           string
			Amount         string
			Day            time.Time
			TransferPairID *int64
		}
		if err := db.WithContext(ctx).Raw(`
			SELECT id, asset_id, kind, amount::text AS amount, transaction_date AS day, transfer_pair_id
			FROM transactions
			WHERE deleted_at IS NULL AND account_id = ?
			ORDER BY transaction_date, id
		`, c.AccountID).Scan(&rows).Error; err != nil {
			return nil, nil, err
		}
		byID := make(map[int64]int, len(rows))
		cash := make([]struct {
			ID     int64
			Amount decimal.Decimal
			Day    time.Time
			Kind   string
		}, 0, len(rows))
		for i, row := range rows {
			byID[row.ID] = i
			if row.AssetID != c.AssetID {
				continue
			}
			amount, err := decimal.NewFromString(row.Amount)
			if err != nil {
				return nil, nil, err
			}
			cash = append(cash, struct {
				ID     int64
				Amount decimal.Decimal
				Day    time.Time
				Kind   string
			}{row.ID, amount, row.Day, row.Kind})
		}
		type buy struct {
			ID   int64
			Cost decimal.Decimal
			Day  time.Time
		}
		before := map[int64]decimal.Decimal{}
		running := decimal.Zero
		for _, row := range cash {
			if row.Kind == model.KindOpeningBalance {
				continue
			}
			before[row.ID] = running
			running = running.Add(row.Amount)
		}
		var buys []buy
		for _, row := range rows {
			if row.AssetID != c.AssetID || row.Kind != model.KindTradeLeg || row.TransferPairID == nil {
				continue
			}
			amount, err := decimal.NewFromString(row.Amount)
			if err != nil {
				return nil, nil, err
			}
			if !amount.IsNegative() {
				continue
			}
			partner, ok := byID[*row.TransferPairID]
			if !ok || rows[partner].Kind != model.KindTradeLeg || rows[partner].AssetID == c.AssetID {
				continue
			}
			partnerAmount, err := decimal.NewFromString(rows[partner].Amount)
			if err != nil {
				return nil, nil, err
			}
			if partnerAmount.IsPositive() && !usedBuys[row.ID] {
				buys = append(buys, buy{row.ID, amount.Neg(), row.Day})
			}
		}
		transferKey := transferKey{userID: c.UserID, assetID: c.AssetID}
		unmatched, ok := transfersByKey[transferKey]
		if !ok {
			var err error
			if unmatched, err = loadUnmatchedTransfers(ctx, db, c.UserID, c.AssetID); err != nil {
				return nil, nil, err
			}
			transfersByKey[transferKey] = unmatched
		}
		var transfers []struct {
			ID     int64
			Amount decimal.Decimal
			Day    time.Time
		}
		for _, row := range unmatched {
			if row.AccountID == c.AccountID || usedTransfers[row.ID] {
				continue
			}
			transfers = append(transfers, struct {
				ID     int64
				Amount decimal.Decimal
				Day    time.Time
			}{row.ID, row.Amount, row.Day})
		}
		type match struct {
			BuyID, TransferID int64
			Amount            decimal.Decimal
			Day               time.Time
		}
		var matched []match
		matchedBuys := map[int64]bool{}
		var matchedArrivals []openingPiece
		for _, b := range buys {
			available := before[b.ID]
			for _, arrival := range matchedArrivals {
				if !arrival.Day.After(b.Day) {
					available = available.Add(arrival.Amount)
				}
			}
			// The opening may only explain a buy that the account's own cash
			// could not pay without it.
			if available.GreaterThanOrEqual(b.Cost) {
				continue
			}
			best := -1
			var bestDiff int
			for i, t := range transfers {
				if usedTransfers[t.ID] || !t.Amount.Equal(b.Cost) {
					continue
				}
				diff := int(t.Day.Sub(b.Day).Hours() / 24)
				if diff < 0 {
					diff = -diff
				}
				if diff > unmatchedTransferWindowDays {
					continue
				}
				if best < 0 || diff < bestDiff {
					best, bestDiff = i, diff
				}
			}
			if best < 0 {
				continue
			}
			t := transfers[best]
			usedTransfers[t.ID] = true
			usedBuys[b.ID] = true
			matchedBuys[b.ID] = true
			matched = append(matched, match{BuyID: b.ID, TransferID: t.ID, Amount: t.Amount, Day: t.Day})
			matchedArrivals = append(matchedArrivals, openingPiece{Day: t.Day, Amount: t.Amount})
		}
		if len(matched) == 0 {
			continue
		}
		sort.SliceStable(matched, func(i, j int) bool {
			if !matched[i].Day.Equal(matched[j].Day) {
				return matched[i].Day.Before(matched[j].Day)
			}
			if matched[i].TransferID != matched[j].TransferID {
				return matched[i].TransferID < matched[j].TransferID
			}
			return matched[i].BuyID < matched[j].BuyID
		})
		var opening []openingPiece
		remaining := openingAmount
		for _, m := range matched {
			if !remaining.IsPositive() {
				break
			}
			amount := m.Amount
			if amount.GreaterThan(remaining) {
				amount = remaining
			}
			opening = append(opening, openingPiece{ID: c.ID, Day: m.Day, Amount: amount})
			remaining = remaining.Sub(amount)
		}
		if remaining.IsPositive() {
			net := map[string]decimal.Decimal{}
			days := map[string]time.Time{}
			for _, row := range cash {
				if row.Kind == model.KindOpeningBalance || matchedBuys[row.ID] {
					continue
				}
				key := row.Day.UTC().Format(time.DateOnly)
				net[key] = net[key].Add(row.Amount)
				days[key] = row.Day.UTC()
			}
			unmatchedBuyDay := map[string]bool{}
			for _, b := range buys {
				if !matchedBuys[b.ID] {
					unmatchedBuyDay[b.Day.UTC().Format(time.DateOnly)] = true
					days[b.Day.UTC().Format(time.DateOnly)] = b.Day.UTC()
				}
			}
			keys := make([]string, 0, len(days))
			for key := range days {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			balance := decimal.Zero
			for _, key := range keys {
				balance = balance.Add(net[key])
				if !unmatchedBuyDay[key] || !balance.IsNegative() || !remaining.IsPositive() {
					continue
				}
				amount := balance.Neg()
				if amount.GreaterThan(remaining) {
					amount = remaining
				}
				opening = append(opening, openingPiece{ID: c.ID, Day: days[key], Amount: amount})
				remaining = remaining.Sub(amount)
				balance = balance.Add(amount)
			}
		}
		if remaining.IsPositive() {
			opening = append(opening, openingPiece{ID: c.ID, Day: c.BaseDay.UTC(), Amount: remaining})
		}
		sort.SliceStable(opening, func(i, j int) bool {
			if !opening[i].Day.Equal(opening[j].Day) {
				return opening[i].Day.Before(opening[j].Day)
			}
			return opening[i].Amount.LessThan(opening[j].Amount)
		})
		if inScope {
			pieces = append(pieces, opening...)
			excluded = append(excluded, c.ID)
		}
	}
	return pieces, excluded, nil
}

type transferKey struct {
	userID, assetID int64
}

type unmatchedTransfer struct {
	ID        int64
	AccountID int64
	Amount    decimal.Decimal // positive
	Day       time.Time
}

// loadUnmatchedTransfers returns the negative transfer rows of a person's
// shown accounts that have no opposite, unpaired row in another shown account
// within unmatchedTransferWindowDays. It reads the candidate rows and their
// possible opposites once instead of checking every candidate against the
// whole ledger in a correlated subquery.
func loadUnmatchedTransfers(ctx context.Context, db *gorm.DB, userID, assetID int64) ([]unmatchedTransfer, error) {
	var negatives []struct {
		ID        int64
		AccountID int64
		Amount    string
		Day       time.Time
	}
	err := db.WithContext(ctx).Raw(`
		SELECT t.id, t.account_id, t.amount::text AS amount, t.transaction_date AS day
		FROM transactions t
		JOIN accounts ta ON ta.id=t.account_id AND ta.user_id=? AND ta.is_active AND ta.deleted_at IS NULL
		  AND ta.account_type <> 'fixed_asset'
		WHERE t.asset_id = ? AND t.deleted_at IS NULL AND t.hidden_at IS NULL
		  AND t.transfer_pair_id IS NULL AND t.amount < 0 AND t.category_id IN (SELECT id FROM categories WHERE txn_in_transfer_category(id))
		ORDER BY t.transaction_date, t.id
	`, userID, assetID).Scan(&negatives).Error
	if err != nil {
		return nil, err
	}
	if len(negatives) == 0 {
		return nil, nil
	}
	var positives []struct {
		AccountID int64
		Amount    string
		Day       time.Time
	}
	err = db.WithContext(ctx).Raw(`
		SELECT account_id, amount::text AS amount, transaction_date AS day
		FROM transactions
		WHERE user_id = ? AND asset_id = ? AND amount > 0
		  AND transfer_pair_id IS NULL AND deleted_at IS NULL AND `+Shown("account_id")+`
		  AND `+fixedAssetAccountExcludes("account_id")+`
	`, userID, assetID).Scan(&positives).Error
	if err != nil {
		return nil, err
	}
	type opposite struct {
		accountID int64
		day       time.Time
	}
	byAmount := map[string][]opposite{}
	for _, row := range positives {
		amount, err := decimal.NewFromString(row.Amount)
		if err != nil {
			return nil, err
		}
		key := amount.String()
		byAmount[key] = append(byAmount[key], opposite{row.AccountID, row.Day})
	}
	out := make([]unmatchedTransfer, 0, len(negatives))
	for _, row := range negatives {
		amount, err := decimal.NewFromString(row.Amount)
		if err != nil {
			return nil, err
		}
		matched := false
		for _, other := range byAmount[amount.Neg().String()] {
			if other.accountID == row.AccountID {
				continue
			}
			diff := int(row.Day.Sub(other.day).Hours() / 24)
			if diff < 0 {
				diff = -diff
			}
			if diff <= unmatchedTransferWindowDays {
				matched = true
				break
			}
		}
		if !matched {
			out = append(out, unmatchedTransfer{ID: row.ID, AccountID: row.AccountID, Amount: amount.Neg(), Day: row.Day})
		}
	}
	return out, nil
}

// Opening is what an account already held of one asset on the first day the
// ledger knows about.
type Opening struct {
	AccountID   int64
	AccountName string
	AssetID     int64
	Kind        string
	Symbol      string
	Quantity    decimal.Decimal
	Day         time.Time
	AccountType string
	FixedAsset  bool
}

// Openings lists the openings whose first day is not after
// `through`, oldest first. The history of an asset can start before the day
// its opening was written on. Only the pieces of a split opening that existed
// on the history's first day are listed; later arrivals are deposits.
func (r *DashboardRepository) Openings(ctx context.Context, accounts AccountSet, through time.Time) ([]Opening, error) {
	join, err := ledgerDays(ctx, r.db, accounts)
	if err != nil {
		return nil, err
	}
	condition, value := accounts.where("t.user_id", "t.account_id")
	fixedCondition, fixedValue := fixedAssetCondition(accounts, "a")
	var rows []Opening
	err = r.db.WithContext(ctx).Raw(`
		SELECT account_id, account_name, asset_id, kind, symbol, account_type, SUM(qty) AS quantity, MIN(row_day) AS day, fixed_asset
		FROM (
			SELECT a.id AS account_id, a.name AS account_name, held.id AS asset_id, held.kind AS kind, held.symbol AS symbol,
			       t.asset_id AS raw_asset, a.account_type AS account_type,
			       `+fixedCondition+` AS fixed_asset,
			       `+ledgerDaySQL+` AS row_day,
			       CASE
			         WHEN a.account_type = 'fixed_asset' THEN
			           CASE WHEN `+ledgerDaySQL+` = MIN(`+ledgerDaySQL+`) OVER (PARTITION BY t.account_id, held.id, t.asset_id) THEN `+ledgerAmountSQL+` ELSE 0 END
			         WHEN t.kind = '`+model.KindOpeningBalance+`' AND began.amount IS NULL THEN t.amount
			         WHEN t.kind = '`+model.KindOpeningBalance+`' AND `+ledgerDaySQL+` = MIN(`+ledgerDaySQL+`) OVER (PARTITION BY t.account_id, held.id, t.asset_id) THEN began.amount
			         ELSE 0 END AS qty
			FROM transactions t `+join+`
			JOIN accounts a ON a.id = t.account_id
			LEFT JOIN (`+AssetMatchesSQL+`) m ON m.account_id = t.account_id AND m.asset_id = t.asset_id
			JOIN assets held ON held.id = COALESCE(m.chosen_asset_id, t.asset_id)
			WHERE t.deleted_at IS NULL AND `+condition+`
		) opening_rows
		GROUP BY account_id, account_name, asset_id, kind, symbol, raw_asset, account_type, fixed_asset
		HAVING SUM(qty) <> 0 AND MIN(row_day) <= ?::date
		ORDER BY day, account_id, symbol, asset_id
	`, fixedValue, value, through.Format(time.DateOnly)).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].Day = rows[i].Day.UTC()
	}
	if len(rows) == 0 {
		return rows, nil
	}
	timeline, err := LoadVestingTimeline(ctx, r.db, accounts)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		row := &rows[i]
		split := timeline.Split(row.Quantity, row.AccountID, row.AssetID,
			timeline.StockPlan[row.AccountID] && row.Kind == model.AssetKindEquity,
			row.Day.AddDate(0, 0, 1).Add(-time.Nanosecond), false)
		row.Quantity = split.CountedQuantity
	}
	return rows, nil
}
