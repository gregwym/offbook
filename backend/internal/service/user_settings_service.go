package service

import (
	"context"
	"errors"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// UserSettingsService owns one person's preferences.
type UserSettingsService struct {
	repo repository.UserSettingsRepository
}

func NewUserSettingsService(repo repository.UserSettingsRepository) *UserSettingsService {
	return &UserSettingsService{repo: repo}
}

// Get returns the saved preferences, or the defaults when nothing was saved.
func (s *UserSettingsService) Get(ctx context.Context, userID int64) (*model.UserSettings, error) {
	row, err := s.repo.Get(ctx, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return &model.UserSettings{UserID: userID}, nil
	}
	return row, err
}

// SetAutoPriceRefresh turns the background price refresh on or off.
func (s *UserSettingsService) SetAutoPriceRefresh(ctx context.Context, userID int64, on bool) (*model.UserSettings, error) {
	row, err := s.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	row.AutoPriceRefresh = on
	return row, s.repo.Upsert(ctx, row)
}
