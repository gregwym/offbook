package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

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
	UserID                    int64            `json:"user_id"`
	AutoPriceRefresh          bool             `json:"auto_price_refresh"`
	ClassificationPreferences string           `json:"classification_preferences"`
	LongTermTaxRate           *decimal.Decimal `json:"long_term_tax_rate,omitempty"`
	ShortTermTaxRate          *decimal.Decimal `json:"short_term_tax_rate,omitempty"`
}

func (h *UserSettingsHandler) respond(c *gin.Context, s *model.UserSettings, err error) {
	if errors.Is(err, service.ErrInvalidTaxRate) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_TAX_RATE"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not read or save settings", "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": userPreferencesView{
		UserID: s.UserID, AutoPriceRefresh: s.AutoPriceRefresh, ClassificationPreferences: s.ClassificationPreferences,
		LongTermTaxRate: s.LongTermTaxRate, ShortTermTaxRate: s.ShortTermTaxRate,
	}})
}

func (h *UserSettingsHandler) Get(c *gin.Context) {
	s, err := h.svc.Get(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	h.respond(c, s, err)
}

// Update changes the preferences the request names and leaves the others.
func (h *UserSettingsHandler) Update(c *gin.Context) {
	var body service.UserSettingsChange
	if err := c.ShouldBindJSON(&body); err != nil || body == (service.UserSettingsChange{}) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
		return
	}
	s, err := h.svc.Update(c.Request.Context(), auth.MustUserID(c.Request.Context()), body)
	h.respond(c, s, err)
}
