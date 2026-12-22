package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// GlobalAISettingsHandler exposes the instance-wide, administrator-managed AI
// configuration (#960). The service checks the user's current admin flag.
type GlobalAISettingsHandler struct {
	svc *service.GlobalAISettingsService
}

func NewGlobalAISettingsHandler(s *service.GlobalAISettingsService) *GlobalAISettingsHandler {
	return &GlobalAISettingsHandler{svc: s}
}

func (h *GlobalAISettingsHandler) Register(g *gin.RouterGroup) {
	g.GET("/ai/settings", h.Get)
	g.POST("/ai/connections", h.CreateConnection)
	g.PATCH("/ai/connections/:id", h.UpdateConnection)
	g.DELETE("/ai/connections/:id", h.DeleteConnection)
	g.GET("/ai/connections/:id/models", h.ListModels)
	g.PUT("/ai/use-cases/:key", h.SaveUseCase)
	g.POST("/ai/use-cases/categorization/sample", h.SampleCategorization)
}

func (h *GlobalAISettingsHandler) respond(c *gin.Context, status int, data any, err error) {
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(status, gin.H{"data": data})
}

func invalidAIRequest(c *gin.Context) {
	c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
}

func (h *GlobalAISettingsHandler) Get(c *gin.Context) {
	v, err := h.svc.Get(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	h.respond(c, http.StatusOK, v, err)
}

func (h *GlobalAISettingsHandler) CreateConnection(c *gin.Context) {
	var req struct {
		Name     string `json:"name"`
		Protocol string `json:"protocol"`
		Endpoint string `json:"endpoint"`
		APIKey   string `json:"api_key"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		invalidAIRequest(c)
		return
	}
	v, err := h.svc.CreateConnection(c.Request.Context(), auth.MustUserID(c.Request.Context()), service.CreateAIConnectionInput{
		Name: req.Name, Protocol: req.Protocol, Endpoint: req.Endpoint, APIKey: req.APIKey,
	})
	h.respond(c, http.StatusCreated, v, err)
}

func (h *GlobalAISettingsHandler) UpdateConnection(c *gin.Context) {
	id, ok := aiConnectionID(c)
	if !ok {
		return
	}
	var req struct {
		Name     *string `json:"name"`
		APIKey   *string `json:"api_key"`
		Protocol *string `json:"protocol"`
		Endpoint *string `json:"endpoint"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		invalidAIRequest(c)
		return
	}
	if req.Protocol != nil || req.Endpoint != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Address and protocol are the connection identity. Add a new connection to change targets, then choose it for the use case.", "code": "AI_CONNECTION_TARGET_IMMUTABLE"})
		return
	}
	v, err := h.svc.UpdateConnection(c.Request.Context(), auth.MustUserID(c.Request.Context()), id,
		service.UpdateAIConnectionInput{Name: req.Name, APIKey: req.APIKey})
	h.respond(c, http.StatusOK, v, err)
}

func (h *GlobalAISettingsHandler) DeleteConnection(c *gin.Context) {
	id, ok := aiConnectionID(c)
	if !ok {
		return
	}
	if err := h.svc.DeleteConnection(c.Request.Context(), auth.MustUserID(c.Request.Context()), id); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func aiConnectionID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid connection id", "code": "INVALID_REQUEST"})
		return 0, false
	}
	return id, true
}

func (h *GlobalAISettingsHandler) ListModels(c *gin.Context) {
	id, ok := aiConnectionID(c)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	catalog, err := h.svc.ModelCatalog(ctx, auth.MustUserID(c.Request.Context()), id)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"models": catalog.Models, "capabilities": catalog.Capabilities}})
}

func (h *GlobalAISettingsHandler) SaveUseCase(c *gin.Context) {
	var req struct {
		ConnectionID *int64  `json:"connection_id"`
		Model        string  `json:"model"`
		Effort       *string `json:"effort"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		invalidAIRequest(c)
		return
	}
	v, err := h.svc.SaveUseCase(c.Request.Context(), auth.MustUserID(c.Request.Context()), c.Param("key"),
		service.SaveAIUseCaseInput{ConnectionID: req.ConnectionID, Model: req.Model, Effort: req.Effort})
	h.respond(c, http.StatusOK, v, err)
}

// SampleCategorization classifies one made-up merchant with the saved
// settings (#974). It takes no input, so no real data can be sent with it.
func (h *GlobalAISettingsHandler) SampleCategorization(c *gin.Context) {
	v, err := h.svc.PreviewCategorizationSample(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	h.respond(c, http.StatusOK, v, err)
}

// aiSettingsErrors maps the service's errors, whose texts are safe to show.
var aiSettingsErrors = []struct {
	err    error
	status int
	code   string
}{
	{service.ErrAIAdminRequired, http.StatusForbidden, "AI_ADMIN_REQUIRED"},
	{service.ErrAIConnectionNotFound, http.StatusNotFound, "AI_CONNECTION_NOT_FOUND"},
	{service.ErrAIConnectionInUse, http.StatusConflict, "AI_CONNECTION_IN_USE"},
	{service.ErrCategorizationSettings, http.StatusConflict, "ANALYSIS_SETTINGS"},
	{service.ErrAIModelListUnavailable, http.StatusBadGateway, "MODELS_UNAVAILABLE"},
	{service.ErrAISampleTimeout, http.StatusGatewayTimeout, "AI_SAMPLE_TIMEOUT"},
	{service.ErrAISampleInvalidResponse, http.StatusBadGateway, "AI_SAMPLE_INVALID_RESPONSE"},
	{service.ErrAISampleCancelled, http.StatusBadGateway, "AI_SAMPLE_CANCELLED"},
	{service.ErrAISampleFailed, http.StatusBadGateway, "AI_SAMPLE_FAILED"},
}

func (h *GlobalAISettingsHandler) writeError(c *gin.Context, err error) {
	for _, known := range aiSettingsErrors {
		if errors.Is(err, known.err) {
			c.JSON(known.status, gin.H{"error": err.Error(), "code": known.code})
			return
		}
	}
	var input service.AISettingsInputError
	if errors.As(err, &input) {
		c.JSON(http.StatusBadRequest, gin.H{"error": input.Error(), "code": "INVALID_REQUEST"})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": "Could not read or save AI settings.", "code": "INTERNAL"})
}
