package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

type TransactionHandler struct {
	svc      *service.TransactionService
	registry *ingestion.Registry
	globalAI *service.GlobalAISettingsService
	// beforeDispatchRecheck is a test-only seam used to change configuration
	// deterministically between local preparation and the pre-send recheck.
	beforeDispatchRecheck func()
}

// WithGlobalAI wires the one global statement_extraction target (#960).
func (h *TransactionHandler) WithGlobalAI(s *service.GlobalAISettingsService) *TransactionHandler {
	h.globalAI = s
	return h
}

func NewTransactionHandler(s *service.TransactionService) *TransactionHandler {
	// Phase-1 registry: deterministic CSV only. AI extraction (PDF/photo) is
	// dispatched separately via the /extract endpoint.
	return &TransactionHandler{svc: s, registry: ingestion.NewDefaultRegistry()}
}

func (h *TransactionHandler) Register(g *gin.RouterGroup) {
	g.POST("/transactions", h.Create)
	g.GET("/transactions", h.List)
	// The user's tags with row counts (#544).
	g.GET("/transactions/tags", h.ListTags)
	g.GET("/transactions/:id", h.Get)
	g.PATCH("/transactions/:id", h.Update)
	g.DELETE("/transactions/:id", h.Delete)
	// Bulk review state (#424).
	g.POST("/transactions/review", h.SetReviewed)
	// Bulk category / hide edit and its undo (#567).
	g.POST("/transactions/bulk-edit", h.BulkEdit)
	g.POST("/transactions/bulk-edit/undo", h.BulkUndo)
	// Category splits (#438): replace-all; empty array clears.
	g.PUT("/transactions/:id/splits", h.ReplaceSplits)
	// CSV statement import is account-scoped (#330): the account fixes the
	// asset and the dedup namespace.
	g.POST("/accounts/:id/transactions/import", h.Import)
	g.GET("/accounts/:id/transactions/evidence", h.Evidence)
	g.POST("/accounts/:id/transactions/evidence", h.Evidence)
	// AI import (ADR-0019 §7): extract+stage runs the document extractor once
	// and stages rows; commit applies a staged job with no second egress.
	g.POST("/accounts/:id/transactions/import/extract", h.ImportExtract)
	g.GET("/transactions/import/jobs/:job_id", h.ImportJob)
	g.POST("/transactions/import/jobs/:job_id/commit", h.ImportCommit)
	g.POST("/transactions/import/jobs/:job_id/discard", h.ImportDiscard)
	// Per-account import history (#376): append-only read of ingestion_jobs.
	g.GET("/accounts/:id/imports", h.ImportHistory)
	// Undo a committed import: soft-deletes the rows it created.
	g.POST("/accounts/:id/imports/:job_id/undo", h.ImportUndo)
}

// List returns a paginated, filtered slice of transactions.
//
// Query params:
//
//	account_id   — exact match (positive int64)
//	transaction_id — exact owned transaction (positive int64)
//	asset_id     — exact ledger asset, requires account_id (positive int64)
//	category_id  — exact match OR the literal "null" to find uncategorized rows
//	from, to     — inclusive date range on transaction_date, YYYY-MM-DD or RFC3339
//	search       — case-insensitive substring match on description + merchant_name
//	tag          — exact tag (#544)
//	spending     — true = the spending lens (#571): only rows the spending
//	               figures count; category_id then matches split lines, and
//	               the response adds spend_total (the matching figure)
//	merchant     — with spending=true, the exact Top merchants label
//	subcategory_ids — with spending=true and category_id, comma-separated
//	               extra categories to match: a group budget's covered set (#596)
//	group_trades — paginate matching trade pairs as one activity across or within accounts
//	limit        — default 50, clamped to [1, 200]
//	offset       — default 0, must be non-negative
func (h *TransactionHandler) List(c *gin.Context) {
	f := repository.TransactionFilter{}

	if v := c.Query("account_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "account_id must be a positive integer", "code": "INVALID_REQUEST"})
			return
		}
		f.AccountID = &id
	}
	if v := c.Query("transaction_id"); v != "" {
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "transaction_id must be a positive integer", "code": "INVALID_REQUEST"})
			return
		}
		f.TransactionID = &id
	}
	if c.Request.URL.Query().Has("asset_id") {
		id, err := strconv.ParseInt(c.Query("asset_id"), 10, 64)
		if err != nil || id <= 0 || f.AccountID == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "asset_id must be a positive integer and requires account_id", "code": "INVALID_REQUEST"})
			return
		}
		f.AssetID = &id
	}
	f.GroupTrades = f.AssetID == nil && c.Query("group_trades") == "true"
	if v := c.Query("category_id"); v != "" {
		if v == "null" {
			f.UncategorizedOnly = true
		} else {
			id, err := strconv.ParseInt(v, 10, 64)
			if err != nil || id <= 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "category_id must be a positive integer or 'null'", "code": "INVALID_REQUEST"})
				return
			}
			f.CategoryID = &id
		}
	}
	if v := c.Query("from"); v != "" {
		t, ok := parseFlexibleDate(c, v, "from")
		if !ok {
			return
		}
		f.From = &t
	}
	if v := c.Query("to"); v != "" {
		t, ok := parseFlexibleDate(c, v, "to")
		if !ok {
			return
		}
		f.To = &t
	}
	if v := c.Query("categorization_method"); v != "" {
		// Only the values the model already constrains are allowed —
		// kept narrow to avoid a surprise filter against arbitrary strings.
		switch v {
		case "plaid_default", "rule", "manual", "history", "ai":
			f.CategorizationMethod = v
		default:
			c.JSON(http.StatusBadRequest, gin.H{
				"error": "categorization_method must be one of plaid_default, rule, manual, history, ai",
				"code":  "INVALID_REQUEST",
			})
			return
		}
	}
	if v := c.Query("reviewed"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "reviewed must be true or false", "code": "INVALID_REQUEST"})
			return
		}
		f.Reviewed = &b
	}
	f.Search = c.Query("search")
	f.Tag = strings.TrimSpace(c.Query("tag"))
	if v := c.Query("spending"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "spending must be true or false", "code": "INVALID_REQUEST"})
			return
		}
		f.Spending = b
	}
	f.Merchant = c.Query("merchant")
	if f.Merchant != "" && !f.Spending {
		c.JSON(http.StatusBadRequest, gin.H{"error": "merchant requires spending=true", "code": "INVALID_REQUEST"})
		return
	}
	if v := c.Query("subcategory_ids"); v != "" {
		if !f.Spending || f.CategoryID == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "subcategory_ids requires spending=true and a category_id", "code": "INVALID_REQUEST"})
			return
		}
		for _, part := range strings.Split(v, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
			if err != nil || id <= 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "subcategory_ids must be comma-separated positive integers", "code": "INVALID_REQUEST"})
				return
			}
			f.SubcategoryIDs = append(f.SubcategoryIDs, id)
		}
	}
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "limit must be a non-negative integer", "code": "INVALID_REQUEST"})
			return
		}
		f.Limit = n
	}
	if v := c.Query("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "offset must be a non-negative integer", "code": "INVALID_REQUEST"})
			return
		}
		f.Offset = n
	}

	transactions, total, err := h.svc.List(c.Request.Context(), auth.MustUserID(c.Request.Context()), f)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	resp := gin.H{
		"data":   transactions,
		"total":  total,
		"limit":  resolvedLimit(f.Limit),
		"offset": f.Offset,
	}
	if f.Spending {
		spent, err := h.svc.SpendTotal(c.Request.Context(), auth.MustUserID(c.Request.Context()), f)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
			return
		}
		resp["spend_total"] = spent
	}
	c.JSON(http.StatusOK, resp)
}

// ListTags handles GET /transactions/tags (#544).
func (h *TransactionHandler) ListTags(c *gin.Context) {
	tags, err := h.svc.ListTags(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": tags, "total": len(tags)})
}

// JSON shape for POST /transactions. Per ADR-0013, the transaction's
// asset is derived server-side from the parent account; the wire payload
// no longer carries a `currency` field.
// transaction_date accepts either RFC3339 ("2026-05-16T00:00:00Z") or
// a plain date ("2026-05-16"). We decode as string and parse explicitly so
// we can reject ambiguous input early.
type createTransactionRequest struct {
	AccountID       int64            `json:"account_id"`
	CategoryID      *int64           `json:"category_id"`
	Amount          *decimal.Decimal `json:"amount"`
	Description     *string          `json:"description"`
	MerchantName    *string          `json:"merchant_name"`
	TransactionDate string           `json:"transaction_date"`
	PostedDate      *string          `json:"posted_date"`
	Source          string           `json:"source"`
	Notes           *string          `json:"notes"`
}

func (h *TransactionHandler) Create(c *gin.Context) {
	var req createTransactionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	if req.Amount == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "amount is required", "code": "INVALID_REQUEST"})
		return
	}
	txDate, ok := parseFlexibleDate(c, req.TransactionDate, "transaction_date")
	if !ok {
		return
	}
	in := service.CreateTransactionInput{
		AccountID:       req.AccountID,
		CategoryID:      req.CategoryID,
		Amount:          *req.Amount,
		Description:     req.Description,
		MerchantName:    req.MerchantName,
		TransactionDate: txDate,
		Source:          req.Source,
		Notes:           req.Notes,
	}
	if req.PostedDate != nil {
		pd, ok := parseFlexibleDate(c, *req.PostedDate, "posted_date")
		if !ok {
			return
		}
		in.PostedDate = &pd
	}
	t, err := h.svc.Create(c.Request.Context(), auth.MustUserID(c.Request.Context()), in)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": t})
}

func (h *TransactionHandler) Get(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	t, err := h.svc.Get(c.Request.Context(), auth.MustUserID(c.Request.Context()), id)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": t})
}

// updateTransactionRequest mirrors the sparse-patch service input. A null
// category_id with clear_category=true uncategorizes; sending a non-null
// category_id sets it. clear_category=false (default) + null category_id = leave alone.
// asset_id is intentionally absent — per ADR-0013, the asset on an existing
// transaction is not user-mutable.
type updateTransactionRequest struct {
	CategoryID      *int64           `json:"category_id"`
	ClearCategory   bool             `json:"clear_category"`
	Amount          *decimal.Decimal `json:"amount"`
	Description     *string          `json:"description"`
	MerchantName    *string          `json:"merchant_name"`
	TransactionDate *string          `json:"transaction_date"`
	PostedDate      *string          `json:"posted_date"`
	Notes           *string          `json:"notes"`
	Reviewed        *bool            `json:"reviewed"`
	Hidden          *bool            `json:"hidden"`
	Tags            *[]string        `json:"tags"`
}

func (h *TransactionHandler) Update(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var req updateTransactionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	in := service.UpdateTransactionInput{
		CategoryID:    req.CategoryID,
		ClearCategory: req.ClearCategory,
		Amount:        req.Amount,
		Description:   req.Description,
		MerchantName:  req.MerchantName,
		Notes:         req.Notes,
		Reviewed:      req.Reviewed,
		Hidden:        req.Hidden,
		Tags:          req.Tags,
	}
	if req.TransactionDate != nil {
		td, ok := parseFlexibleDate(c, *req.TransactionDate, "transaction_date")
		if !ok {
			return
		}
		in.TransactionDate = &td
	}
	if req.PostedDate != nil {
		pd, ok := parseFlexibleDate(c, *req.PostedDate, "posted_date")
		if !ok {
			return
		}
		in.PostedDate = &pd
	}
	t, err := h.svc.Update(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, in)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": t})
}

type splitLineRequest struct {
	CategoryID *int64          `json:"category_id"`
	Amount     decimal.Decimal `json:"amount"`
	Note       *string         `json:"note"`
}

// ReplaceSplits handles PUT /transactions/:id/splits (#438).
// Body: {"splits":[{"category_id":1,"amount":"-30.00"},...]}; [] clears.
func (h *TransactionHandler) ReplaceSplits(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var req struct {
		Splits []splitLineRequest `json:"splits"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.Splits == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "splits array is required", "code": "INVALID_REQUEST"})
		return
	}
	in := make([]service.SplitInput, len(req.Splits))
	for i, l := range req.Splits {
		in[i] = service.SplitInput{CategoryID: l.CategoryID, Amount: l.Amount, Note: l.Note}
	}
	t, err := h.svc.ReplaceSplits(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, in)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": t})
}

func (h *TransactionHandler) Delete(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	if err := h.svc.SoftDelete(c.Request.Context(), auth.MustUserID(c.Request.Context()), id); err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *TransactionHandler) writeServiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrTransactionNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "TRANSACTION_NOT_FOUND"})
	case errors.Is(err, service.ErrAccountNotFound):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "ACCOUNT_NOT_FOUND"})
	case errors.Is(err, service.ErrInvalidCategory):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_CATEGORY"})
	case errors.Is(err, service.ErrInvalidAmount),
		errors.Is(err, service.ErrInvalidSource),
		errors.Is(err, service.ErrMissingDate),
		errors.Is(err, service.ErrInvalidCurrency):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_TRANSACTION"})
	case errors.Is(err, service.ErrInvalidTags):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_TAGS"})
	case errors.Is(err, service.ErrInvalidSplits), errors.Is(err, service.ErrSplitAmountLocked):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_SPLITS"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
	}
}

// parseFlexibleDate accepts "2026-05-16" or RFC3339. On failure it writes a
// 400 response and returns ok=false so callers can early-return.
func parseFlexibleDate(c *gin.Context, raw, field string) (time.Time, bool) {
	if t, err := time.Parse("2006-01-02", raw); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, true
	}
	c.JSON(http.StatusBadRequest, gin.H{
		"error": field + " must be YYYY-MM-DD or RFC3339",
		"code":  "INVALID_REQUEST",
	})
	return time.Time{}, false
}
