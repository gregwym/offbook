package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/apierror"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// SavedReportHandler exposes one person's named Reports views. Every row is
// scoped to the signed-in account and its book.
type SavedReportHandler struct {
	svc *service.SavedReportService
}

func NewSavedReportHandler(s *service.SavedReportService) *SavedReportHandler {
	return &SavedReportHandler{svc: s}
}

func (h *SavedReportHandler) Register(g *gin.RouterGroup) {
	g.GET("/me/saved-reports", h.List)
	g.POST("/me/saved-reports", h.Create)
	g.PATCH("/me/saved-reports/:id", h.Update)
	g.DELETE("/me/saved-reports/:id", h.Delete)
}

func (h *SavedReportHandler) writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrSavedReportNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "SAVED_REPORT_NOT_FOUND"})
	case errors.As(err, new(*service.InputError)):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
	default:
		apierror.Internal(c, err)
	}
}

func (h *SavedReportHandler) List(c *gin.Context) {
	rows, err := h.svc.List(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	if err != nil {
		apierror.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows, "total": len(rows)})
}

func (h *SavedReportHandler) Create(c *gin.Context) {
	var body service.SavedReportInput
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
		return
	}
	row, created, err := h.svc.Create(c.Request.Context(), auth.MustUserID(c.Request.Context()), body)
	if err != nil {
		h.writeError(c, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	c.JSON(status, gin.H{"data": row})
}

func (h *SavedReportHandler) Update(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var body service.SavedReportChange
	if err := c.ShouldBindJSON(&body); err != nil || (body.Name == nil && body.Query == nil) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request", "code": "INVALID_REQUEST"})
		return
	}
	row, err := h.svc.Update(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, body)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": row})
}

func (h *SavedReportHandler) Delete(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	if err := h.svc.Delete(c.Request.Context(), auth.MustUserID(c.Request.Context()), id); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
