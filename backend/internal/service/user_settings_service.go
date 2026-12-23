package service

import (
	"context"
	"errors"
	"strings"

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

// UserSettingsChange names the preferences to change.
type UserSettingsChange struct {
	AutoPriceRefresh          *bool   `json:"auto_price_refresh"`
	ClassificationPreferences *string `json:"classification_preferences"`
}

// Update saves the named preferences and leaves the others.
func (s *UserSettingsService) Update(ctx context.Context, userID int64, change UserSettingsChange) (*model.UserSettings, error) {
	row, err := s.Get(ctx, userID)
	if err != nil {
		return nil, err
	}
	if change.AutoPriceRefresh != nil {
		row.AutoPriceRefresh = *change.AutoPriceRefresh
	}
	if change.ClassificationPreferences != nil {
		row.ClassificationPreferences = strings.TrimSpace(*change.ClassificationPreferences)
	}
	return row, s.repo.Upsert(ctx, row)
}
