package repository

import (
	"context"

	"github.com/lib/pq"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// AlignBankMerchants gives the bank entries of one merchant one name when the
// spellings differ only in case, spaces and punctuation: the spelling used
// most, or the later one of two. The bank's own merchant ID is not used,
// because it can differ between such spellings. A name typed by hand and a name
// that a rule writes stay. It returns how many entries changed. Running it
// again changes nothing.
func AlignBankMerchants(ctx context.Context, db *gorm.DB, uid int64) (int64, error) {
	res := db.WithContext(ctx).Exec(`
 WITH named AS (
   SELECT t.id, t.transaction_date, t.merchant_name AS name, LOWER(REGEXP_REPLACE(t.merchant_name, '[[:space:][:punct:]]', '', 'g')) AS key
   FROM transactions t
   WHERE t.user_id=@uid AND t.deleted_at IS NULL AND t.kind='flow' AND t.source='plaid' AND t.merchant_edited_at IS NULL
     AND NOT EXISTS (SELECT 1 FROM categorization_rules r WHERE r.user_id=@uid AND r.is_active AND r.rename_merchant=t.merchant_name)),
 spelled AS (
   SELECT key, name, FIRST_VALUE(name) OVER (PARTITION BY key ORDER BY COUNT(*) DESC, MAX(transaction_date) DESC, name) AS best
   FROM named WHERE key<>'' GROUP BY key, name)
 UPDATE transactions t SET merchant_name=spelled.best, updated_at=NOW()
 FROM named JOIN spelled ON spelled.name=named.name AND spelled.name<>spelled.best
 WHERE t.id=named.id`,
		map[string]any{"uid": uid})
	return res.RowsAffected, res.Error
}

// AttachPaymentPlatforms fills PaidThrough: the app, marketplace or terminal
// that the bank says took the payment for the merchant. A guess of the bank and
// a platform that is itself the merchant are left out.
func AttachPaymentPlatforms(ctx context.Context, db *gorm.DB, rows []model.Transaction) error {
	at := map[int64]int{}
	ids := make([]int64, 0, len(rows))
	users := make([]int64, 0, len(rows))
	for i, t := range rows {
		if t.Source == model.SourcePlaid && t.Kind == model.KindFlow {
			at[t.ID] = i
			ids = append(ids, t.ID)
			users = append(users, t.UserID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var found []struct {
		TransactionID int64
		Name          string
	}
	if err := db.WithContext(ctx).Raw(`
 SELECT latest.transaction_id, platform.name
 FROM (
   SELECT DISTINCT ON (transaction_id) transaction_id, payload::jsonb AS record
   FROM source_records
   WHERE (user_id, transaction_id) IN (SELECT * FROM unnest(?::bigint[], ?::bigint[]))
     AND source='plaid' AND product='bank' AND outcome='booked' AND event<>'removed' AND payload<>''
   ORDER BY transaction_id, COALESCE(replay_seen_at, first_seen_at) DESC, id DESC) latest
 CROSS JOIN LATERAL (
   SELECT c->>'name' AS name
   FROM jsonb_array_elements(CASE WHEN jsonb_typeof(record->'counterparties')='array' THEN record->'counterparties' ELSE '[]' END) c
   WHERE c->>'type' IN ('marketplace', 'payment_app', 'payment_terminal') AND c->>'name'<>''
     AND c->>'confidence_level' IN ('VERY_HIGH', 'HIGH')
     AND LOWER(c->>'name') IS DISTINCT FROM LOWER(record->>'merchant_name')
   LIMIT 1) platform`, pq.Array(users), pq.Array(ids)).Scan(&found).Error; err != nil {
		return err
	}
	for _, f := range found {
		rows[at[f.TransactionID]].PaidThrough = &f.Name
	}
	return nil
}
