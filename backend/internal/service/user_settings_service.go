package service

import (
	"context"
	"encoding/json"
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

// NavOrderChange tells an absent tab order apart from one cleared with null.
// Set is true when the request named the field; Order is nil when it was null.
type NavOrderChange struct {
	Set   bool
	Order []string
}

func (n *NavOrderChange) UnmarshalJSON(b []byte) error {
	n.Set = true
	if string(b) == "null" {
		n.Order = nil
		return nil
	}
	var order []string
	if err := json.Unmarshal(b, &order); err != nil {
		return err
	}
	if order == nil {
		order = []string{}
	}
	n.Order = order
	return nil
}

// UserSettingsChange names the preferences to change.
type UserSettingsChange struct {
	ClassificationPreferences *string          `json:"classification_preferences"`
	LongTermTaxRate           *decimal.Decimal `json:"long_term_tax_rate"`
	ShortTermTaxRate          *decimal.Decimal `json:"short_term_tax_rate"`
	ClearLongTermTaxRate      bool             `json:"clear_long_term_tax_rate"`
	ClearShortTermTaxRate     bool             `json:"clear_short_term_tax_rate"`
	NavOrderPersonal          NavOrderChange   `json:"nav_order_personal"`
	NavOrderHousehold         NavOrderChange   `json:"nav_order_household"`
}

// Empty says the request named no preference at all.
func (c UserSettingsChange) Empty() bool {
	return c.ClassificationPreferences == nil &&
		c.LongTermTaxRate == nil && c.ShortTermTaxRate == nil &&
		!c.ClearLongTermTaxRate && !c.ClearShortTermTaxRate &&
		!c.NavOrderPersonal.Set && !c.NavOrderHousehold.Set
}

func validTaxRate(r decimal.Decimal) bool {
	return !r.IsNegative() && !r.GreaterThan(decimal.NewFromInt(100))
}

func navOrderSet(order []string) any {
	if order == nil {
		return nil
	}
	raw, err := json.Marshal(order)
	if err != nil {
		// A string slice always marshals; keep the nil path explicit for callers.
		return nil
	}
	return json.RawMessage(raw)
}

// Update saves the named preferences and leaves the others.
func (s *UserSettingsService) Update(ctx context.Context, userID int64, change UserSettingsChange) (*model.UserSettings, error) {
	set := map[string]any{}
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
	if change.NavOrderPersonal.Set {
		set["nav_order_personal"] = navOrderSet(change.NavOrderPersonal.Order)
	}
	if change.NavOrderHousehold.Set {
		set["nav_order_household"] = navOrderSet(change.NavOrderHousehold.Order)
	}
	if len(set) > 0 {
		if err := s.repo.Update(ctx, userID, set); err != nil {
			return nil, err
		}
	}
	return s.Get(ctx, userID)
}
