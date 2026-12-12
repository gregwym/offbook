package router

import (
	"context"
	"errors"
	"net/url"

	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/household"
)

type debugPreferencesInput struct {
	debugPage
	View      string `json:"view" jsonschema:"Select profile, settings, scope, assets, or account_shares."`
	AccountID int64  `json:"account_id,omitempty" jsonschema:"Your account ID, required for account_shares."`
	AssetKind string `json:"asset_kind,omitempty" jsonschema:"Optional asset kind filter for assets."`
}

func registerDebugPreferences(t *mcpserver.DebugTools, users repository.UserRepository, settings *service.UserSettingsService,
	scope *service.ScopeService, assets repository.AssetRepository, sharing *household.Service) {
	mcpserver.AddDebugTool(t, "offbook_preferences", "Read your Offbook settings, currency and sharing preferences and the asset catalog.",
		func(ctx context.Context, userID int64, in debugPreferencesInput) (mcpserver.DebugResult, error) {
			if err := in.validate(); err != nil {
				return mcpserver.DebugResult{}, err
			}
			switch in.View {
			case "profile":
				row, err := users.GetByID(ctx, userID)
				if err != nil {
					return mcpserver.DebugResult{}, err
				}
				return debugRecord(struct {
					ID                     int64  `json:"id"`
					PrimaryCurrencyAssetID int64  `json:"primary_currency_asset_id"`
					DefaultScope           string `json:"default_scope"`
				}{row.ID, row.PrimaryCurrencyAssetID, row.DefaultScope}, nil)
			case "settings":
				view, err := settings.Peek(ctx, userID)
				if err != nil {
					return mcpserver.DebugResult{}, err
				}
				if view.APIEndpoint != nil {
					endpoint, err := url.Parse(*view.APIEndpoint)
					view.APIEndpoint = nil
					if err == nil && endpoint != nil && endpoint.Hostname() != "" {
						host := endpoint.Hostname()
						view.APIEndpoint = &host
					}
				}
				return debugRecord(view, nil)
			case "scope":
				return debugRecord(scope.Get(ctx, userID))
			case "assets":
				if in.AssetKind == "" {
					rows, err := assets.List(ctx)
					return debugListPage(rows, in.debugPage), err
				}
				rows, err := assets.ListByKind(ctx, in.AssetKind)
				return debugListPage(rows, in.debugPage), err
			case "account_shares":
				rows, err := sharing.ListShares(ctx, userID, in.AccountID)
				if errors.Is(err, household.ErrAccountNotOwned) {
					err = mcpserver.DebugError("No account with that ID is available.")
				}
				return debugListPage(rows, in.debugPage), err
			default:
				return mcpserver.DebugResult{}, mcpserver.DebugError("Choose one of the preferences views listed by this tool.")
			}
		})
}
