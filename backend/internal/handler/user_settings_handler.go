package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// UserSettingsHandler exposes per-user preferences. AI settings are
// instance-wide and live on GlobalAISettingsHandler.
type UserSettingsHandler struct {
	svc *service.UserSettingsService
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

func (h *UserSettingsHandler) respond(c *gin.Context, s *model.UserSettings, err error) {
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read or save settings", "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": userPreferencesView{UserID: s.UserID, AutoPriceRefresh: s.AutoPriceRefresh}})
}

func (h *UserSettingsHandler) Get(c *gin.Context) {
	s, err := h.svc.Get(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	h.respond(c, s, err)
}

func (h *UserSettingsHandler) Update(c *gin.Context) {
	var body struct {
		AutoPriceRefresh *bool `json:"auto_price_refresh"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.AutoPriceRefresh == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
		return
	}
	s, err := h.svc.SetAutoPriceRefresh(c.Request.Context(), auth.MustUserID(c.Request.Context()), *body.AutoPriceRefresh)
	h.respond(c, s, err)
}
