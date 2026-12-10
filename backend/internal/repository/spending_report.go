package repository

import (
	"time"

	"gorm.io/gorm"
)

// Keep the original split/refund amount for classification. A missing historical
// rate leaves reported_amount NULL so each aggregate can report its completeness.
func pricedSpendLines(db, reportingCurrency *gorm.DB) *gorm.DB {
	return db.Table("spend_lines AS l").
		Select(`l.*, l.amount * CASE WHEN tx.asset_id = quote.id THEN 1 ELSE (
            SELECT p.price FROM prices p
            WHERE p.asset_id = tx.asset_id AND p.quote_asset_id = quote.id
              AND p.as_of <= (l.transaction_date::timestamp AT TIME ZONE 'UTC')
            ORDER BY p.as_of DESC, p.id LIMIT 1
        ) END AS reported_amount`).
		Joins("JOIN transactions tx ON tx.id = l.id").
		Joins("CROSS JOIN (?) AS quote", reportingCurrency).
		Where("l.deleted_at IS NULL AND l.kind = 'flow' AND NOT l.is_transfer")
}

func reportCategories(db, lines *gorm.DB, from, to time.Time) ([]CategorySpendItem, error) {
	lines = lines.Where("l.transaction_date >= ? AND l.transaction_date < ?", from, to).
		Where("l.amount < 0 OR l.is_refund")
	rows := []CategorySpendItem{}
	err := db.Table("(?) AS t", lines).
		Select(`t.category_id, COALESCE(c.name, 'Uncategorized') AS name,
            COALESCE(c.color, '') AS color, COALESCE(SUM(-t.reported_amount), 0) AS amount,
            BOOL_AND(t.reported_amount IS NOT NULL) AS complete`).
		Joins("LEFT JOIN categories c ON c.id = t.category_id").
		Group("t.category_id, c.name, c.color").
		Order("amount DESC, t.category_id").Scan(&rows).Error
	return rows, err
}

func reportCashFlow(db, lines *gorm.DB, through time.Time, months int) ([]CashFlowMonth, error) {
	through = through.UTC()
	end := time.Date(through.Year(), through.Month()+1, 1, 0, 0, 0, 0, time.UTC)
	start := end.AddDate(0, -months, 0)
	lines = lines.Where("l.transaction_date >= ? AND l.transaction_date < ?", start, end)
	var rows []CashFlowMonth
	err := db.Table("(?) AS t", lines).
		Select(`date_trunc('month', t.transaction_date::timestamp) AT TIME ZONE 'UTC' AS month,
            COALESCE(SUM(t.reported_amount) FILTER (WHERE t.amount > 0 AND NOT t.is_refund), 0) AS inflow,
            COALESCE(SUM(-t.reported_amount) FILTER (WHERE t.amount < 0 OR t.is_refund), 0) AS outflow,
            BOOL_AND(t.reported_amount IS NOT NULL OR t.amount = 0) AS complete`).
		Group("month").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	byMonth := make(map[time.Time]CashFlowMonth, len(rows))
	for _, row := range rows {
		row.Month = row.Month.UTC()
		row.Net = row.Inflow.Sub(row.Outflow)
		byMonth[row.Month] = row
	}
	out := make([]CashFlowMonth, 0, months)
	for month := start; month.Before(end); month = month.AddDate(0, 1, 0) {
		row, ok := byMonth[month]
		if !ok {
			row = CashFlowMonth{Month: month, Complete: true}
		}
		out = append(out, row)
	}
	return out, nil
}
