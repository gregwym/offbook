package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// UserSettingsHandler exposes the remaining per-user preferences (price
// refresh). AI settings are instance-wide since #960 and live on
// GlobalAISettingsHandler; legacy AI writes are refused so old clients refresh.
type UserSettingsHandler struct {
	svc    *service.UserSettingsService
	models ModelLister
}

// ModelLister is kept as a small interface for service-level tests. Runtime
// model lists are now scoped to an administrator-chosen global connection.
type ModelLister interface {
	Models(ctx context.Context, userID int64) ([]string, error)
}

func (h *UserSettingsHandler) WithModels(m ModelLister) *UserSettingsHandler {
	h.models = m
	return h
}

func NewUserSettingsHandler(s *service.UserSettingsService) *UserSettingsHandler {
	return &UserSettingsHandler{svc: s}
}

func (h *UserSettingsHandler) Register(g *gin.RouterGroup) {
	g.GET("/me/settings", h.Get)
	g.PATCH("/me/settings", h.Update)
}

type userPreferencesView struct {
	UserID           int64 `json:"user_id"`
	AutoPriceRefresh bool  `json:"auto_price_refresh"`
}

func (h *UserSettingsHandler) preferences(c *gin.Context, v *service.UserSettingsView) {
	if v == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read settings", "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": userPreferencesView{UserID: v.UserID, AutoPriceRefresh: v.AutoPriceRefresh}})
}

func (h *UserSettingsHandler) Get(c *gin.Context) {
	v, err := h.svc.Get(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read settings", "code": "INTERNAL"})
		return
	}
	h.preferences(c, v)
}

var legacyAISettingsKeys = map[string]bool{
	"preferred_provider": true, "api_endpoint": true, "clear_api_endpoint": true,
	"api_token": true, "clear_api_token": true, "preferred_model": true,
	"clear_preferred_model": true, "auto_categorize": true,
	"confirm_categorization": true, "reasoning_effort": true,
}

func (h *UserSettingsHandler) Update(c *gin.Context) {
	var body map[string]json.RawMessage
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
		return
	}
	var autoPrice *bool
	for key, raw := range body {
		if legacyAISettingsKeys[key] {
			c.JSON(http.StatusConflict, gin.H{
				"error": "AI settings are now managed globally. Refresh the page; nothing was saved.",
				"code":  "SETTINGS_REFRESH_REQUIRED",
			})
			return
		}
		if key != "auto_price_refresh" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
			return
		}
		var b bool
		if err := json.Unmarshal(raw, &b); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
			return
		}
		autoPrice = &b
	}
	if autoPrice == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "nothing to update", "code": "INVALID_REQUEST"})
		return
	}
	v, err := h.svc.Update(c.Request.Context(), auth.MustUserID(c.Request.Context()), service.UpdateUserSettingsInput{AutoPriceRefresh: autoPrice})
	if err != nil {
		if errors.Is(err, service.ErrCategorizationSettings) || errors.Is(err, service.ErrInvalidProvider) || errors.Is(err, service.ErrReasoningEffort) {
			c.JSON(http.StatusConflict, gin.H{"error": "AI settings are now managed globally. Refresh the page; nothing was saved.", "code": "SETTINGS_REFRESH_REQUIRED"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save settings", "code": "INTERNAL"})
		return
	}
	h.preferences(c, v)
}

// Models is retained for direct handler unit coverage of the old interface;
// it is no longer registered anywhere.
func (h *UserSettingsHandler) Models(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	var ids []string
	err := service.ErrModelList
	if h.models != nil {
		ids, err = h.models.Models(ctx, auth.MustUserID(ctx))
	}
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "could not load the model list from the provider", "code": "MODELS_UNAVAILABLE"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"models": ids}})
}
