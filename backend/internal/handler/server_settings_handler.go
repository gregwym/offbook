package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/apierror"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// ServerSettingsHandler exposes the settings of the whole server. The service
// checks the user's current admin flag.
type ServerSettingsHandler struct {
	svc *service.ServerSettingsService
}

func NewServerSettingsHandler(s *service.ServerSettingsService) *ServerSettingsHandler {
	return &ServerSettingsHandler{svc: s}
}

func (h *ServerSettingsHandler) Register(g *gin.RouterGroup) {
	g.GET("/server/settings", h.Get)
	g.PATCH("/server/settings", h.Update)
}

func (h *ServerSettingsHandler) respond(c *gin.Context, s *service.ServerSettings, err error) {
	switch {
	case errors.Is(err, service.ErrServerSettingsAdminRequired):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error(), "code": "ADMIN_REQUIRED"})
	case errors.Is(err, service.ErrInvalidSignupMode):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_SIGNUP_MODE"})
	case err != nil:
		apierror.Internal(c, err)
	default:
		c.JSON(http.StatusOK, gin.H{"data": s})
	}
}

func (h *ServerSettingsHandler) Get(c *gin.Context) {
	s, err := h.svc.Get(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	h.respond(c, s, err)
}

// Update changes the settings the request names and leaves the others.
func (h *ServerSettingsHandler) Update(c *gin.Context) {
	var body service.ServerSettingsChange
	if err := c.ShouldBindJSON(&body); err != nil || body == (service.ServerSettingsChange{}) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
		return
	}
	s, err := h.svc.Update(c.Request.Context(), auth.MustUserID(c.Request.Context()), body)
	h.respond(c, s, err)
}
