package handler

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

type PlaidSourceHandler struct {
	svc *plaid.SourceService
}

func NewPlaidSourceHandler(s *plaid.SourceService) *PlaidSourceHandler {
	return &PlaidSourceHandler{svc: s}
}

func (h *PlaidSourceHandler) Register(g *gin.RouterGroup) {
	g.GET("/accounts/:id/plaid-sources", h.list)
	g.POST("/accounts/:id/plaid-sources/replay-once", h.replayOnce)
	g.GET("/accounts/:id/plaid-sources/preview", h.preview)
	g.GET("/accounts/:id/plaid-sources/:source_id", h.detail)
}

func (h *PlaidSourceHandler) list(c *gin.Context) {
	accountID, ok := parseID(c)
	if !ok {
		return
	}
	var query struct {
		TransactionID int64  `form:"transaction_id" binding:"gte=0"`
		From          string `form:"from"`
		To            string `form:"to"`
		Unbooked      bool   `form:"unbooked"`
		Limit         int    `form:"limit" binding:"gte=0"`
		Offset        int    `form:"offset" binding:"gte=0"`
	}
	if err := c.ShouldBindQuery(&query); err != nil || !validSourceDates(query.From, query.To) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid Plaid source filters", "code": "INVALID_REQUEST"})
		return
	}
	rows, total, err := h.svc.List(c.Request.Context(), auth.MustUserID(c.Request.Context()), accountID, plaidsource.Filter{
		TransactionID: query.TransactionID, From: query.From, To: query.To, Unbooked: query.Unbooked,
		Limit: resolvedLimit(query.Limit), Offset: query.Offset,
	})
	if err != nil {
		sourceReadError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows, "total": total})
}

func (h *PlaidSourceHandler) detail(c *gin.Context) {
	accountID, ok := parseID(c)
	if !ok {
		return
	}
	sourceID, err := strconv.ParseInt(c.Param("source_id"), 10, 64)
	if err != nil || sourceID < 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid Plaid source id", "code": "INVALID_REQUEST"})
		return
	}
	row, err := h.svc.Find(c.Request.Context(), auth.MustUserID(c.Request.Context()), accountID, sourceID)
	if err != nil {
		sourceReadError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": row})
}

func (h *PlaidSourceHandler) preview(c *gin.Context) {
	accountID, ok := parseID(c)
	if !ok {
		return
	}
	from, to := c.Query("from"), c.Query("to")
	if from == "" || to == "" || !validSourceDates(from, to) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Choose a valid date range", "code": "INVALID_REQUEST"})
		return
	}
	ctx, userID := c.Request.Context(), auth.MustUserID(c.Request.Context())
	if c.Query("archived_history") == "true" {
		report, err := h.svc.PreviewArchivedBankHistory(ctx, userID, accountID, from, to)
		if err != nil {
			sourceReadError(c, err)
			return
		}
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"data": report})
		return
	}
	report, err := h.svc.Preview(ctx, userID, accountID, from, to)
	if err != nil {
		sourceReadError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": report})
}

func validSourceDates(from, to string) bool {
	for _, input := range []string{from, to} {
		if input != "" {
			if _, err := time.Parse(time.DateOnly, input); err != nil {
				return false
			}
		}
	}
	return from == "" || to == "" || from <= to
}

func sourceReadError(c *gin.Context, err error) {
	if errors.Is(err, repository.ErrNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "Plaid source not found", "code": "PLAID_SOURCE_NOT_FOUND"})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": "Could not read Plaid sources", "code": "INTERNAL"})
}

func (h *PlaidSourceHandler) replayOnce(c *gin.Context) {
	accountID, ok := parseID(c)
	if !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	var in plaid.ReplayRequest
	if c.ContentType() != "application/json" || c.ShouldBindJSON(&in) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid replay request", "code": "INVALID_REQUEST"})
		return
	}
	result, err := h.svc.ReplayOnce(c.Request.Context(), auth.MustUserID(c.Request.Context()), accountID, in)
	if errors.Is(err, plaid.ErrReplayChanged) {
		c.JSON(http.StatusConflict, gin.H{"error": "The approved replay no longer matches", "code": "REPLAY_CHANGED"})
		return
	}
	if err != nil {
		sourceReadError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}
