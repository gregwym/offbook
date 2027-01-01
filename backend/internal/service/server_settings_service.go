package service

import (
	"context"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// ServerSettingsService owns the settings that hold for everyone on the
// server. Everyone reads them; only an administrator changes them.
type ServerSettingsService struct {
	config repository.InstanceConfigRepository
	users  repository.UserRepository
}

func NewServerSettingsService(config repository.InstanceConfigRepository, users repository.UserRepository) *ServerSettingsService {
	return &ServerSettingsService{config: config, users: users}
}

var (
	ErrServerSettingsAdminRequired = inputError("only an administrator can change server settings")
	ErrInvalidSignupMode           = inputError("signup_mode must be invite_only or local_multi_tenant")
)

// ServerSettings is what the signed-in user sees of the server's settings.
type ServerSettings struct {
	CanManage        bool   `json:"can_manage"`
	AutoPriceRefresh bool   `json:"auto_price_refresh"`
	SignupMode       string `json:"signup_mode"`
}

// ServerSettingsChange names the settings to change.
type ServerSettingsChange struct {
	AutoPriceRefresh *bool   `json:"auto_price_refresh"`
	SignupMode       *string `json:"signup_mode"`
}

func (s *ServerSettingsService) Get(ctx context.Context, userID int64) (*ServerSettings, error) {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	c, err := s.config.Get(ctx)
	if err != nil {
		return nil, err
	}
	return &ServerSettings{CanManage: u.IsAdmin, AutoPriceRefresh: c.AutoPriceRefresh, SignupMode: c.SignupMode}, nil
}

// Update saves the named settings and leaves the others.
func (s *ServerSettingsService) Update(ctx context.Context, userID int64, change ServerSettingsChange) (*ServerSettings, error) {
	u, err := s.users.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}
	if !u.IsAdmin {
		return nil, ErrServerSettingsAdminRequired
	}
	set := map[string]any{}
	if change.AutoPriceRefresh != nil {
		set["auto_price_refresh"] = *change.AutoPriceRefresh
	}
	if change.SignupMode != nil {
		if !model.ValidSignupMode(*change.SignupMode) {
			return nil, ErrInvalidSignupMode
		}
		set["signup_mode"] = *change.SignupMode
	}
	if err := s.config.Update(ctx, set); err != nil {
		return nil, err
	}
	return s.Get(ctx, userID)
}
