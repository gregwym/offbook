package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// TransferHandler serves the retained transfer-link action: unlinking a
// confirmed pair.
type TransferHandler struct {
	svc *service.TransferMatchingService
}

func NewTransferHandler(s *service.TransferMatchingService) *TransferHandler {
	return &TransferHandler{svc: s}
}

func (h *TransferHandler) Register(g *gin.RouterGroup) {
	g.POST("/transactions/:id/unlink-transfer", h.Unlink)
}

// Unlink restores a confirmed transfer pair to two ordinary transactions.
func (h *TransferHandler) Unlink(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	if err := h.svc.Unlink(c.Request.Context(), auth.MustUserID(c.Request.Context()), id); err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *TransferHandler) writeServiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrTransactionNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "TRANSACTION_NOT_FOUND"})
	case errors.Is(err, repository.ErrNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "transaction not found", "code": "TRANSACTION_NOT_FOUND"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
	}
}
