package plaidsource

import "context"

type ReplayRow struct {
	Row
	Payload  string
	Security string
}

func (r *Repository) Replay(ctx context.Context, userID, accountID int64, from, to string) ([]ReplayRow, error) {
	db := r.db.WithContext(ctx)
	latestSource := db.Model(&Row{}).
		Select("DISTINCT ON (plaid_item_id, product, provider_account_id, provider_id) plaid_source_rows.*").
		Where("user_id = ? AND account_id = ? AND reason <> 'cursor_already_advanced'", userID, accountID).
		Order("plaid_item_id, product, provider_account_id, provider_id, last_seen_at DESC, id DESC")
	// Select the latest source for a linked entry before applying the date
	// filter. Relinking can give a corrected record a different provider ID.
	// An old pending removal remains visible as evidence of the replacement.
	const entryKey = `CASE WHEN outcome NOT IN ('pending_review', 'ignored')
		AND NOT (event = 'removed' AND reason = 'replaced_pending')
		THEN COALESCE(transaction_id, cash_transaction_id) END`
	ranked := db.Table("(?) AS latest_source", latestSource).
		Select(`latest_source.*, ` + entryKey + ` AS entry_key,
			row_number() OVER (PARTITION BY ` + entryKey + ` ORDER BY last_seen_at DESC, id DESC) AS entry_rank`)
	var rows []Row
	err := db.Table("(?) AS ranked_source", ranked).
		Where("entry_key IS NULL OR entry_rank = 1").
		Where("booked_date BETWEEN ? AND ?", from, to).
		Order("last_seen_at DESC, id DESC").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	result := make([]ReplayRow, 0, len(rows))
	for _, row := range rows {
		fields, err := r.pii.GetAll(ctx, piiEntity, row.ID)
		if err != nil {
			return nil, err
		}
		result = append(result, ReplayRow{Row: row, Payload: fields["payload"], Security: fields["security"]})
	}
	return result, nil
}
