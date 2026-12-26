package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service"
)

// Portfolio handles ?from=YYYY-MM-DD&to=YYYY-MM-DD&interval=month&account_id=1:
// what the investment accounts did over [from, to). All of them are optional.
func (h *DashboardHandler) Portfolio(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	query, ok := readPortfolioQuery(c)
	if !ok {
		return
	}
	report, err := h.svc.Portfolio(c.Request.Context(), book, query)
	if err != nil {
		writeReportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": report})
}

// PortfolioActivity handles the same days and account with
// &asset_id=1&kind=income&limit=50&offset=0: what happened in them, newest first.
func (h *DashboardHandler) PortfolioActivity(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	query, ok := readPortfolioQuery(c)
	if !ok {
		return
	}
	var filter struct {
		AssetID int64  `form:"asset_id" binding:"gte=0"`
		Kind    string `form:"kind"`
		Day     string `form:"day" binding:"omitempty,datetime=2006-01-02"`
		Limit   int    `form:"limit" binding:"gte=0"`
		Offset  int    `form:"offset" binding:"gte=0"`
	}
	if err := c.ShouldBindQuery(&filter); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "use whole numbers for asset_id, limit and offset, and YYYY-MM-DD for day", "code": "INVALID_REQUEST"})
		return
	}
	items, total, err := h.svc.PortfolioActivity(c.Request.Context(), book, service.PortfolioActivityQuery{
		PortfolioQuery: query, AssetID: filter.AssetID, Kind: filter.Kind, Day: filter.Day, Limit: resolvedLimit(filter.Limit), Offset: filter.Offset,
	})
	if err != nil {
		writeReportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": total})
}

func readPortfolioQuery(c *gin.Context) (service.PortfolioQuery, bool) {
	from, to, ok := readFromToParams(c)
	if !ok {
		return service.PortfolioQuery{}, false
	}
	var filter struct {
		AccountID int64  `form:"account_id" binding:"gte=0"`
		Interval  string `form:"interval"`
	}
	if err := c.ShouldBindQuery(&filter); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "account_id must be a whole number", "code": "INVALID_REQUEST"})
		return service.PortfolioQuery{}, false
	}
	return service.PortfolioQuery{Span: service.Span{From: from, To: to, Every: filter.Interval}, AccountID: filter.AccountID}, true
}

func writeReportError(c *gin.Context, err error) {
	if invalid, ok := errors.AsType[*service.InputError](err); ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": invalid.Error(), "code": "INVALID_REQUEST"})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
}
