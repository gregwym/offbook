package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

type CategoryHandler struct {
	svc *service.CategoryService
}

func NewCategoryHandler(s *service.CategoryService) *CategoryHandler {
	return &CategoryHandler{svc: s}
}

func (h *CategoryHandler) Register(g *gin.RouterGroup) {
	g.GET("/categories", h.List)
	g.POST("/categories", h.Create)
	g.PATCH("/categories/:id", h.Rename)
	g.GET("/categories/:id/usage", h.Usage)
	g.DELETE("/categories/:id", h.Delete)
}

func (h *CategoryHandler) List(c *gin.Context) {
	uid := auth.MustUserID(c.Request.Context())
	cats, err := h.svc.List(c.Request.Context(), uid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": cats, "total": int64(len(cats))})
}

// Create handles POST /categories (#573). Body: {"name", "parent_id"?}.
func (h *CategoryHandler) Create(c *gin.Context) {
	var req struct {
		Name     string `json:"name"`
		ParentID *int64 `json:"parent_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	cat, err := h.svc.Create(c.Request.Context(), auth.MustUserID(c.Request.Context()), service.CreateCategoryInput{
		Name: req.Name, ParentID: req.ParentID,
	})
	if err != nil {
		writeCategoryError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": cat})
}

// Rename handles PATCH /categories/:id: rename, move and/or restyle a shared
// category. Body: {"name"?: string, "parent_id"?: number|null, "icon"?: string|null,
// "color"?: string|null}. Omitted fields leave the category's current values
// alone; null parent_id moves it to the top level; null or "" icon/color
// clears the choice back to the default Tag / stable ID color.
func (h *CategoryHandler) Rename(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id", "code": "INVALID_ID"})
		return
	}
	var req struct {
		Name     *string         `json:"name"`
		ParentID json.RawMessage `json:"parent_id"`
		Icon     json.RawMessage `json:"icon"`
		Color    json.RawMessage `json:"color"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	in := service.UpdateCategoryInput{Name: req.Name}
	if len(req.ParentID) > 0 {
		in.SetParent = true
		raw := strings.TrimSpace(string(req.ParentID))
		if raw != "null" {
			var parentID int64
			if err := json.Unmarshal(req.ParentID, &parentID); err != nil || parentID <= 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "parent_id must be a positive id or null", "code": "INVALID_PARENT"})
				return
			}
			in.ParentID = &parentID
		}
	}
	if len(req.Icon) > 0 {
		in.SetIcon = true
		if raw := strings.TrimSpace(string(req.Icon)); raw != "null" {
			var icon string
			if err := json.Unmarshal(req.Icon, &icon); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "icon must be a built-in icon id or null", "code": "INVALID_ICON"})
				return
			}
			in.Icon = &icon
		}
	}
	if len(req.Color) > 0 {
		in.SetColor = true
		if raw := strings.TrimSpace(string(req.Color)); raw != "null" {
			var color string
			if err := json.Unmarshal(req.Color, &color); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "color must be a #RRGGBB hex color or null", "code": "INVALID_COLOR"})
				return
			}
			in.Color = &color
		}
	}
	if in.Name == nil && !in.SetParent && !in.SetIcon && !in.SetColor {
		c.JSON(http.StatusBadRequest, gin.H{"error": "provide name, parent_id, icon or color", "code": "INVALID_REQUEST"})
		return
	}
	cat, err := h.svc.Update(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, in)
	if err != nil {
		writeCategoryError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": cat})
}

// Usage handles GET /categories/:id/usage (#575): what deleting or merging
// the category would move.
func (h *CategoryHandler) Usage(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id", "code": "INVALID_ID"})
		return
	}
	u, err := h.svc.Usage(c.Request.Context(), auth.MustUserID(c.Request.Context()), id)
	if err != nil {
		writeCategoryError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": u})
}

// Delete handles DELETE /categories/:id?replace_with=<id|none> (#575). The
// replacement is required so nothing is moved to Uncategorized by accident;
// a category id there merges this category into it.
func (h *CategoryHandler) Delete(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid id", "code": "INVALID_ID"})
		return
	}
	var replaceWith *int64
	switch raw := c.Query("replace_with"); raw {
	case "":
		c.JSON(http.StatusBadRequest, gin.H{"error": "replace_with is required: a category id, or none for Uncategorized", "code": "INVALID_REPLACEMENT"})
		return
	case "none":
	default:
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "replace_with must be a category id or none", "code": "INVALID_REPLACEMENT"})
			return
		}
		replaceWith = &v
	}
	moved, err := h.svc.Delete(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, replaceWith)
	if err != nil {
		writeCategoryError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": moved})
}

func writeCategoryError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidCategoryName):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_NAME"})
	case errors.Is(err, service.ErrInvalidParent):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_PARENT"})
	case errors.Is(err, service.ErrCategoryNameTaken):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "CATEGORY_NAME_TAKEN"})
	case errors.Is(err, service.ErrInvalidReplacement):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REPLACEMENT"})
	case errors.Is(err, service.ErrInvalidCategoryIcon):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_ICON"})
	case errors.Is(err, service.ErrInvalidCategoryColor):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_COLOR"})
	case errors.Is(err, service.ErrCategoryAdminRequired):
		c.JSON(http.StatusForbidden, gin.H{"error": "Only an instance administrator can manage categories.", "code": "CATEGORY_ADMIN_REQUIRED"})
	case errors.Is(err, service.ErrCategoryRoleProtected):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "CATEGORY_ROLE_PROTECTED"})
	case errors.Is(err, service.ErrCategoryNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "CATEGORY_NOT_FOUND"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
	}
}
