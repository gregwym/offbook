// Package repository — pii_repo is the ONLY repository that touches pii_store.
// See ARCHITECTURE.md "PII Isolation". Other services and the AI layer MUST NOT
// depend on this type.
package repository

import (
	"context"
	"encoding/json"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gregwym/offbook/backend/internal/model"
)

// PIIRepository is the data-access contract for pii_store. The interface is
// deliberately narrow — there is no List, no search, no cross-entity queries.
// PII lookups are always scoped to a specific (entity_type, entity_id).
type PIIRepository interface {
	Set(ctx context.Context, entityType string, entityID int64, field, value string) error
	Get(ctx context.Context, entityType string, entityID int64, field string) (string, error)
	Records(ctx context.Context, entityType string, entityID int64) ([]model.PIIRecord, error)
	GetAll(ctx context.Context, entityType string, entityID int64) (map[string]string, error)
	DeleteAll(ctx context.Context, entityType string, entityID int64) error
}

type piiRepo struct {
	db *gorm.DB
}

func NewPIIRepository(db *gorm.DB) PIIRepository {
	return &piiRepo{db: db}
}

func (r *piiRepo) Set(ctx context.Context, entityType string, entityID int64, field, value string) error {
	rec := model.PIIRecord{
		EntityType: entityType,
		EntityID:   entityID,
		FieldName:  field,
		Value:      value,
	}
	// Upsert on the (entity_type, entity_id, field_name) unique constraint.
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "entity_type"}, {Name: "entity_id"}, {Name: "field_name"}},
		DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
	}).Create(&rec).Error
}

func (r *piiRepo) Get(ctx context.Context, entityType string, entityID int64, field string) (string, error) {
	var rec model.PIIRecord
	err := r.db.WithContext(ctx).
		Where("entity_type = ? AND entity_id = ? AND field_name = ?", entityType, entityID, field).
		First(&rec).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrNotFound
		}
		return "", err
	}
	return rec.Value, nil
}

func (r *piiRepo) Records(ctx context.Context, entityType string, entityID int64) ([]model.PIIRecord, error) {
	var recs []model.PIIRecord
	if err := r.db.WithContext(ctx).
		Where("entity_type = ? AND entity_id = ?", entityType, entityID).
		Find(&recs).Error; err != nil {
		return nil, err
	}
	return recs, nil
}

func (r *piiRepo) GetAll(ctx context.Context, entityType string, entityID int64) (map[string]string, error) {
	recs, err := r.Records(ctx, entityType, entityID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(recs))
	for _, rec := range recs {
		out[rec.FieldName] = rec.Value
	}
	return out, nil
}

func (r *piiRepo) DeleteAll(ctx context.Context, entityType string, entityID int64) error {
	return r.db.WithContext(ctx).
		Where("entity_type = ? AND entity_id = ?", entityType, entityID).
		Delete(&model.PIIRecord{}).Error
}

// ActivityOriginals follows the owning account through its active evidence.
// Fetch all payloads in one read for the owner's reconciliation view.
func ActivityOriginals(ctx context.Context, db *gorm.DB, uid, aid int64) (map[int64]string, error) {
	var records []model.PIIRecord
	err := db.WithContext(ctx).Model(&model.PIIRecord{}).Select("entity_id,value").
		Joins("JOIN activity_evidence e ON e.id=pii_store.entity_id").
		Where("entity_type='activity_evidence' AND field_name='original' AND e.user_id=? AND e.account_id=? AND e.withdrawn_at IS NULL", uid, aid).Find(&records).Error
	values := make(map[int64]string, len(records))
	for _, v := range records {
		values[v.EntityID] = v.Value
	}
	return values, err
}

// BankCategories projects only categorization evidence from the latest
// linked source. Never expose the payload to the categorizer.
type BankCategory struct {
	Product, Primary, Detailed, Confidence, Kind, Subtype string
	SecurityMovement                                      bool
}

func BankCategories(ctx context.Context, db *gorm.DB, uid int64, ids []int64) (map[int64]BankCategory, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	type source struct {
		TransactionID    int64
		Product, Value   string
		SecurityMovement bool
	}
	var rows []source
	err := db.WithContext(ctx).Raw(`
 SELECT DISTINCT ON (s.transaction_id) s.transaction_id,s.product,p.value,
        s.product='investment' AND t.asset_id <> a.primary_quote_asset_id AS security_movement
 FROM plaid_source_rows s JOIN pii_store p ON p.entity_type='plaid_source_row' AND p.entity_id=s.id AND p.field_name='payload'
 JOIN transactions t ON t.id=s.transaction_id AND t.user_id=s.user_id
 JOIN accounts a ON a.id=t.account_id AND a.user_id=t.user_id
 WHERE s.user_id=? AND s.transaction_id IN ? AND s.outcome='booked' AND s.event<>'removed'
 ORDER BY s.transaction_id, COALESCE(s.replay_seen_at, s.first_seen_at) DESC, s.id DESC`, uid, ids).Scan(&rows).Error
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
		if json.Unmarshal([]byte(r.Value), &data) == nil {
			out[r.TransactionID] = BankCategory{
				Product: r.Product, Primary: data.PFC.Primary, Detailed: data.PFC.Detailed,
				Confidence: data.PFC.Level, Kind: data.Type, Subtype: data.Subtype, SecurityMovement: r.SecurityMovement,
			}
		}
	}
	return out, nil
}
