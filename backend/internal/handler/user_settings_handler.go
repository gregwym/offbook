package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/apierror"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// UserSettingsHandler exposes per-user preferences. AI settings are
// instance-wide and live on GlobalAISettingsHandler.
type UserSettingsHandler struct {
	svc     *service.UserSettingsService
	reports *service.SavedReportService
}

func NewUserSettingsHandler(s *service.UserSettingsService) *UserSettingsHandler {
	return &UserSettingsHandler{svc: s}
}

// WithSavedReports includes the owner's saved reports in the settings view, so
// opening the app reads them together with the tab order in one request.
func (h *UserSettingsHandler) WithSavedReports(s *service.SavedReportService) *UserSettingsHandler {
	h.reports = s
	return h
}

func (h *UserSettingsHandler) Register(g *gin.RouterGroup) {
	g.GET("/me/settings", h.Get)
	g.PATCH("/me/settings", h.Update)
}

type userPreferencesView struct {
	UserID                    int64               `json:"user_id"`
	ClassificationPreferences string              `json:"classification_preferences"`
	LongTermTaxRate           *decimal.Decimal    `json:"long_term_tax_rate,omitempty"`
	ShortTermTaxRate          *decimal.Decimal    `json:"short_term_tax_rate,omitempty"`
	NavOrderPersonal          *[]string           `json:"nav_order_personal,omitempty"`
	NavOrderHousehold         *[]string           `json:"nav_order_household,omitempty"`
	SavedReports              []model.SavedReport `json:"saved_reports"`
}

// navOrderView reads the stored array; null or a missing value stays unset.
func navOrderView(raw json.RawMessage) *[]string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var order []string
	if err := json.Unmarshal(raw, &order); err != nil {
		return nil
	}
	if order == nil {
		order = []string{}
	}
	return &order
}

func (h *UserSettingsHandler) respond(c *gin.Context, s *model.UserSettings, err error) {
	if errors.Is(err, service.ErrInvalidTaxRate) {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_TAX_RATE"})
		return
	}
	if err != nil {
		apierror.Internal(c, err)
		return
	}
	saved := []model.SavedReport{}
	if h.reports != nil {
		saved, err = h.reports.List(c.Request.Context(), s.UserID)
		if err != nil {
			apierror.Internal(c, err)
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": userPreferencesView{
		UserID: s.UserID, ClassificationPreferences: s.ClassificationPreferences,
		LongTermTaxRate: s.LongTermTaxRate, ShortTermTaxRate: s.ShortTermTaxRate,
		NavOrderPersonal: navOrderView(s.NavOrderPersonal), NavOrderHousehold: navOrderView(s.NavOrderHousehold),
		SavedReports: saved,
	}})
}

func (h *UserSettingsHandler) Get(c *gin.Context) {
	s, err := h.svc.Get(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	h.respond(c, s, err)
}

// Update changes the preferences the request names and leaves the others.
func (h *UserSettingsHandler) Update(c *gin.Context) {
	var body service.UserSettingsChange
	if err := c.ShouldBindJSON(&body); err != nil || body.Empty() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
		return
	}
	s, err := h.svc.Update(c.Request.Context(), auth.MustUserID(c.Request.Context()), body)
	h.respond(c, s, err)
}
