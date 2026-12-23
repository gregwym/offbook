package repository

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

	"gorm.io/gorm"
)

// BankCategory is what the bank's latest record says about the kind of an
// entry. The categorizer sees these fields, never the whole record.
type BankCategory struct {
	Product, Primary, Detailed, Confidence, Kind, Subtype string
}

// BankCategories returns the category evidence for each cash flow that has a
// linked bank record.
func BankCategories(ctx context.Context, db *gorm.DB, uid int64, ids []int64) (map[int64]BankCategory, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	const chunk = 1000
	if len(ids) > chunk {
		out := make(map[int64]BankCategory, len(ids))
		for part := range slices.Chunk(ids, chunk) {
			found, err := BankCategories(ctx, db, uid, part)
			if err != nil {
				return nil, err
			}
			maps.Copy(out, found)
		}
		return out, nil
	}
	type source struct {
		TransactionID    int64
		Product, Payload string
	}
	var rows []source
	// Two lookups, so that each one can use its index.
	err := db.WithContext(ctx).Raw(`
 WITH targets AS (
   SELECT id, user_id, plaid_transaction_id FROM transactions WHERE user_id=? AND id IN ? AND deleted_at IS NULL
 ), sources AS (
   SELECT tg.id AS tid, s.* FROM targets tg
   JOIN plaid_source_rows s ON s.user_id=tg.user_id AND s.transaction_id=tg.id
   UNION ALL
   SELECT tg.id, s.* FROM targets tg
   JOIN plaid_source_rows s ON s.user_id=tg.user_id AND s.provider_id=tg.plaid_transaction_id AND s.product='investment'
 )
 SELECT DISTINCT ON (tid) tid AS transaction_id, product, payload FROM sources
 WHERE outcome='booked' AND event<>'removed'
 ORDER BY tid, COALESCE(replay_seen_at, first_seen_at) DESC, id DESC`, uid, ids).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	out := map[int64]BankCategory{}
	for _, r := range rows {
		var data struct {
			PFC struct {
				Primary, Detailed string
				Level             string `json:"confidence_level"`
			} `json:"personal_finance_category"`
			Type, Subtype string
		}
		if json.Unmarshal([]byte(r.Payload), &data) == nil {
			out[r.TransactionID] = BankCategory{
				Product: r.Product, Primary: data.PFC.Primary, Detailed: data.PFC.Detailed,
				Confidence: data.PFC.Level, Kind: data.Type, Subtype: data.Subtype,
			}
		}
	}
	return out, nil
}
