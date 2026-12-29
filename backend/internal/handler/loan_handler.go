package handler

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

// LoanHandler serves the loan account page, its manual terms and payments,
// and the extra-payment calculator. Nothing here writes a projection.
type LoanHandler struct {
	svc *service.LoanService
}

func NewLoanHandler(s *service.LoanService) *LoanHandler { return &LoanHandler{svc: s} }

func (h *LoanHandler) Register(g *gin.RouterGroup) {
	g.GET("/accounts/:id/loan", h.View)
	g.POST("/accounts/:id/loan/terms", h.CreateTerm)
	g.PATCH("/accounts/:id/loan/terms/:term_id", h.UpdateTerm)
	g.DELETE("/accounts/:id/loan/terms/:term_id", h.DeleteTerm)
	g.POST("/accounts/:id/loan/payments", h.CreatePayment)
	g.PATCH("/accounts/:id/loan/payments/:payment_id", h.UpdatePayment)
	g.DELETE("/accounts/:id/loan/payments/:payment_id", h.DeletePayment)
	g.POST("/accounts/:id/loan/projection", h.Projection)
}

func (h *LoanHandler) writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrAccountNotFound), errors.Is(err, service.ErrLoanRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "NOT_FOUND"})
	case errors.Is(err, service.ErrInvalidAccount):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_ACCOUNT"})
	default:
		if _, ok := errors.AsType[*service.InputError](err); ok {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
	}
}

func pathID(c *gin.Context, name string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": name + " must be a positive integer", "code": "INVALID_REQUEST"})
		return 0, false
	}
	return id, true
}

func (h *LoanHandler) View(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	out, err := h.svc.View(c.Request.Context(), auth.MustUserID(c.Request.Context()), id)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (h *LoanHandler) CreateTerm(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var in service.LoanTermInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "check the term values", "code": "INVALID_REQUEST"})
		return
	}
	out, err := h.svc.CreateTerm(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, in)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": out})
}

func (h *LoanHandler) UpdateTerm(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	tid, ok := pathID(c, "term_id")
	if !ok {
		return
	}
	var in service.LoanTermInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "check the term values", "code": "INVALID_REQUEST"})
		return
	}
	out, err := h.svc.UpdateTerm(c.Request.Context(), auth.MustUserID(c.Request.Context()), tid, in)
	if err != nil {
		h.writeError(c, err)
		return
	}
	_ = id
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (h *LoanHandler) DeleteTerm(c *gin.Context) {
	tid, ok := pathID(c, "term_id")
	if !ok {
		return
	}
	if err := h.svc.DeleteTerm(c.Request.Context(), auth.MustUserID(c.Request.Context()), tid); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *LoanHandler) CreatePayment(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var in service.LoanPaymentInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "check the payment values", "code": "INVALID_REQUEST"})
		return
	}
	out, err := h.svc.CreatePayment(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, in)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": out})
}

func (h *LoanHandler) UpdatePayment(c *gin.Context) {
	pid, ok := pathID(c, "payment_id")
	if !ok {
		return
	}
	var in service.LoanPaymentInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "check the payment values", "code": "INVALID_REQUEST"})
		return
	}
	out, err := h.svc.UpdatePayment(c.Request.Context(), auth.MustUserID(c.Request.Context()), pid, in)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (h *LoanHandler) DeletePayment(c *gin.Context) {
	pid, ok := pathID(c, "payment_id")
	if !ok {
		return
	}
	if err := h.svc.DeletePayment(c.Request.Context(), auth.MustUserID(c.Request.Context()), pid); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *LoanHandler) Projection(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var in service.LoanProjectionInput
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "check the projection values", "code": "INVALID_REQUEST"})
		return
	}
	out, err := h.svc.ProjectWithExtras(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, in)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}
