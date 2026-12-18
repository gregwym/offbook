package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

var (
	ErrCategorizationSettings = errors.New("choose Claude or OpenAI, save its API token and confirm a model for categorization")
	ErrInvalidProvider        = errors.New("preferred_provider must be 'claude', 'ollama', or 'openai'")
	ErrReasoningEffort        = errors.New("this model does not support that thinking depth")
	// ErrModelList means the saved provider has no model list to ask.
	ErrModelList = errors.New("no model list for this provider")
)

// Legacy personal AI settings keep their pre-#960 behavior. The old
// user_settings table stays readable and writable through its existing API,
// but it is never a runtime fallback for global use cases. The compatibility
// table is deliberately limited to the five models and four levels that old
// releases validated; new global capability metadata does not silently widen
// old personal settings.
var allLegacyEfforts = []string{
	categorization.EffortNone, categorization.EffortLow, categorization.EffortMedium, categorization.EffortHigh,
}

var legacyReasoningModels = map[string]map[string][]string{
	"openai": {
		"gpt-6-luna":    allLegacyEfforts,
		"gpt-5.6-sol":   allLegacyEfforts,
		"gpt-5.6-terra": allLegacyEfforts,
		"gpt-5.6-luna":  allLegacyEfforts,
	},
	"claude": {
		"claude-haiku-5-5": allLegacyEfforts,
	},
}

func legacyReasoningEfforts(provider, model string) []string {
	return append([]string{}, legacyReasoningModels[provider][model]...)
}

func legacySupportsReasoningEffort(provider, model, effort string) bool {
	return slices.Contains(legacyReasoningModels[provider][model], effort)
}

// UserSettingsView is the redacted shape returned over the API. The API
// token is NEVER returned to the client — only a boolean flag — because
// exfiltrating a stored bearer token would defeat the encrypt-at-rest
// guarantee.
type UserSettingsView struct {
	UserID int64 `json:"user_id"`
	// PreferredProvider is the API protocol (claude | ollama | openai).
	PreferredProvider string  `json:"preferred_provider"`
	APIEndpoint       *string `json:"api_endpoint,omitempty"`
	APITokenSet       bool    `json:"api_token_set"`
	PreferredModel    *string `json:"preferred_model,omitempty"`
	// AutoPriceRefresh is the persistent opt-in for the scheduled price
	// refresh (#338 Phase 3, ADR-0014 §3). Default false.
	AutoPriceRefresh bool `json:"auto_price_refresh"`
	// AutoCategorize is the persistent opt-in for the daily AI transaction
	// categorization batch pass (#366, ADR-0022 §8). Default false.
	AutoCategorize bool `json:"auto_categorize"`
	// ReasoningEffort is the saved thinking depth; ReasoningEfforts lists
	// the depths the saved provider and model accept (empty: the model
	// keeps its own default and the setting is not sent) (#954).
	ReasoningEffort  string   `json:"reasoning_effort"`
	ReasoningEfforts []string `json:"reasoning_efforts"`
}

// UpdateUserSettingsInput is a sparse patch — only set fields apply. The
// Clear* flags disambiguate "leave alone" from "delete": sending
// `api_token=""` is rejected (empty tokens are useless); sending
// `clear_api_token=true` removes the stored ciphertext.
type UpdateUserSettingsInput struct {
	PreferredProvider     *string
	APIEndpoint           *string
	ClearAPIEndpoint      bool
	APIToken              *string
	ClearAPIToken         bool
	PreferredModel        *string
	ClearModel            bool
	AutoPriceRefresh      *bool
	ConfirmCategorization bool
	AutoCategorize        *bool
	ReasoningEffort       *string
}

// UserSettingsService owns user_settings CRUD + Claude-key encryption.
// It is the ONLY service with access to the Claude SecretBox — handlers
// and the AI service must go through here.
type UserSettingsService struct {
	repo repository.UserSettingsRepository
	box  *crypto.SecretBox
}

// NewUserSettingsService wires the service. The SecretBox is constructed
// once at boot from a SESSION_SECRET-derived key; see router.go for the
// derivation.
func NewUserSettingsService(repo repository.UserSettingsRepository, box *crypto.SecretBox) *UserSettingsService {
	return &UserSettingsService{repo: repo, box: box}
}

// Get returns the redacted view for an existing row, or a default row
// when the user has never saved settings. Auto-create-on-read keeps the
// API surface idempotent: GET is safe even on fresh accounts.
func (s *UserSettingsService) Get(ctx context.Context, userID int64) (*UserSettingsView, error) {
	row, err := s.fetchOrDefault(ctx, userID)
	if err != nil {
		return nil, err
	}
	return view(row), nil
}

// Peek reads the saved settings or their in-memory defaults without creating a row.
func (s *UserSettingsService) Peek(ctx context.Context, userID int64) (*UserSettingsView, error) {
	row, err := s.repo.Get(ctx, userID)
	if errors.Is(err, repository.ErrNotFound) {
		return &UserSettingsView{UserID: userID}, nil
	}
	if err != nil {
		return nil, err
	}
	// Debug/overview must never expose old AI endpoint paths, parameters,
	// model choices or token flags. AI settings are global now (#960).
	return &UserSettingsView{UserID: userID, AutoPriceRefresh: row.AutoPriceRefresh}, nil
}

// Update applies the sparse patch and returns the redacted view.
func (s *UserSettingsService) Update(ctx context.Context, userID int64, in UpdateUserSettingsInput) (*UserSettingsView, error) {
	row, err := s.fetchOrDefault(ctx, userID)
	if err != nil {
		return nil, err
	}

	if in.PreferredProvider != nil && strings.TrimSpace(*in.PreferredProvider) != row.PreferredProvider {
		row.APIEndpoint = nil
		row.PreferredModel = nil
		row.APITokenEnc = nil
		row.CategorizeSince = nil
	}
	if in.ClearAPIEndpoint || (in.APIEndpoint != nil && (strings.TrimSpace(*in.APIEndpoint) != value(row.APIEndpoint))) {
		row.APITokenEnc = nil
		row.CategorizeSince = nil
	}
	if in.ClearAPIToken || in.APIToken != nil || in.ClearModel || (in.PreferredModel != nil && (row.PreferredModel == nil || strings.TrimSpace(*in.PreferredModel) != *row.PreferredModel)) {
		row.CategorizeSince = nil
	}
	if in.ClearAPIToken {
		row.APITokenEnc = nil
	} else if in.APIToken != nil {
		key := strings.TrimSpace(*in.APIToken)
		if key == "" {
			return nil, errors.New("api_token must not be empty (use clear_api_token to delete)")
		}
		enc, err := s.box.Encrypt([]byte(key))
		if err != nil {
			return nil, fmt.Errorf("user_settings: encrypt api token: %w", err)
		}
		row.APITokenEnc = enc
	}

	if in.ClearAPIEndpoint {
		row.APIEndpoint = nil
	} else if in.APIEndpoint != nil {
		v := strings.TrimSpace(*in.APIEndpoint)
		if v == "" {
			row.APIEndpoint = nil
		} else {
			row.APIEndpoint = &v
		}
	}

	if in.PreferredProvider != nil {
		p := strings.TrimSpace(*in.PreferredProvider)
		if p != "claude" && p != "ollama" && p != "openai" {
			return nil, ErrInvalidProvider
		}
		row.PreferredProvider = p
	}

	if in.ClearModel {
		row.PreferredModel = nil
	} else if in.PreferredModel != nil {
		m := strings.TrimSpace(*in.PreferredModel)
		if m == "" {
			row.PreferredModel = nil
		} else {
			row.PreferredModel = &m
		}
	}

	if in.AutoPriceRefresh != nil {
		row.AutoPriceRefresh = *in.AutoPriceRefresh
	}

	// A depth the provider and model do not accept falls back to the
	// request every model got before the setting existed. Changing only
	// the depth keeps the categorization confirmation.
	if !legacySupportsReasoningEffort(row.PreferredProvider, value(row.PreferredModel), row.ReasoningEffort) {
		row.ReasoningEffort = categorization.EffortNone
	}
	if in.ReasoningEffort != nil {
		e := strings.TrimSpace(*in.ReasoningEffort)
		if !legacySupportsReasoningEffort(row.PreferredProvider, value(row.PreferredModel), e) {
			return nil, ErrReasoningEffort
		}
		row.ReasoningEffort = e
	}

	if in.AutoCategorize != nil {
		if !*in.AutoCategorize {
			row.CategorizeSince = nil
		} else {
			if !in.ConfirmCategorization || in.PreferredModel == nil || row.PreferredModel == nil || len(row.APITokenEnc) == 0 || (row.PreferredProvider != "claude" && row.PreferredProvider != "openai") {
				return nil, ErrCategorizationSettings
			}
			if row.CategorizeSince == nil {
				row.CategorizeSince = new(time.Now().UTC())
			}
		}
	}

	row.AutoCategorize = row.CategorizeSince != nil
	if err := s.repo.Upsert(ctx, row); err != nil {
		return nil, fmt.Errorf("user_settings: upsert: %w", err)
	}
	return view(row), nil
}

// Resolve is what the AI service / router uses to figure out which provider
// this user wants: the protocol, the model override (or empty), the endpoint
// (or empty → provider default), and the decrypted token (or empty).
//
// Callers fall back to env defaults when Token is empty AND Provider ==
// "claude" — keeps the local single-tenant deploy working without anyone
// visiting Settings.
type ResolvedProvider struct {
	ClassificationPrompt string `json:"-"` // per-request only, active Organize scans only
	// ScanAnalysis is true only for the owner's active Organize analysis;
	// daily processing and the fixed classification sample keep the legacy
	// request prompt and candidate shape.
	ScanAnalysis bool `json:"-"`
	Since        *time.Time
	Provider     string // "claude" | "ollama" | "openai"
	Model        string // "" → provider default
	Endpoint     string // "" → provider default
	Token        string // "" → env fallback (claude) or omitted bearer (openai)
	// Effort is the thinking depth to send, or "" when the model is not
	// known to accept one (#954).
	Effort string
	// Global configuration provenance (#960). Empty for legacy per-user
	// test doubles; populated for every runtime use-case resolution.
	Key          string
	ConnectionID int64
	Host         string
	Revision     int64
	ActiveSince  *time.Time
}

func (s *UserSettingsService) Resolve(ctx context.Context, userID int64) (*ResolvedProvider, error) {
	row, err := s.fetchOrDefault(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := &ResolvedProvider{
		Provider: row.PreferredProvider,
	}
	if row.AutoCategorize {
		out.Since = row.CategorizeSince
	}
	if row.PreferredModel != nil {
		out.Model = *row.PreferredModel
	}
	if row.APIEndpoint != nil {
		out.Endpoint = *row.APIEndpoint
	}
	if legacySupportsReasoningEffort(out.Provider, out.Model, row.ReasoningEffort) {
		out.Effort = row.ReasoningEffort
	}
	if len(row.APITokenEnc) > 0 {
		plain, err := s.box.Decrypt(row.APITokenEnc)
		if err != nil {
			return nil, fmt.Errorf("user_settings: decrypt api token: %w", err)
		}
		out.Token = string(plain)
	}
	return out, nil
}

func (s *UserSettingsService) fetchOrDefault(ctx context.Context, userID int64) (*model.UserSettings, error) {
	row, err := s.repo.Get(ctx, userID)
	if err == nil {
		return row, nil
	}
	if !errors.Is(err, repository.ErrNotFound) {
		return nil, fmt.Errorf("user_settings: get: %w", err)
	}
	row = &model.UserSettings{UserID: userID, PreferredProvider: "claude", ReasoningEffort: categorization.EffortNone}
	if err := s.repo.Upsert(ctx, row); err != nil {
		return nil, fmt.Errorf("user_settings: create: %w", err)
	}
	return row, nil
}

func view(s *model.UserSettings) *UserSettingsView {
	return &UserSettingsView{
		UserID:            s.UserID,
		PreferredProvider: s.PreferredProvider,
		APIEndpoint:       s.APIEndpoint,
		APITokenSet:       len(s.APITokenEnc) > 0,
		PreferredModel:    s.PreferredModel,
		AutoPriceRefresh:  s.AutoPriceRefresh,
		AutoCategorize:    s.AutoCategorize && s.CategorizeSince != nil,
		ReasoningEffort:   s.ReasoningEffort,
		ReasoningEfforts:  legacyReasoningEfforts(s.PreferredProvider, value(s.PreferredModel)),
	}
}
