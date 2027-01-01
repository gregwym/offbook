package repository

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
)

// SavedReportRepository is the data-access contract for saved_reports. Every
// read and write names the owner, so another member's row is never returned
// or changed.
type SavedReportRepository interface {
	ListByUser(ctx context.Context, userID int64) ([]model.SavedReport, error)
	FindExact(ctx context.Context, userID int64, scope, name, query string) (*model.SavedReport, error)
	Create(ctx context.Context, report *model.SavedReport) error
	Update(ctx context.Context, userID, id int64, set map[string]any) (*model.SavedReport, error)
	Delete(ctx context.Context, userID, id int64) error
}

type savedReportRepo struct {
	db *gorm.DB
}

func NewSavedReportRepository(db *gorm.DB) SavedReportRepository {
	return &savedReportRepo{db: db}
}

func (r *savedReportRepo) ListByUser(ctx context.Context, userID int64) ([]model.SavedReport, error) {
	rows := []model.SavedReport{}
	err := r.db.WithContext(ctx).
		Where("user_id = ?", userID).
		Order("id DESC").
		Find(&rows).Error
	return rows, err
}

func (r *savedReportRepo) FindExact(ctx context.Context, userID int64, scope, name, query string) (*model.SavedReport, error) {
	var row model.SavedReport
	err := r.db.WithContext(ctx).
		Where("user_id = ? AND scope = ? AND name = ? AND query = ?", userID, scope, name, query).
		Order("id ASC").
		First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *savedReportRepo) Create(ctx context.Context, report *model.SavedReport) error {
	return r.db.WithContext(ctx).Create(report).Error
}

func (r *savedReportRepo) Update(ctx context.Context, userID, id int64, set map[string]any) (*model.SavedReport, error) {
	var row model.SavedReport
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ? AND user_id = ?", id, userID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNotFound
			}
			return err
		}
		if err := tx.Model(&model.SavedReport{}).Where("id = ? AND user_id = ?", id, userID).Updates(set).Error; err != nil {
			return err
		}
		return tx.Where("id = ? AND user_id = ?", id, userID).First(&row).Error
	})
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (r *savedReportRepo) Delete(ctx context.Context, userID, id int64) error {
	res := r.db.WithContext(ctx).Where("id = ? AND user_id = ?", id, userID).Delete(&model.SavedReport{})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrNotFound
	}
	return nil
}
