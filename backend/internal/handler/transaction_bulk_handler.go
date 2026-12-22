package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

type setReviewedRequest struct {
	IDs      []int64 `json:"ids"`
	Reviewed *bool   `json:"reviewed"`
}

// SetReviewed handles POST /transactions/review — bulk mark reviewed/unreviewed
// (#424). Body: {"ids":[...], "reviewed": true|false}.
func (h *TransactionHandler) SetReviewed(c *gin.Context) {
	var req setReviewedRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Reviewed == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ids and reviewed are required", "code": "INVALID_REQUEST"})
		return
	}
	n, err := h.svc.SetReviewed(c.Request.Context(), auth.MustUserID(c.Request.Context()), req.IDs, *req.Reviewed)
	if err != nil {
		if errors.Is(err, service.ErrInvalidReviewBatch) {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"updated": n}})
}

type bulkEditRequest struct {
	IDs           []int64 `json:"ids"`
	CategoryID    *int64  `json:"category_id"`
	ClearCategory bool    `json:"clear_category"`
	Hidden        *bool   `json:"hidden"`
}

// BulkEdit handles POST /transactions/bulk-edit (#567). Body: {"ids":[...]}
// plus exactly one of "category_id", "clear_category": true or "hidden".
func (h *TransactionHandler) BulkEdit(c *gin.Context) {
	var req bulkEditRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	res, err := h.svc.BulkEdit(c.Request.Context(), auth.MustUserID(c.Request.Context()), req.IDs, service.BulkEditInput{
		CategoryID: req.CategoryID, ClearCategory: req.ClearCategory, Hidden: req.Hidden,
	})
	if err != nil {
		writeBulkEditError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// BulkUndo handles POST /transactions/bulk-edit/undo (#567). Body:
// {"undo":[...]} — the undo list a bulk edit returned.
func (h *TransactionHandler) BulkUndo(c *gin.Context) {
	var req struct {
		Undo []repository.BulkEditPrior `json:"undo"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	n, err := h.svc.BulkUndo(c.Request.Context(), auth.MustUserID(c.Request.Context()), req.Undo)
	if err != nil {
		writeBulkEditError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"restored": n, "kept": len(req.Undo) - n}})
}

func writeBulkEditError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidReviewBatch), errors.Is(err, service.ErrInvalidBulkEdit):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
	case errors.Is(err, service.ErrInvalidCategory):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_CATEGORY"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
	}
}
