package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/records"
)

// ChangeHandler undoes what one action changed (ADR 0042).
type ChangeHandler struct {
	changes *records.Service
}

func NewChangeHandler(changes *records.Service) *ChangeHandler {
	return &ChangeHandler{changes: changes}
}

func (h *ChangeHandler) Register(g *gin.RouterGroup) {
	g.GET("/changes/runs", h.Runs)
	g.POST("/changes/:id/undo", h.Undo)
}

// Runs returns the last rules or Organize run and the last automatic one, for
// the Rules page to undo.
func (h *ChangeHandler) Runs(c *gin.Context) {
	runs, err := h.changes.LastRuns(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": runs, "total": len(runs)})
}

// Undo puts back what the receipt changed and says what it left alone. A
// receipt that was undone before gives the same answer again.
func (h *ChangeHandler) Undo(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	undone, err := h.changes.Undo(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, false)
	switch {
	case err == nil:
	case errors.Is(err, records.ErrReceiptNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "NOT_FOUND"})
		return
	case errors.As(err, new(*service.InputError)):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "NOT_UNDOABLE"})
		return
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	var out struct {
		Restored       int `json:"restored"`
		Kept           int `json:"kept"`
		KeptCategories int `json:"kept_categories"`
	}
	for _, change := range undone.Changes {
		if change.Table == "transactions" {
			out.Restored++
		}
	}
	for _, kept := range undone.Kept {
		switch kept.Table {
		case "transactions":
			out.Kept++
		case "categories":
			out.KeptCategories++
		}
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}
