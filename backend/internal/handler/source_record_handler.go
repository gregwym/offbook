package handler

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/sources"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

type SourceRecordHandler struct {
	svc *plaid.SourceService
}

func NewSourceRecordHandler(s *plaid.SourceService) *SourceRecordHandler {
	return &SourceRecordHandler{svc: s}
}

func (h *SourceRecordHandler) Register(g *gin.RouterGroup) {
	g.GET("/accounts/:id/source-records", h.list)
	g.GET("/accounts/:id/source-records/:record_id", h.detail)
}

func (h *SourceRecordHandler) list(c *gin.Context) {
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
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid source record filters", "code": "INVALID_REQUEST"})
		return
	}
	rows, total, err := h.svc.List(c.Request.Context(), auth.MustUserID(c.Request.Context()), accountID, sources.Filter{
		TransactionID: query.TransactionID, From: query.From, To: query.To, Unbooked: query.Unbooked,
		Limit: resolvedLimit(query.Limit), Offset: query.Offset,
	})
	if err != nil {
		sourceReadError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows, "total": total})
}

func (h *SourceRecordHandler) detail(c *gin.Context) {
	accountID, ok := parseID(c)
	if !ok {
		return
	}
	recordID, err := strconv.ParseInt(c.Param("record_id"), 10, 64)
	if err != nil || recordID < 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid source record ID", "code": "INVALID_REQUEST"})
		return
	}
	row, err := h.svc.Find(c.Request.Context(), auth.MustUserID(c.Request.Context()), accountID, recordID)
	if err != nil {
		sourceReadError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": row})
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
		c.JSON(http.StatusNotFound, gin.H{"error": "Source record not found", "code": "SOURCE_RECORD_NOT_FOUND"})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": "Could not read the source records", "code": "INTERNAL"})
}
