package repository

import (
	"context"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// bankMerchantSQL reads, for each cash flow that a bank record made, which
// merchant the latest record names. The bank gives a merchant one stable ID,
// but can spell its name in more than one way.
const bankMerchantSQL = `
 SELECT DISTINCT ON (s.transaction_id) s.transaction_id, t.transaction_date,
   s.payload::jsonb->>'merchant_entity_id' AS entity, NULLIF(s.payload::jsonb->>'merchant_name', '') AS name
 FROM source_records s JOIN transactions t ON t.id=s.transaction_id AND t.user_id=s.user_id
 WHERE s.user_id=@uid AND t.deleted_at IS NULL AND t.kind='flow'
   AND s.source='plaid' AND s.product='bank' AND s.outcome='booked' AND s.event<>'removed' AND s.payload<>''
 ORDER BY s.transaction_id, COALESCE(s.replay_seen_at, s.first_seen_at) DESC, s.id DESC`

// AlignBankMerchants gives the entries of one merchant one name: the spelling
// that the bank uses most, or the later one of two. It replaces only a name
// that the bank gave this merchant. A name typed by hand and a name that a rule
// writes stay. Without a merchant ID nothing is assumed. It returns how many
// entries changed. Running it again changes nothing.
func AlignBankMerchants(ctx context.Context, db *gorm.DB, uid int64) (int64, error) {
	res := db.WithContext(ctx).Exec(`
 WITH named AS (`+bankMerchantSQL+`),
 spelled AS (
   SELECT entity, name, FIRST_VALUE(name) OVER (PARTITION BY entity ORDER BY COUNT(*) DESC, MAX(transaction_date) DESC, name) AS best
   FROM named WHERE entity<>'' AND name IS NOT NULL GROUP BY entity, name)
 UPDATE transactions t SET merchant_name=spelled.best, updated_at=NOW()
 FROM named JOIN spelled ON spelled.entity=named.entity AND spelled.name<>spelled.best
 WHERE t.id=named.transaction_id AND t.user_id=@uid AND t.merchant_edited_at IS NULL AND t.merchant_name=spelled.name
   AND NOT EXISTS (SELECT 1 FROM categorization_rules r WHERE r.user_id=@uid AND r.is_active AND r.rename_merchant=t.merchant_name)`,
		map[string]any{"uid": uid})
	return res.RowsAffected, res.Error
}

// AttachPaymentPlatforms fills PaidThrough: the app, marketplace or terminal
// that the bank says took the payment for the merchant. A guess of the bank and
// a platform that is itself the merchant are left out.
func AttachPaymentPlatforms(ctx context.Context, db *gorm.DB, uid int64, rows []model.Transaction) error {
	at := map[int64]int{}
	ids := make([]int64, 0, len(rows))
	for i, t := range rows {
		if t.Source == model.SourcePlaid && t.Kind == model.KindFlow {
			at[t.ID] = i
			ids = append(ids, t.ID)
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
   WHERE user_id=? AND transaction_id IN ? AND source='plaid' AND product='bank' AND outcome='booked' AND event<>'removed' AND payload<>''
   ORDER BY transaction_id, COALESCE(replay_seen_at, first_seen_at) DESC, id DESC) latest
 CROSS JOIN LATERAL (
   SELECT c->>'name' AS name
   FROM jsonb_array_elements(CASE WHEN jsonb_typeof(record->'counterparties')='array' THEN record->'counterparties' ELSE '[]' END) c
   WHERE c->>'type' IN ('marketplace', 'payment_app', 'payment_terminal') AND c->>'name'<>''
     AND c->>'confidence_level' IN ('VERY_HIGH', 'HIGH')
     AND LOWER(c->>'name') IS DISTINCT FROM LOWER(record->>'merchant_name')
   LIMIT 1) platform`, uid, ids).Scan(&found).Error; err != nil {
		return err
	}
	for _, f := range found {
		rows[at[f.TransactionID]].PaidThrough = &f.Name
	}
	return nil
}
