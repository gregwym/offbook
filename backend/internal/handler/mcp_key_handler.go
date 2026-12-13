package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/model"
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
	g.GET("/me/mcp-debug-key", h.userStatus(model.MCPDebug))
	g.PUT("/me/mcp-debug-key", h.issueUserKey(model.MCPDebug))
	g.DELETE("/me/mcp-debug-key", h.revokeUserKey(model.MCPDebug))
	g.GET("/me/mcp-unified-key", h.userStatus(model.MCPUnified))
	g.PUT("/me/mcp-unified-key", h.issueUserKey(model.MCPUnified))
	g.DELETE("/me/mcp-unified-key", h.revokeUserKey(model.MCPUnified))
}

func (h *MCPKeyHandler) userStatus(kind model.MCPKeyKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		c.Header("Cache-Control", "no-store")
		active, err := h.keys.UserKeyStatus(ctx, kind, auth.MustUserID(ctx))
		if err != nil {
			h.writeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"active": active}})
	}
}

func (h *MCPKeyHandler) issueUserKey(kind model.MCPKeyKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		c.Header("Cache-Control", "no-store")
		if c.ContentType() != "application/json" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "A JSON request is required.", "code": "INVALID_REQUEST"})
			return
		}
		key, err := h.keys.IssueUserKey(ctx, kind, auth.MustUserID(ctx))
		if err != nil {
			h.writeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"key": key}})
	}
}

func (h *MCPKeyHandler) revokeUserKey(kind model.MCPKeyKind) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := c.Request.Context()
		c.Header("Cache-Control", "no-store")
		if err := h.keys.RevokeUserKey(ctx, kind, auth.MustUserID(ctx)); err != nil {
			h.writeError(c, err)
			return
		}
		c.Status(http.StatusNoContent)
	}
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
