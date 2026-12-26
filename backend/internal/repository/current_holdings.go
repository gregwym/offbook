package repository

import (
	"context"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// A decision belongs to an active account connection, never to a ticker
// globally. Keep the provider identifier out of the response.
const HoldingLinksSQL = `SELECT h.*, a.user_id,
 COALESCE(h.chosen_asset_id, CASE WHEN NOT h.ambiguous THEN h.source_asset_id END) AS target_id
 FROM plaid_holding_links h
 JOIN accounts a ON a.id=h.account_id AND a.deleted_at IS NULL
 JOIN plaid_items i ON i.id=h.plaid_item_id AND i.user_id=a.user_id AND i.deleted_at IS NULL
 AND a.plaid_item_id=i.plaid_item_id AND a.plaid_account_id IS NOT NULL
 WHERE h.present AND a.is_active AND a.account_type IN ('investment','crypto')`

// ReportedHolding is the total of one asset in an account's current report.
type ReportedHolding struct {
	AssetID  int64
	Quantity decimal.Decimal
	AsOf     time.Time
}

// ReportedHoldings adds up the current reports of each asset, under the asset
// the bank reported like the ledger. An asset with an unknown part is left out.
func ReportedHoldings(ctx context.Context, db *gorm.DB, accountID int64) ([]ReportedHolding, error) {
	if db == nil {
		return nil, nil
	}
	var out []ReportedHolding
	err := db.WithContext(ctx).Raw(`SELECT h.source_asset_id AS asset_id, SUM(h.quantity) AS quantity, MAX(h.as_of) AS as_of
 FROM (`+HoldingLinksSQL+`) h WHERE h.account_id = ? AND NOT h.ambiguous AND h.source_asset_id IS NOT NULL
 GROUP BY h.source_asset_id HAVING bool_and(h.quantity IS NOT NULL) ORDER BY h.source_asset_id`, accountID).Scan(&out).Error
	return out, err
}

// EntryFromReport is an opening or adjustment beside the report it came from.
type EntryFromReport struct {
	AccountID, AssetID int64
	Amount, Observed   decimal.Decimal
	AsOf               time.Time
}

// EntriesFromReports lists the entries that a report put in the ledger of an
// investment account, oldest report first.
func EntriesFromReports(ctx context.Context, db *gorm.DB, accounts AccountSet) ([]EntryFromReport, error) {
	condition, value := accounts.where("t.user_id", "t.account_id")
	var out []EntryFromReport
	err := db.WithContext(ctx).Raw(`SELECT t.account_id, t.asset_id, t.amount, o.observed_quantity AS observed, o.as_of
 FROM transactions t JOIN account_balance_observations o ON o.id = t.caused_by_observation_id AND o.asset_id = t.asset_id
 JOIN accounts a ON a.id = t.account_id AND a.account_type IN ('investment','crypto')
 WHERE `+condition+` AND t.deleted_at IS NULL AND t.kind IN ('opening_balance','adjustment') ORDER BY o.as_of, t.id`, value).Scan(&out).Error
	return out, err
}

// A historical code has units in the ledger but no present report.
// Only its account can assign it. A fresh report takes precedence again.
const ActivityAssetsSQL = `SELECT t.user_id,t.account_id,t.asset_id,MAX(t.updated_at) AS as_of,
 SUM(t.amount) AS ledger,asset.symbol,c.chosen_asset_id
 FROM transactions t
 JOIN accounts a ON a.id=t.account_id AND a.user_id=t.user_id AND a.deleted_at IS NULL AND a.is_active
 JOIN assets asset ON asset.id=t.asset_id AND asset.kind<>'fiat'
 LEFT JOIN activity_asset_choices c ON c.user_id=t.user_id AND c.account_id=t.account_id AND c.asset_id=t.asset_id
 WHERE t.deleted_at IS NULL AND a.account_type IN ('investment','crypto')
 AND NOT EXISTS (SELECT FROM (` + HoldingLinksSQL + `) h WHERE h.account_id=t.account_id AND h.source_asset_id=t.asset_id)
 GROUP BY t.user_id,t.account_id,t.asset_id,asset.symbol,c.chosen_asset_id
 HAVING bool_or(t.kind IN ('flow','trade_leg'))`

// AssetMatchesSQL is where the owner said a code in one account belongs, such as
// a coin's old name. A fresh report of the code itself takes precedence.
const AssetMatchesSQL = `SELECT c.account_id,c.asset_id,c.chosen_asset_id FROM activity_asset_choices c
 WHERE c.chosen_asset_id IS NOT NULL AND NOT EXISTS (
 SELECT 1 FROM (` + HoldingLinksSQL + `) h WHERE h.account_id=c.account_id AND h.source_asset_id=c.asset_id)`

// Replace a mapped position once. A normal single report still follows
// the ledger. A manual move consumes its original position too.
// A known zero must still replace the ledger row before display filters it.
// The cost adds up the parts the quantity counts, and is unknown if one lacks it.
const mappedHoldingsSQL = `sources AS (` + HoldingLinksSQL + `),
 historical AS (` + AssetMatchesSQL + `),
 mapped AS (
   SELECT user_id,account_id,target_id AS asset_id,SUM(quantity) AS quantity,
          CASE WHEN bool_and(paid.cost IS NOT NULL) THEN SUM(paid.cost) END AS cost_basis,
          MAX(as_of) AS updated_at, MIN(id) AS link_id
   FROM sources s CROSS JOIN LATERAL (
     SELECT CASE WHEN bool_and(part->>'cost' IS NOT NULL) THEN SUM((part->>'cost')::numeric) END AS cost
     FROM jsonb_array_elements(s.parts) part WHERE COALESCE(part->>'reason','total')='total'
   ) paid WHERE target_id IS NOT NULL
   GROUP BY user_id,account_id,target_id
   HAVING bool_and(quantity IS NOT NULL) AND
     (count(*)>1 OR bool_or(chosen_asset_id IS NOT NULL OR jsonb_array_length(parts)>1)
      OR EXISTS (SELECT 1 FROM historical x WHERE x.account_id=s.account_id AND x.chosen_asset_id=s.target_id)
      OR EXISTS (SELECT 1 FROM sources moved WHERE moved.account_id=s.account_id
         AND moved.source_asset_id=s.target_id AND moved.chosen_asset_id<>s.target_id))
 ), replaced AS (
   SELECT account_id,asset_id FROM mapped
   UNION SELECT h.account_id,h.asset_id FROM historical h JOIN mapped m ON m.account_id=h.account_id AND m.asset_id=h.chosen_asset_id
   UNION
   SELECT s.account_id,s.source_asset_id FROM sources s
   JOIN mapped m ON m.account_id=s.account_id AND m.asset_id=s.target_id
 )`

const currentPositionsSQL = `(WITH ` + mappedHoldingsSQL + `
 SELECT p.id,p.user_id,p.account_id,p.asset_id,p.quantity,
        p.cost_basis,EXISTS (SELECT FROM sources s WHERE s.account_id=p.account_id AND s.source_asset_id=p.asset_id
          AND s.quantity<>p.quantity) AS units_differ,p.updated_at,p.deleted_at,false AS mapped
 FROM positions p WHERE p.deleted_at IS NULL AND NOT EXISTS (
   SELECT FROM replaced r WHERE r.account_id=p.account_id AND r.asset_id=p.asset_id)
 UNION ALL
 SELECT COALESCE(p.id,-m.link_id),m.user_id,m.account_id,m.asset_id,m.quantity,
        m.cost_basis,false,m.updated_at,NULL::timestamptz,true
 FROM mapped m LEFT JOIN positions p ON p.user_id=m.user_id AND p.account_id=m.account_id
   AND p.asset_id=m.asset_id AND p.deleted_at IS NULL
) p`

const currentUnconfirmedSQL = "(NOT p.mapped AND " + positionBalanceUnconfirmedSQL + ")"

// Closed days always use the original fold, with matched codes counted as the
// asset they belong to. The open day overlays just the mapped positions of the
// same accounts.
func trendPositions(open bool, day string, accounts AccountSet, args *[]any) string {
	if !open {
		return `SELECT b.day,b.user_id,b.account_id,COALESCE(m.chosen_asset_id,b.asset_id) AS asset_id,b.quantity,false AS mapped
 FROM balances b LEFT JOIN (` + AssetMatchesSQL + `) m ON m.account_id=b.account_id AND m.asset_id=b.asset_id`
	}
	condition, value := accounts.where("user_id", "account_id")
	*args = append(*args, day, value)
	return `WITH ` + mappedHoldingsSQL + `
 SELECT b.day,b.user_id,b.account_id,b.asset_id,b.quantity,false AS mapped FROM balances b
 WHERE NOT EXISTS (SELECT FROM replaced r WHERE r.account_id=b.account_id AND r.asset_id=b.asset_id)
 UNION ALL
 SELECT ?::date,user_id,account_id,asset_id,quantity,true FROM mapped WHERE ` + condition
}
