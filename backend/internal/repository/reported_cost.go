package repository

import (
	"context"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// ReportedCost is what the bank last reported as the cost of every unit the
// ledger holds, or nil when no current report covers exactly that quantity in
// the owner's currency. It reads the saved reports (plaid_holding_links), so a
// ledger recompute can never mistake its own earlier guess for the bank's.
func ReportedCost(ctx context.Context, db *gorm.DB, accountID, assetID int64, ledgerQty decimal.Decimal) (*decimal.Decimal, error) {
	var row struct {
		Parts  int64
		Qty    string
		Cost   *string
		HasQty bool
	}
	err := db.WithContext(ctx).Raw(`
		WITH parts AS (
			SELECT COALESCE(h.chosen_asset_id, CASE WHEN NOT h.ambiguous THEN h.source_asset_id END) AS asset_id,
			       part
			FROM plaid_holding_links h
			JOIN accounts a ON a.id = h.account_id AND a.deleted_at IS NULL
			JOIN plaid_items i ON i.id = h.plaid_item_id AND i.user_id = a.user_id AND i.deleted_at IS NULL
			CROSS JOIN LATERAL jsonb_array_elements(h.parts) part
			WHERE h.present AND h.account_id = ? AND a.user_id = i.user_id
			  AND a.account_type IN ('investment', 'crypto')
			  AND COALESCE(part->>'reason', 'total') = 'total'
		)
		SELECT COUNT(*) AS parts,
		       COALESCE(SUM((part->>'quantity')::numeric), 0)::text AS qty,
		       CASE WHEN COUNT(*) > 0 AND bool_and(part->>'cost' IS NOT NULL)
		            THEN SUM((part->>'cost')::numeric)::text END AS cost,
		       COALESCE(bool_and(part->>'quantity' IS NOT NULL), false) AS has_qty
		FROM parts WHERE asset_id = ?
	`, accountID, assetID).Scan(&row).Error
	if err != nil {
		return nil, err
	}
	if row.Parts == 0 || !row.HasQty || row.Cost == nil {
		return nil, nil
	}
	qty, err := decimal.NewFromString(row.Qty)
	if err != nil || !qty.Equal(ledgerQty) {
		return nil, nil
	}
	cost, err := decimal.NewFromString(*row.Cost)
	if err != nil {
		return nil, err
	}
	return &cost, nil
}
