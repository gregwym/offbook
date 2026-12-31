package service

import (
	"context"
	"errors"
	"strings"

	"github.com/shopspring/decimal"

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

// ErrInvalidTaxRate rejects a rate outside 0–100 percent (#1261).
var ErrInvalidTaxRate = inputError("tax rate must be between 0 and 100")

// UserSettingsChange names the preferences to change.
type UserSettingsChange struct {
	AutoPriceRefresh          *bool            `json:"auto_price_refresh"`
	ClassificationPreferences *string          `json:"classification_preferences"`
	LongTermTaxRate           *decimal.Decimal `json:"long_term_tax_rate"`
	ShortTermTaxRate          *decimal.Decimal `json:"short_term_tax_rate"`
	ClearLongTermTaxRate      bool             `json:"clear_long_term_tax_rate"`
	ClearShortTermTaxRate     bool             `json:"clear_short_term_tax_rate"`
}

func validTaxRate(r decimal.Decimal) bool {
	return !r.IsNegative() && !r.GreaterThan(decimal.NewFromInt(100))
}

// Update saves the named preferences and leaves the others.
func (s *UserSettingsService) Update(ctx context.Context, userID int64, change UserSettingsChange) (*model.UserSettings, error) {
	set := map[string]any{}
	if change.AutoPriceRefresh != nil {
		set["auto_price_refresh"] = *change.AutoPriceRefresh
	}
	if change.ClassificationPreferences != nil {
		set["classification_preferences"] = strings.TrimSpace(*change.ClassificationPreferences)
	}
	if change.ClearLongTermTaxRate {
		set["long_term_tax_rate"] = nil
	}
	if change.LongTermTaxRate != nil {
		if !validTaxRate(*change.LongTermTaxRate) {
			return nil, ErrInvalidTaxRate
		}
		set["long_term_tax_rate"] = *change.LongTermTaxRate
	}
	if change.ClearShortTermTaxRate {
		set["short_term_tax_rate"] = nil
	}
	if change.ShortTermTaxRate != nil {
		if !validTaxRate(*change.ShortTermTaxRate) {
			return nil, ErrInvalidTaxRate
		}
		set["short_term_tax_rate"] = *change.ShortTermTaxRate
	}
	if len(set) > 0 {
		if err := s.repo.Update(ctx, userID, set); err != nil {
			return nil, err
		}
	}
	return s.Get(ctx, userID)
}
