package repository

import (
	"errors"

	"gorm.io/gorm"
)

// firstRow reads one row, or ErrNotFound.
func firstRow[T any](query *gorm.DB) (*T, error) {
	var row T
	err := query.First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// changedRow is the outcome of a write that must reach a row.
func changedRow(result *gorm.DB) error {
	if result.Error == nil && result.RowsAffected == 0 {
		return ErrNotFound
	}
	return result.Error
}
