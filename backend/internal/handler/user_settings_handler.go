package handler

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// UserSettingsHandler exposes the per-user AI settings surface.
type UserSettingsHandler struct {
	svc    *service.UserSettingsService
	models ModelLister
}

// ModelLister asks the saved provider which models the saved token can use
// (#954). The token stays on the server.
type ModelLister interface {
	Models(ctx context.Context, userID int64) ([]string, error)
}

// WithModels enables GET /me/settings/models.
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
	g.GET("/me/settings/models", h.Models)
}

// Models lists the provider's models for the picker. Any failure (no
// token, a proxy without the list endpoint, a timeout) is one code; the
// page then keeps the free-text field.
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

func (h *UserSettingsHandler) Get(c *gin.Context) {
	v, err := h.svc.Get(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

type updateUserSettingsRequest struct {
	PreferredProvider     *string `json:"preferred_provider"`
	APIEndpoint           *string `json:"api_endpoint"`
	ClearAPIEndpoint      bool    `json:"clear_api_endpoint"`
	APIToken              *string `json:"api_token"`
	ClearAPIToken         bool    `json:"clear_api_token"`
	PreferredModel        *string `json:"preferred_model"`
	ClearModel            bool    `json:"clear_preferred_model"`
	AutoPriceRefresh      *bool   `json:"auto_price_refresh"`
	ConfirmCategorization bool    `json:"confirm_categorization"`
	AutoCategorize        *bool   `json:"auto_categorize"`
	ReasoningEffort       *string `json:"reasoning_effort"`
}

func (h *UserSettingsHandler) Update(c *gin.Context) {
	var req updateUserSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	v, err := h.svc.Update(c.Request.Context(), auth.MustUserID(c.Request.Context()), service.UpdateUserSettingsInput{
		PreferredProvider:     req.PreferredProvider,
		APIEndpoint:           req.APIEndpoint,
		ClearAPIEndpoint:      req.ClearAPIEndpoint,
		APIToken:              req.APIToken,
		ClearAPIToken:         req.ClearAPIToken,
		PreferredModel:        req.PreferredModel,
		ClearModel:            req.ClearModel,
		AutoPriceRefresh:      req.AutoPriceRefresh,
		AutoCategorize:        req.AutoCategorize,
		ConfirmCategorization: req.ConfirmCategorization,
		ReasoningEffort:       req.ReasoningEffort,
	})
	if err != nil {
		switch {
		case errors.Is(err, service.ErrCategorizationSettings), errors.Is(err, service.ErrReasoningEffort):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		case errors.Is(err, service.ErrInvalidProvider):
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_PROVIDER"})
		default:
			// Empty-token-with-no-clear-flag and similar validation hits the
			// generic 400 path; the message is human-readable.
			if err.Error() == "api_token must not be empty (use clear_api_token to delete)" {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
				return
			}
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		}
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}
