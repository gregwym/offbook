package plaidsource

import "context"

type ReplayRow struct {
	Row
	Payload  string
	Security string
}

func (r *Repository) Replay(ctx context.Context, userID, accountID int64, from, to string) ([]ReplayRow, error) {
	db := r.db.WithContext(ctx)
	// On older bank rows a repeated added event could clear the booking reason
	// and advance last_seen_at, even if the payload first arrived as modified.
	const replayDate = `CASE WHEN reason = 'duplicate_added' THEN NULL
		WHEN replay_seen_at IS NOT NULL THEN replay_seen_at
		WHEN product = 'bank' AND outcome = 'booked' AND reason = '' THEN first_seen_at
		ELSE last_seen_at END`
	const replayOrder = "replay_at DESC NULLS LAST, id DESC"
	latestSource := db.Model(&Row{}).
		Select(`DISTINCT ON (plaid_item_id, product, provider_account_id, provider_id)
			plaid_source_rows.*, `+replayDate+` AS replay_at`).
		Where("user_id = ? AND account_id = ? AND reason NOT IN ('cursor_already_advanced', ?)", userID, accountID, HistoryCapture).
		Order("plaid_item_id, product, provider_account_id, provider_id, " + replayOrder)
	// Select the latest source for a linked entry before applying the date
	// filter. Relinking can give a corrected record a different provider ID.
	// An old pending removal remains visible as evidence of the replacement.
	const entryKey = `CASE WHEN outcome NOT IN ('pending_review', 'ignored')
		AND NOT (event = 'removed' AND reason = 'replaced_pending')
		THEN COALESCE(transaction_id, cash_transaction_id) END`
	ranked := db.Table("(?) AS latest_source", latestSource).
		Select(`latest_source.*, ` + entryKey + ` AS entry_key,
			row_number() OVER (PARTITION BY ` + entryKey + ` ORDER BY ` + replayOrder + `) AS entry_rank`)
	var rows []Row
	err := db.Table("(?) AS ranked_source", ranked).
		Where("entry_key IS NULL OR entry_rank = 1").
		Where("booked_date BETWEEN ? AND ?", from, to).
		Order(replayOrder).Find(&rows).Error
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
