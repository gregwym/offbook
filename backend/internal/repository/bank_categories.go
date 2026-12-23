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
// bank record. The record can have made the entry, or show one that came from a
// file or was typed in.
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
	err := db.WithContext(ctx).Raw(`
 SELECT DISTINCT ON (s.transaction_id) s.transaction_id, s.product, s.payload
 FROM source_records s JOIN transactions t ON t.id=s.transaction_id
 WHERE s.user_id=? AND s.transaction_id IN ? AND t.deleted_at IS NULL
   AND s.source='plaid' AND (s.outcome='booked' OR s.outcome='linked' AND s.current) AND s.event<>'removed' AND s.payload<>''
 ORDER BY s.transaction_id, s.outcome, COALESCE(s.replay_seen_at, s.first_seen_at) DESC, s.id DESC`, uid, ids).Scan(&rows).Error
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
