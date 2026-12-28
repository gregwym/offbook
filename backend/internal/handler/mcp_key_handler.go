package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// MCPKeyHandler lists, creates and revokes the keys AI clients connect with.
type MCPKeyHandler struct {
	keys *auth.MCPKeyService
}

func NewMCPKeyHandler(keys *auth.MCPKeyService) *MCPKeyHandler {
	return &MCPKeyHandler{keys: keys}
}

func (h *MCPKeyHandler) Register(g *gin.RouterGroup) {
	key := g.Group("/me")
	key.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") })
	key.GET("/mcp-keys", h.list)
	key.POST("/mcp-keys", h.create)
	key.DELETE("/mcp-keys/:id", h.revoke)
}

func (h *MCPKeyHandler) list(c *gin.Context) {
	ctx := c.Request.Context()
	keys, err := h.keys.List(ctx, auth.MustUserID(ctx))
	if err != nil {
		h.fail(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": keys, "total": len(keys)})
}

func (h *MCPKeyHandler) create(c *gin.Context) {
	ctx := c.Request.Context()
	var req struct {
		Name string `json:"name"`
	}
	// A form on another site cannot send this type.
	if c.ContentType() != "application/json" || c.ShouldBindJSON(&req) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "A JSON request is required.", "code": "INVALID_REQUEST"})
		return
	}
	secret, key, err := h.keys.Create(ctx, auth.MustUserID(ctx), req.Name)
	if err != nil {
		h.fail(c)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": struct {
		model.MCPKey
		Key string `json:"key"`
	}{key, secret}})
}

func (h *MCPKeyHandler) revoke(c *gin.Context) {
	ctx := c.Request.Context()
	id, ok := parseID(c)
	if !ok {
		return
	}
	err := h.keys.Revoke(ctx, auth.MustUserID(ctx), id)
	if errors.Is(err, repository.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "This key no longer exists.", "code": "MCP_KEY_NOT_FOUND"})
		return
	}
	if err != nil {
		h.fail(c)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *MCPKeyHandler) fail(c *gin.Context) {
	c.JSON(http.StatusInternalServerError, gin.H{"error": "Could not update or read the MCP keys."})
}
