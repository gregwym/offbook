package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service/auth"
)

type MCPKeyHandler struct {
	keys *auth.MCPKeyService
}

func NewMCPKeyHandler(keys *auth.MCPKeyService) *MCPKeyHandler {
	return &MCPKeyHandler{keys: keys}
}

func (h *MCPKeyHandler) Register(g *gin.RouterGroup) {
	g.GET("/me/mcp-key", h.status)
	g.PUT("/me/mcp-key", h.issue)
	g.DELETE("/me/mcp-key", h.revoke)
	g.GET("/me/mcp-debug-key", h.debugStatus)
	g.PUT("/me/mcp-debug-key", h.issueDebug)
	g.DELETE("/me/mcp-debug-key", h.revokeDebug)
}

func (h *MCPKeyHandler) debugStatus(c *gin.Context) {
	ctx := c.Request.Context()
	c.Header("Cache-Control", "no-store")
	active, err := h.keys.DebugStatus(ctx, auth.MustUserID(ctx))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"active": active}})
}

func (h *MCPKeyHandler) issueDebug(c *gin.Context) {
	ctx := c.Request.Context()
	c.Header("Cache-Control", "no-store")
	if c.ContentType() != "application/json" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "A JSON request is required.", "code": "INVALID_REQUEST"})
		return
	}
	key, err := h.keys.IssueDebug(ctx, auth.MustUserID(ctx))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"key": key}})
}

func (h *MCPKeyHandler) revokeDebug(c *gin.Context) {
	ctx := c.Request.Context()
	c.Header("Cache-Control", "no-store")
	if err := h.keys.RevokeDebug(ctx, auth.MustUserID(ctx)); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *MCPKeyHandler) status(c *gin.Context) {
	ctx := c.Request.Context()
	c.Header("Cache-Control", "no-store")
	scope, err := h.keys.Status(ctx, auth.MustUserID(ctx))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"scope": scope}})
}

func (h *MCPKeyHandler) issue(c *gin.Context) {
	ctx := c.Request.Context()
	c.Header("Cache-Control", "no-store")
	var in struct {
		Scope string `json:"scope"`
	}
	if c.ContentType() != "application/json" || c.ShouldBindJSON(&in) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Select a book for the read key."})
		return
	}
	key, err := h.keys.Issue(ctx, auth.MustUserID(ctx), in.Scope)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"key": key, "scope": in.Scope}})
}

func (h *MCPKeyHandler) revoke(c *gin.Context) {
	ctx := c.Request.Context()
	c.Header("Cache-Control", "no-store")
	if err := h.keys.Revoke(ctx, auth.MustUserID(ctx)); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *MCPKeyHandler) writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, auth.ErrInvalidScope):
		c.JSON(http.StatusBadRequest, gin.H{"error": "Select a personal or household book."})
	case errors.Is(err, auth.ErrMCPHouseholdUnavailable):
		c.JSON(http.StatusForbidden, gin.H{"error": "Join a household before creating a key for it."})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "Could not update or read the MCP key."})
	}
}
