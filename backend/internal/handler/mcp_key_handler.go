package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// MCPKeyHandler creates and removes the key an AI client connects with.
type MCPKeyHandler struct {
	keys *auth.MCPKeyService
}

func NewMCPKeyHandler(keys *auth.MCPKeyService) *MCPKeyHandler {
	return &MCPKeyHandler{keys: keys}
}

func (h *MCPKeyHandler) Register(g *gin.RouterGroup) {
	key := g.Group("/me")
	key.Use(func(c *gin.Context) { c.Header("Cache-Control", "no-store") })
	key.GET("/mcp-key", h.status)
	key.PUT("/mcp-key", h.issue)
	key.DELETE("/mcp-key", h.revoke)
}

func (h *MCPKeyHandler) status(c *gin.Context) {
	ctx := c.Request.Context()
	active, err := h.keys.Active(ctx, auth.MustUserID(ctx))
	if err != nil {
		h.fail(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"active": active}})
}

func (h *MCPKeyHandler) issue(c *gin.Context) {
	ctx := c.Request.Context()
	// A form on another site cannot send this type.
	if c.ContentType() != "application/json" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "A JSON request is required.", "code": "INVALID_REQUEST"})
		return
	}
	key, err := h.keys.Issue(ctx, auth.MustUserID(ctx))
	if err != nil {
		h.fail(c)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"key": key}})
}

func (h *MCPKeyHandler) revoke(c *gin.Context) {
	ctx := c.Request.Context()
	if err := h.keys.Revoke(ctx, auth.MustUserID(ctx)); err != nil {
		h.fail(c)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *MCPKeyHandler) fail(c *gin.Context) {
	c.JSON(http.StatusInternalServerError, gin.H{"error": "Could not update or read the MCP key."})
}
