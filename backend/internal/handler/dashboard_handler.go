package handler

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service"
)

// DashboardHandler serves the reports of one book, personal or household.
type DashboardHandler struct {
	svc   *service.DashboardService
	books Books
}

func NewDashboardHandler(s *service.DashboardService, books Books) *DashboardHandler {
	return &DashboardHandler{svc: s, books: books}
}

func (h *DashboardHandler) Register(g *gin.RouterGroup) {
	g.GET("/dashboard/summary", h.Summary)
	g.GET("/dashboard/spend-by-category", h.SpendByCategory)
	g.GET("/dashboard/cash-flow", h.CashFlow)
	g.GET("/dashboard/net-worth", h.NetWorth)
	g.GET("/dashboard/allocation", h.Allocation)
	g.GET("/dashboard/category-trend", h.CategoryTrend)
	g.GET("/dashboard/top-merchants", h.TopMerchants)
	g.GET("/dashboard/recurring", h.Recurring)
	g.GET("/dashboard/accounts", h.Accounts)
}

// Accounts lists the book's accounts with their balances. For a household
// these are the accounts its members share.
func (h *DashboardHandler) Accounts(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	items, err := h.svc.Accounts(c.Request.Context(), book)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": int64(len(items))})
}

// Allocation returns the book's positions rolled up by asset kind, valued in
// its currency (#341).
func (h *DashboardHandler) Allocation(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	items, err := h.svc.Allocation(c.Request.Context(), book)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": int64(len(items))})
}

// SpendByCategory handles ?from=YYYY-MM-DD&to=YYYY-MM-DD. Either bound
// can be omitted to default to the current calendar month.
func (h *DashboardHandler) SpendByCategory(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	from, to, ok := readFromToParams(c)
	if !ok {
		return // handler already responded
	}
	items, err := h.svc.SpendByCategory(c.Request.Context(), book, from, to)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": int64(len(items))})
}

// readFromToParams parses the shared ?from=YYYY-MM-DD&to=YYYY-MM-DD query
// params. Either bound may be omitted (zero time.Time — callers default to
// the current calendar month). Writes a 400 response and returns ok=false
// on a malformed date.
func readFromToParams(c *gin.Context) (from, to time.Time, ok bool) {
	if v := c.Query("from"); v != "" {
		d, err := time.Parse("2006-01-02", v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "from must be YYYY-MM-DD", "code": "INVALID_REQUEST"})
			return time.Time{}, time.Time{}, false
		}
		from = d
	}
	if v := c.Query("to"); v != "" {
		d, err := time.Parse("2006-01-02", v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "to must be YYYY-MM-DD", "code": "INVALID_REQUEST"})
			return time.Time{}, time.Time{}, false
		}
		to = d
	}
	return from, to, true
}

// CategoryTrend handles ?months=6&month=YYYY-MM (months default 6, capped
// at 36) — the month-over-month category spending trend (#367). month
// anchors the window's last month (#611); omitted = the current month.
func (h *DashboardHandler) CategoryTrend(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	months := readMonthsParam(c, 6, service.MaxDashboardTrendMonths)
	if months < 0 {
		return
	}
	through, ok := readMonthParam(c)
	if !ok {
		return
	}
	items, err := h.svc.CategoryTrend(c.Request.Context(), book, through, months)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": int64(len(items))})
}

// TopMerchants handles ?from=YYYY-MM-DD&to=YYYY-MM-DD&limit=10. Bounds
// default to the current calendar month; limit defaults to 10, capped at 50.
func (h *DashboardHandler) TopMerchants(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	from, to, ok := readFromToParams(c)
	if !ok {
		return
	}
	limit := 10
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "limit must be a positive integer", "code": "INVALID_REQUEST"})
			return
		}
		if n > 50 {
			n = 50
		}
		limit = n
	}
	items, err := h.svc.TopMerchants(c.Request.Context(), book, from, to, limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": int64(len(items))})
}

// Recurring returns the deterministic recurring-charge detection (#368).
func (h *DashboardHandler) Recurring(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	items, err := h.svc.Recurring(c.Request.Context(), book)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": int64(len(items))})
}

// CashFlow handles ?months=12&month=YYYY-MM. Cap to a sane upper bound to
// keep the query bounded. month anchors the window's last month (#609);
// omitted = the current month.
func (h *DashboardHandler) CashFlow(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	months := readMonthsParam(c, 12, service.MaxDashboardTrendMonths)
	if months < 0 {
		return // handler already responded
	}
	through, ok := readMonthParam(c)
	if !ok {
		return
	}
	items, err := h.svc.CashFlow(c.Request.Context(), book, through, months)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": int64(len(items))})
}

// NetWorth handles ?months=12&interval=month (same cap as CashFlow). The
// interval is day, week or month.
func (h *DashboardHandler) NetWorth(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	months := readMonthsParam(c, 12, service.MaxDashboardTrendMonths)
	if months < 0 {
		return
	}
	items, err := h.svc.NetWorth(c.Request.Context(), book, months, c.DefaultQuery("interval", service.EveryMonth))
	if invalid, ok := errors.AsType[*service.InputError](err); ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": invalid.Error(), "code": "INVALID_REQUEST"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": int64(len(items))})
}

// readMonthParam parses a ?month=YYYY-MM anchor (#609, #611). Writes a 400
// response and returns ok=false on a malformed or future month.
// Without one it returns the zero time, which means the current month.
func readMonthParam(c *gin.Context) (time.Time, bool) {
	v := c.Query("month")
	if v == "" {
		return time.Time{}, true
	}
	through, err := time.Parse("2006-01", v)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "month must be YYYY-MM", "code": "INVALID_REQUEST"})
		return time.Time{}, false
	}
	if through.After(time.Now().UTC()) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "month must not be in the future", "code": "INVALID_REQUEST"})
		return time.Time{}, false
	}
	return through, true
}

func readMonthsParam(c *gin.Context, def, max int) int {
	v := c.Query("months")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "months must be a positive integer", "code": "INVALID_REQUEST"})
		return -1
	}
	if n > max {
		n = max
	}
	return n
}

// Summary handles GET /dashboard/summary.
//
// Query params:
//
//	period — one of "current_month" (default), "last_30d", "ytd".
//
// Date semantics: the returned "from" is inclusive, "to" is exclusive.
// All monetary fields are decimal strings; the frontend's shared
// AmountDisplay component is the only place these get formatted.
func (h *DashboardHandler) Summary(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	period := c.DefaultQuery("period", service.PeriodCurrentMonth)
	summary, err := h.svc.Summarize(c.Request.Context(), book, period)
	if err != nil {
		if errors.Is(err, service.ErrInvalidPeriod) {
			c.JSON(http.StatusBadRequest, gin.H{
				"error":   err.Error(),
				"code":    "INVALID_PERIOD",
				"allowed": []string{service.PeriodCurrentMonth, service.PeriodLast30D, service.PeriodYTD},
			})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": summary})
}
