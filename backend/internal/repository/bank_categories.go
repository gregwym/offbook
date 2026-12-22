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
	SecurityMovement                                      bool
}

// BankCategories returns the category evidence for each entry that has a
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
		SecurityMovement bool
	}
	var rows []source
	// Split the three explicit source links before picking the latest
	// revision. Keeping them in one OR made Postgres pair every requested
	// transaction with every source row for the owner.
	err := db.WithContext(ctx).Raw(`
 WITH targets AS (
   SELECT t.id, t.user_id, t.account_id, t.asset_id, t.transfer_pair_id,
          t.plaid_transaction_id, a.primary_quote_asset_id
   FROM transactions t
   JOIN accounts a ON a.id=t.account_id AND a.user_id=t.user_id
   WHERE t.user_id=? AND t.id IN ? AND t.deleted_at IS NULL
 ), target_providers AS (
   SELECT id AS tid, plaid_transaction_id AS provider_id FROM targets WHERE plaid_transaction_id IS NOT NULL
   UNION
   SELECT id, left(plaid_transaction_id, length(plaid_transaction_id)-5) FROM targets
   WHERE plaid_transaction_id IS NOT NULL AND right(plaid_transaction_id, 5)=':cash'
 ), candidates AS (
   SELECT tg.id AS tid, tg.asset_id, tg.primary_quote_asset_id, s.product, s.payload,
          COALESCE(s.replay_seen_at, s.first_seen_at) AS seen_at, s.id AS sid
   FROM targets tg
   JOIN plaid_source_rows s ON s.transaction_id=tg.id AND s.user_id=tg.user_id
     AND s.outcome='booked' AND s.event<>'removed'
   UNION ALL
   SELECT tg.id, tg.asset_id, tg.primary_quote_asset_id, s.product, s.payload,
          COALESCE(s.replay_seen_at, s.first_seen_at), s.id
   FROM targets tg
   JOIN transactions partner ON partner.id=tg.transfer_pair_id
     AND partner.user_id=tg.user_id AND partner.account_id=tg.account_id AND partner.deleted_at IS NULL
   JOIN plaid_source_rows s ON s.transaction_id=partner.id AND s.user_id=tg.user_id AND s.product='investment'
     AND s.outcome='booked' AND s.event<>'removed'
   WHERE tg.transfer_pair_id IS NOT NULL
   UNION ALL
   SELECT tg.id, tg.asset_id, tg.primary_quote_asset_id, s.product, s.payload,
          COALESCE(s.replay_seen_at, s.first_seen_at), s.id
   FROM targets tg
   JOIN transactions partner ON partner.transfer_pair_id=tg.transfer_pair_id
     AND partner.id<>tg.id AND partner.user_id=tg.user_id AND partner.account_id=tg.account_id AND partner.deleted_at IS NULL
   JOIN plaid_source_rows s ON s.transaction_id=partner.id AND s.user_id=tg.user_id AND s.product='investment'
     AND s.outcome='booked' AND s.event<>'removed'
   WHERE tg.transfer_pair_id IS NOT NULL
   UNION ALL
   SELECT tg.id, tg.asset_id, tg.primary_quote_asset_id, s.product, s.payload,
          COALESCE(s.replay_seen_at, s.first_seen_at), s.id
   FROM target_providers tp
   JOIN targets tg ON tg.id=tp.tid
   JOIN plaid_source_rows s ON s.user_id=tg.user_id AND s.product='investment'
     AND s.provider_id=tp.provider_id AND s.outcome='booked' AND s.event<>'removed'
 )
 SELECT DISTINCT ON (tid) tid AS transaction_id, product, payload,
        product='investment' AND asset_id<>primary_quote_asset_id AS security_movement
 FROM candidates
 ORDER BY tid, seen_at DESC, sid DESC`, uid, ids).Scan(&rows).Error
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
				Confidence: data.PFC.Level, Kind: data.Type, Subtype: data.Subtype, SecurityMovement: r.SecurityMovement,
			}
		}
	}
	return out, nil
}
