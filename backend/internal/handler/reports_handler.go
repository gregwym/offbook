package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service"
)

// ReportsHandler serves the Reports pages of one book, personal or household.
// Reads go through Books: ?scope=household asks for the shared book, and a
// personal route reads only the caller's own visible accounts.
type ReportsHandler struct {
	svc   *service.DashboardService
	books Books
}

func NewReportsHandler(s *service.DashboardService, books Books) *ReportsHandler {
	return &ReportsHandler{svc: s, books: books}
}

func (h *ReportsHandler) Register(g *gin.RouterGroup) {
	g.GET("/reports/summary", h.Summary)
	g.GET("/reports/options", h.Options)
	g.GET("/reports/transactions", h.Transactions)
}

// Summary handles GET /reports/summary?from=YYYY-MM-DD&to=YYYY-MM-DD&interval=month
// with optional group_by (category, merchant, account) and filters account_id,
// category_id, uncategorized, merchant and tag. [from, to) is the report range.
func (h *ReportsHandler) Summary(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	from, to, ok := readReportRange(c)
	if !ok {
		return
	}
	filter, ok := readReportFilter(c)
	if !ok {
		return
	}
	summary, err := h.svc.ReportsSummary(c.Request.Context(), book, service.ReportQuery{
		From: from, To: to, Every: c.Query("interval"), GroupBy: c.Query("group_by"), Filter: filter,
	})
	if err != nil {
		writeReportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": summary})
}

// Options handles GET /reports/options: the filter values the book's visible
// lines offer. A household book offers its shared categories only.
func (h *ReportsHandler) Options(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	options, err := h.svc.ReportsOptions(c.Request.Context(), book)
	if err != nil {
		writeReportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": options})
}

// Transactions handles GET /reports/transactions with the summary's from, to,
// group_by and filters plus direction (income, spending or net), an optional
// group_key (a summary group or trend part key), and limit/offset pages.
// A household scope is refused: shared books have no transaction detail.
func (h *ReportsHandler) Transactions(c *gin.Context) {
	book, ok := h.books.read(c)
	if !ok {
		return
	}
	from, to, ok := readReportRange(c)
	if !ok {
		return
	}
	filter, ok := readReportFilter(c)
	if !ok {
		return
	}
	limit, offset, ok := readReportPage(c)
	if !ok {
		return
	}
	details, err := h.svc.ReportsTransactions(c.Request.Context(), book, service.ReportDetailQuery{
		From: from, To: to, Direction: c.Query("direction"), GroupBy: c.Query("group_by"),
		Filter: filter, GroupKey: c.Query("group_key"), Limit: limit, Offset: offset,
	})
	if errors.Is(err, service.ErrSharedReportDetail) {
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error(), "code": "FORBIDDEN"})
		return
	}
	if err != nil {
		writeReportError(c, err)
		return
	}
	c.JSON(http.StatusOK, details)
}

// readReportRange reads the required [from, to) day range of a report. Unlike
// the dashboard's readFromToParams, both days must be present: a missing day
// must never stand for the zero time or the year 1. The order is refused here
// as well as in the service so no report work starts on an empty range.
func readReportRange(c *gin.Context) (from, to time.Time, ok bool) {
	from, to, ok = readFromToParams(c)
	if !ok {
		return time.Time{}, time.Time{}, false
	}
	if from.IsZero() || to.IsZero() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "from and to are required as YYYY-MM-DD", "code": "INVALID_REQUEST"})
		return time.Time{}, time.Time{}, false
	}
	if !from.Before(to) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "from must be before to", "code": "INVALID_REQUEST"})
		return time.Time{}, time.Time{}, false
	}
	return from, to, true
}

// readReportFilter reads the filter query params shared by the summary and
// detail routes. account_id and category_id may repeat or be comma-separated
// positive integers; merchant and tag repeat for several values.
func readReportFilter(c *gin.Context) (service.ReportFilter, bool) {
	var f service.ReportFilter
	var ok bool
	if f.AccountIDs, ok = readReportIDList(c, "account_id"); !ok {
		return service.ReportFilter{}, false
	}
	if f.CategoryIDs, ok = readReportIDList(c, "category_id"); !ok {
		return service.ReportFilter{}, false
	}
	if v := c.Query("uncategorized"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "uncategorized must be true or false", "code": "INVALID_REQUEST"})
			return service.ReportFilter{}, false
		}
		f.Uncategorized = b
	}
	f.Merchants = c.QueryArray("merchant")
	for _, tag := range c.QueryArray("tag") {
		if tag = strings.TrimSpace(tag); tag != "" {
			f.Tags = append(f.Tags, tag)
		}
	}
	return f, true
}

func readReportIDList(c *gin.Context, name string) ([]int64, bool) {
	var out []int64
	seen := map[int64]bool{}
	for _, raw := range c.QueryArray(name) {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, err := strconv.ParseInt(part, 10, 64)
			if err != nil || id <= 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": name + " must be positive integers", "code": "INVALID_REQUEST"})
				return nil, false
			}
			if !seen[id] {
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	return out, true
}

func readReportPage(c *gin.Context) (limit, offset int, ok bool) {
	for _, p := range []struct {
		name string
		dst  *int
	}{{"limit", &limit}, {"offset", &offset}} {
		v := c.Query(p.name)
		if v == "" {
			continue
		}
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": p.name + " must be a non-negative integer", "code": "INVALID_REQUEST"})
			return 0, 0, false
		}
		*p.dst = n
	}
	return limit, offset, true
}
