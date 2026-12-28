package repository

import (
	"context"
	"time"

	"github.com/shopspring/decimal"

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
// where the history of its accounts starts. For an account that is not hidden
// only accounts like it say so. A holding that is first reported
// later without any trade did arrive later, and keeps its day, as does an
// opening the owner set.
const openingDaysSQL = `SELECT o.id, LEAST(o.transaction_date, CASE WHEN a.is_active THEN history.shown_day ELSE history.day END) AS counts_from
 FROM transactions o
 JOIN accounts a ON a.id=o.account_id AND a.account_type IN ('investment','crypto')
 JOIN account_balance_observations report ON report.id=o.caused_by_observation_id AND report.source='plaid'
 JOIN (SELECT account_id, MIN(as_of) AS as_of FROM account_balance_observations WHERE source='plaid' GROUP BY account_id) connected
   ON connected.account_id=o.account_id
 JOIN (SELECT ` + connectionSQL + ` AS connection, MIN(t.transaction_date) AS day,
   MIN(t.transaction_date) FILTER (WHERE a.is_active) AS shown_day
   FROM transactions t JOIN accounts a ON a.id=t.account_id
   WHERE t.deleted_at IS NULL AND t.source='plaid' AND a.account_type IN ('investment','crypto')
   GROUP BY 1) history ON history.connection=` + connectionSQL + `
 WHERE o.deleted_at IS NULL AND o.kind='opening_balance' AND o.source='system' AND o.acknowledged_at IS NULL
   AND NOT (report.report_kind='holding' AND report.as_of >= connected.as_of + INTERVAL '1 day')`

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
// with ledgerDaysJoin. The row keeps its own date.
const (
	ledgerDaysJoin = `LEFT JOIN (` + openingDaysSQL + ` UNION ALL (` + splitDaysSQL + `)) began ON began.id = t.id`
	ledgerDaySQL   = `COALESCE(began.counts_from, t.transaction_date)`
)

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
}

// Openings lists the openings whose first day is not after
// `through`, oldest first. The history of an asset can start before the day
// its opening was written on.
func (r *DashboardRepository) Openings(ctx context.Context, accounts AccountSet, through time.Time) ([]Opening, error) {
	condition, value := accounts.where("t.user_id", "t.account_id")
	var rows []Opening
	err := r.db.WithContext(ctx).Raw(`
		SELECT a.id AS account_id, a.name AS account_name, held.id AS asset_id, held.kind, held.symbol,
		       SUM(t.amount) FILTER (WHERE t.kind = 'opening_balance') AS quantity, MIN(`+ledgerDaySQL+`) AS day
		FROM transactions t `+ledgerDaysJoin+`
		JOIN accounts a ON a.id = t.account_id
		LEFT JOIN (`+AssetMatchesSQL+`) m ON m.account_id = t.account_id AND m.asset_id = t.asset_id
		JOIN assets held ON held.id = COALESCE(m.chosen_asset_id, t.asset_id)
		WHERE t.deleted_at IS NULL AND `+condition+`
		GROUP BY a.id, held.id, t.asset_id
		HAVING SUM(t.amount) FILTER (WHERE t.kind = 'opening_balance') <> 0
		   AND MIN(`+ledgerDaySQL+`) <= ?::date
		ORDER BY day, a.id, held.symbol, held.id
	`, value, through.Format(time.DateOnly)).Scan(&rows).Error
	for i := range rows {
		rows[i].Day = rows[i].Day.UTC()
	}
	if len(rows) == 0 {
		return rows, err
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
