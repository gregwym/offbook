package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// GlobalAISettingsHandler exposes the instance-wide, administrator-managed AI
// configuration (#960). Authorization is checked in the service from the
// session user's current IsAdmin value.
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

func (h *GlobalAISettingsHandler) Get(c *gin.Context) {
	v, err := h.svc.Get(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

type createAIConnectionRequest struct {
	Name           string `json:"name"`
	Protocol       string `json:"protocol"`
	Endpoint       string `json:"endpoint"`
	APIKey         string `json:"api_key"`
	AdoptExisting  bool   `json:"adopt_existing"`
	Confirm        bool   `json:"confirm"`
	PreviewVersion string `json:"preview_version"`
}

func (h *GlobalAISettingsHandler) CreateConnection(c *gin.Context) {
	var req createAIConnectionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
		return
	}
	uid := auth.MustUserID(c.Request.Context())
	if req.AdoptExisting {
		v, err := h.svc.AdoptLegacy(c.Request.Context(), uid, service.AdoptLegacyInput{Confirm: req.Confirm, PreviewVersion: req.PreviewVersion})
		if err != nil {
			h.writeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": v})
		return
	}
	v, err := h.svc.CreateConnection(c.Request.Context(), uid, service.CreateAIConnectionInput{
		Name: req.Name, Protocol: req.Protocol, Endpoint: req.Endpoint, APIKey: req.APIKey,
	})
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": v})
}

type updateAIConnectionRequest struct {
	Name             *string `json:"name"`
	APIKey           *string `json:"api_key"`
	Protocol         *string `json:"protocol"`
	Endpoint         *string `json:"endpoint"`
	Revision         int64   `json:"revision"`
	ExpectedRevision int64   `json:"expected_revision"`
	ConfirmAffected  bool    `json:"confirm_affected"`
}

func (h *GlobalAISettingsHandler) UpdateConnection(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid connection id", "code": "INVALID_REQUEST"})
		return
	}
	var req updateAIConnectionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
		return
	}
	if req.Protocol != nil || req.Endpoint != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Address and protocol are the connection identity. Add a new connection to change targets, then bind it to the use case.", "code": "AI_CONNECTION_TARGET_IMMUTABLE"})
		return
	}
	rev := req.Revision
	if req.ExpectedRevision != 0 {
		rev = req.ExpectedRevision
	}
	v, err := h.svc.UpdateConnection(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, service.UpdateAIConnectionInput{
		Name: req.Name, APIKey: req.APIKey, ExpectedRevision: rev, ConfirmAffected: req.ConfirmAffected,
	})
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

func (h *GlobalAISettingsHandler) DeleteConnection(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid connection id", "code": "INVALID_REQUEST"})
		return
	}
	if err := h.svc.DeleteConnection(c.Request.Context(), auth.MustUserID(c.Request.Context()), id); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *GlobalAISettingsHandler) ListModels(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid connection id", "code": "INVALID_REQUEST"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	protocol, endpoint, token, err := h.svc.ConnectionForModelList(ctx, auth.MustUserID(c.Request.Context()), id)
	if err != nil {
		h.writeError(c, err)
		return
	}
	var ids []string
	switch protocol {
	case "openai":
		ids, err = ai.NewOpenAIProvider(ai.OpenAIConfig{APIKey: token, BaseURL: endpoint}).Models(ctx)
	case "claude":
		p, cerr := ai.NewClaudeProvider(ai.ClaudeConfig{APIKey: token, Endpoint: endpoint})
		if cerr != nil {
			err = service.ErrAIModelListUnavailable
			break
		}
		ids, err = p.Models(ctx)
	case "ollama":
		ids, err = ai.NewOllamaProvider(ai.OllamaConfig{BaseURL: endpoint}).Models(ctx)
	default:
		err = service.ErrAIModelListUnavailable
	}
	if err != nil {
		h.writeError(c, service.ErrAIModelListUnavailable)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"models": ids}})
}

type saveAIUseCaseRequest struct {
	ConnectionID          *int64  `json:"connection_id"`
	Model                 string  `json:"model"`
	Effort                *string `json:"effort"`
	Revision              int64   `json:"revision"`
	ExpectedRevision      int64   `json:"expected_revision"`
	ExpectedConfigVersion string  `json:"config_version"`
	Confirm               bool    `json:"confirm"`
}

func (h *GlobalAISettingsHandler) SaveUseCase(c *gin.Context) {
	var req saveAIUseCaseRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
		return
	}
	rev := req.Revision
	if req.ExpectedRevision != 0 {
		rev = req.ExpectedRevision
	}
	v, err := h.svc.SaveUseCase(c.Request.Context(), auth.MustUserID(c.Request.Context()), c.Param("key"), service.SaveAIUseCaseInput{
		ConnectionID: req.ConnectionID, Model: req.Model, Effort: req.Effort,
		ExpectedRevision: rev, ExpectedConfigVersion: req.ExpectedConfigVersion, Confirm: req.Confirm,
	})
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

type sampleCategorizationRequest struct {
	Confirm       bool   `json:"confirm"`
	ConfigVersion string `json:"config_version"`
}

// SampleCategorization runs the single fixed classification preview (#974).
// The body accepts only confirm and config_version; any extra field or
// trailing data is rejected before the service is called.
func (h *GlobalAISettingsHandler) SampleCategorization(c *gin.Context) {
	var req sampleCategorizationRequest
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
		return
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
		return
	}
	v, err := h.svc.PreviewCategorizationSample(c.Request.Context(), auth.MustUserID(c.Request.Context()), service.AIClassificationSampleInput{
		Confirm: req.Confirm, ExpectedConfigVersion: req.ConfigVersion,
	})
	if err != nil {
		h.writeSampleError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

func (h *GlobalAISettingsHandler) writeSampleError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrAIAdminRequired):
		c.JSON(http.StatusForbidden, gin.H{"error": "Only an instance administrator can manage AI settings.", "code": "AI_ADMIN_REQUIRED"})
	case errors.Is(err, service.ErrAIRevisionConflict):
		c.JSON(http.StatusConflict, gin.H{"error": "AI settings changed. Refresh and try again.", "code": "AI_SETTINGS_CHANGED"})
	case errors.Is(err, service.ErrAISampleConfirmRequired):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "AI_SAMPLE_CONFIRM_REQUIRED"})
	case errors.Is(err, service.ErrAISampleBusy):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "AI_SAMPLE_BUSY"})
	case errors.Is(err, service.ErrAISampleUnavailable):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "AI_SAMPLE_UNAVAILABLE"})
	case errors.Is(err, service.ErrAISamplePricingUnavailable):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "AI_SAMPLE_UNPRICED"})
	case errors.Is(err, service.ErrAISampleBudgetExceeded):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "AI_SAMPLE_OVER_BUDGET"})
	case errors.Is(err, service.ErrAISampleTimeout):
		c.JSON(http.StatusGatewayTimeout, gin.H{"error": err.Error(), "code": "AI_SAMPLE_TIMEOUT"})
	case errors.Is(err, service.ErrAISampleInvalidResponse):
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "code": "AI_SAMPLE_INVALID_RESPONSE"})
	case errors.Is(err, service.ErrAISampleCancelled):
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "code": "AI_SAMPLE_CANCELLED"})
	case errors.Is(err, service.ErrAISamplePossiblyCharged):
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "code": "AI_SAMPLE_FAILED"})
	default:
		// Never echo database, provider or request details.
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Could not run the test classification.", "code": "INTERNAL"})
	}
}

func (h *GlobalAISettingsHandler) writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrAIAdminRequired):
		c.JSON(http.StatusForbidden, gin.H{"error": "Only an instance administrator can manage AI settings.", "code": "AI_ADMIN_REQUIRED"})
	case errors.Is(err, service.ErrAIConnectionNotFound), errors.Is(err, service.ErrAIAdoptionUnavailable):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "AI_CONNECTION_NOT_FOUND"})
	case errors.Is(err, service.ErrAIRevisionConflict):
		c.JSON(http.StatusConflict, gin.H{"error": "AI settings changed. Refresh and try again.", "code": "AI_SETTINGS_CHANGED"})
	case errors.Is(err, service.ErrAIConnectionInUse):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "AI_CONNECTION_IN_USE"})
	case errors.Is(err, service.ErrAIKeyNeedsConfirm):
		// The wrapped error lists affected fixed use-case keys, never a key.
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "AI_KEY_REPLACEMENT_CONFIRM"})
	case errors.Is(err, service.ErrAIModelListUnavailable):
		c.JSON(http.StatusBadGateway, gin.H{"error": "Could not load the model list from this connection. You can type a model ID instead.", "code": "MODELS_UNAVAILABLE"})
	case errors.Is(err, service.ErrAIUseCaseInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_USE_CASE"})
	case errors.Is(err, service.ErrReasoningEffort):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REASONING_EFFORT"})
	case errors.Is(err, service.ErrAIConnectionInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_CONNECTION"})
	default:
		// Validation text from this service is intentionally safe to show;
		// never include database/provider details.
		if isSafeAISettingsError(err) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Could not save AI settings.", "code": "INTERNAL"})
	}
}

func isSafeAISettingsError(err error) bool {
	msg := err.Error()
	switch msg {
	case "a Claude connection needs an API key",
		"an official OpenAI connection needs an API key",
		"confirm the instance-wide categorization scope before enabling or changing its target",
		"explicit confirmation of the shown destination and use cases is required":
		return true
	}
	return false
}
