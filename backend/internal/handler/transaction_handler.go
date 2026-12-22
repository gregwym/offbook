package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// ExtractorResolver maps a user to the document extractor backed by their
// configured AI provider (ADR-0019 §6), or (nil, nil) when none is configured.
// Implemented by the router; nil on the handler disables AI import entirely.
type ExtractorResolver interface {
	For(ctx context.Context, userID int64) (ingestion.Extractor, error)
}

type TransactionHandler struct {
	svc        *service.TransactionService
	registry   *ingestion.Registry
	extractors ExtractorResolver
	globalAI   *service.GlobalAISettingsService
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
	// dispatched separately via the /extract endpoint + ExtractorResolver.
	return &TransactionHandler{svc: s, registry: ingestion.NewDefaultRegistry()}
}

// WithExtractorResolver enables the AI import endpoints. Returns the receiver.
func (h *TransactionHandler) WithExtractorResolver(r ExtractorResolver) *TransactionHandler {
	h.extractors = r
	return h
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

// Import ingests a statement file into the path account. Multipart form fields:
//
//	file            — the statement file (required); CSV today, PDF/photo later
//	commit          — "true" writes new rows; otherwise (default) preview only
//	date_col        — optional header-name override for the date column (CSV)
//	amount_col      — optional header-name override for the amount column (CSV)
//	description_col — optional header-name override for the description (CSV)
//	debit_col       — optional money-out column, with credit_col: split-column
//	credit_col        statements instead of one signed amount (CSV, #542)
//	flip_sign       — "true" negates every amount, for exports that list
//	                  purchases as positive (CSV, #542)
//
// The registry selects an extractor by the upload's MIME type (CSV-only in
// phase 1). Omitted *_col fields are auto-detected from common header aliases.
// The response is an ImportResult: per-row new/duplicate/error classification
// plus totals. A preview run writes nothing.
func (h *TransactionHandler) Import(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "file is required", "code": "INVALID_REQUEST"})
		return
	}
	f, err := fileHeader.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cannot read uploaded file", "code": "INVALID_REQUEST"})
		return
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cannot read uploaded file", "code": "INVALID_REQUEST"})
		return
	}

	doc := ingestion.Document{
		Filename: fileHeader.Filename,
		MIME:     fileHeader.Header.Get("Content-Type"),
		Data:     data,
		CSVMapping: ingestion.ColumnMapping{
			Date:        c.PostForm("date_col"),
			Amount:      c.PostForm("amount_col"),
			Debit:       c.PostForm("debit_col"),
			Credit:      c.PostForm("credit_col"),
			Description: c.PostForm("description_col"),
			FlipSign:    c.PostForm("flip_sign") == "true",
		},
	}
	ext, err := h.registry.For(doc.MIME).Extract(c.Request.Context(), doc)
	if err != nil {
		h.writeImportParseError(c, err)
		return
	}
	commit := c.PostForm("commit") == "true"
	var review service.ImportReview
	if raw := c.PostForm("review"); raw != "" && json.Unmarshal([]byte(raw), &review) != nil {
		c.JSON(400, gin.H{"error": "Invalid review", "code": "INVALID_REQUEST"})
		return
	}
	var rowCategories map[string]int64
	if raw := c.PostForm("row_categories"); raw != "" && json.Unmarshal([]byte(raw), &rowCategories) != nil {
		c.JSON(400, gin.H{"error": "Invalid row categories", "code": "INVALID_REQUEST"})
		return
	}
	res, err := h.svc.Reviewing(review).ImportDocumentWithChoices(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, doc, ext, commit, rowCategories)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// ImportHistory lists the path account's committed imports, newest first.
func (h *TransactionHandler) ImportHistory(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	uid := auth.MustUserID(c.Request.Context())
	entries, err := h.svc.ListImportHistory(c.Request.Context(), uid, id)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	active, err := h.svc.ListActiveImportJobs(c.Request.Context(), uid, id)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": entries, "total": len(entries), "active": active})
}

// ImportJob returns only the session user's own extraction job and, once
// extracted, a deterministic preview recomputed from staged data without any
// model call.
func (h *TransactionHandler) ImportJob(c *gin.Context) {
	jobID, err := strconv.ParseInt(c.Param("job_id"), 10, 64)
	if err != nil || jobID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid job id", "code": "INVALID_REQUEST"})
		return
	}
	v, err := h.svc.GetImportJob(c.Request.Context(), auth.MustUserID(c.Request.Context()), jobID)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

func (h *TransactionHandler) ImportDiscard(c *gin.Context) {
	jobID, err := strconv.ParseInt(c.Param("job_id"), 10, 64)
	if err != nil || jobID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid job id", "code": "INVALID_REQUEST"})
		return
	}
	v, err := h.svc.DiscardImportJob(c.Request.Context(), auth.MustUserID(c.Request.Context()), jobID)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": v})
}

// ImportUndo removes the rows a committed import created.
func (h *TransactionHandler) ImportUndo(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	jobID, err := strconv.ParseInt(c.Param("job_id"), 10, 64)
	if err != nil || jobID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid job id", "code": "INVALID_REQUEST"})
		return
	}
	var review service.ImportReview
	if c.Request.ContentLength != 0 && c.ShouldBindJSON(&review) != nil {
		c.JSON(400, gin.H{"error": "Invalid review", "code": "INVALID_REQUEST"})
		return
	}
	entry, err := h.svc.Reviewing(review).UndoImport(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, jobID)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": entry})
}

// ImportExtract runs the AI document extractor over an uploaded statement
// (PDF/photo, or CSV fallback) and stages the result for review. This is the
// single egress event and requires explicit consent. Multipart fields:
//
//	file    — the statement (required)
//	consent — must be "true"; the upload is sent to the user's AI provider
//	allow_duplicate — "true" to extract a document already imported into this account
//
// Returns an ImportResult preview with a job_id; the client reviews, then POSTs
// to the commit endpoint. Writes no transactions.
func (h *TransactionHandler) ImportExtract(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	if h.globalAI == nil && h.extractors == nil {
		c.JSON(http.StatusNotImplemented, gin.H{"error": "AI import is not available on this instance", "code": "AI_IMPORT_UNAVAILABLE"})
		return
	}
	// Whole multipart request cap before parsing forms (#960). Nginx applies
	// the same 16 MiB ceiling to exactly this upload path.
	if c.Request.ContentLength > service.MaxStatementUploadBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": service.ErrImportFileTooLarge.Error(), "code": "FILE_TOO_LARGE"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.MaxStatementUploadBytes)
	// Parse the multipart envelope under the same whole-request cap before
	// reading any field, so an oversized upload has one uniform 413 path.
	if perr := c.Request.ParseMultipartForm(service.MaxStatementUploadBytes); perr != nil {
		var maxErr *http.MaxBytesError
		if errors.As(perr, &maxErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": service.ErrImportFileTooLarge.Error(), "code": "FILE_TOO_LARGE"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "file is required", "code": "INVALID_REQUEST"})
		return
	}
	if c.Request.MultipartForm != nil {
		defer func() { _ = c.Request.MultipartForm.RemoveAll() }()
	}
	// Consent gate: the document leaves the app for the selected global target.
	if c.PostForm("consent") != "true" {
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "consent is required: extracting sends this document to the selected AI connection",
			"code":  "IMPORT_CONSENT_REQUIRED",
		})
		return
	}
	fileHeader, err := c.FormFile("file")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": service.ErrImportFileTooLarge.Error(), "code": "FILE_TOO_LARGE"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "file is required", "code": "INVALID_REQUEST"})
		return
	}
	f, err := fileHeader.Open()
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cannot read uploaded file", "code": "INVALID_REQUEST"})
		return
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "cannot read uploaded file", "code": "INVALID_REQUEST"})
		return
	}
	if len(data) > service.MaxStatementUploadBytes {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": service.ErrImportFileTooLarge.Error(), "code": "FILE_TOO_LARGE"})
		return
	}

	userID := auth.MustUserID(c.Request.Context())
	now := time.Now()

	if h.globalAI != nil {
		submittedVersion := strings.TrimSpace(c.PostForm("config_version"))
		resolved, rerr := h.globalAI.ResolveVersion(c.Request.Context(), model.AIUseCaseStatementExtraction, submittedVersion)
		if errors.Is(rerr, service.ErrAISettingsChanged) {
			settings, gerr := h.globalAI.Get(c.Request.Context(), userID)
			if gerr != nil {
				h.writeImportError(c, gerr)
				return
			}
			c.JSON(http.StatusConflict, gin.H{
				"error": "The AI settings changed before sending. Nothing was sent; review the new destination and click Send & preview again.",
				"code":  "AI_TARGET_CHANGED",
				"data":  settings,
			})
			return
		}
		if rerr != nil {
			h.writeImportError(c, rerr)
			return
		}
		if resolved == nil {
			c.JSON(http.StatusConflict, gin.H{
				"error": "statement extraction is not configured. Ask an administrator to choose a connection, model and depth in Settings.",
				"code":  "AI_IMPORT_UNAVAILABLE",
			})
			return
		}
		if resolved.Provider == "ollama" {
			// Check the selected model's advertised capabilities before creating
			// or dispatching a job. Unsupported image input is blocked entirely;
			// no other provider or model is tried.
			probeCtx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
			ok, perr := ai.NewOllamaProvider(ai.OllamaConfig{BaseURL: resolved.Endpoint}).OllamaSupportsImages(probeCtx, resolved.Model)
			cancel()
			if perr != nil || !ok {
				c.JSON(http.StatusUnprocessableEntity, gin.H{
					"error": "The selected Ollama model does not advertise image input, so it cannot read statements or photos. Nothing was sent to the model; ask an administrator to choose an image-capable model.",
					"code":  "AI_MODEL_UNSUPPORTED",
				})
				return
			}
		}
		doc := ingestion.Document{
			Filename: fileHeader.Filename,
			MIME:     mimeForUpload(fileHeader.Header.Get("Content-Type"), fileHeader.Filename),
			Data:     data,
		}
		job, created, serr := h.svc.StartStatementExtraction(c.Request.Context(), userID, id, resolved.ConnectionID, doc, &now, submittedVersion, c.PostForm("allow_duplicate") == "true")
		if serr != nil {
			h.writeImportError(c, serr)
			return
		}
		// Only the request that created the job may launch execution. A
		// resumed, duplicate or conflicting request just returns the same job.
		if created && job.Status == "processing" {
			go h.runStatementExtraction(resolved, userID, id, job.ID, doc)
		}
		c.JSON(http.StatusAccepted, gin.H{"data": job})
		return
	}

	// Legacy synchronous branch retained only for isolated handler tests that
	// inject an ExtractorResolver without global settings.
	extractor, err := h.extractors.For(c.Request.Context(), userID)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	if extractor == nil {
		c.JSON(http.StatusConflict, gin.H{
			"error": "no AI provider configured — add a provider key in Settings to import PDFs or photos",
			"code":  "AI_IMPORT_UNAVAILABLE",
		})
		return
	}
	doc := ingestion.Document{
		Filename: fileHeader.Filename,
		MIME:     fileHeader.Header.Get("Content-Type"),
		Data:     data,
	}
	res, err := h.svc.ExtractAndStageWith(c.Request.Context(), userID, id, doc, extractor, &now, c.PostForm("allow_duplicate") == "true")
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// ImportCommit applies the rows staged by a prior ImportExtract call. No second
// extractor egress — the staged rows are re-validated, deduped, and inserted.
func (h *TransactionHandler) ImportCommit(c *gin.Context) {
	jobID, err := strconv.ParseInt(c.Param("job_id"), 10, 64)
	if err != nil || jobID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid job id", "code": "INVALID_REQUEST"})
		return
	}
	var payload struct {
		service.ImportReview
		RowCategories map[string]int64 `json:"row_categories,omitempty"`
	}
	if c.Request.ContentLength != 0 && c.ShouldBindJSON(&payload) != nil {
		c.JSON(400, gin.H{"error": "Invalid review", "code": "INVALID_REQUEST"})
		return
	}
	res, err := h.svc.Reviewing(payload.ImportReview).CommitJobWithChoices(c.Request.Context(), auth.MustUserID(c.Request.Context()), jobID, payload.RowCategories)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// writeImportError maps AI-import domain + extraction errors to HTTP codes.
func (h *TransactionHandler) writeImportError(c *gin.Context, err error) {
	var dup *service.DuplicateStatementError
	switch {
	case errors.Is(err, service.ErrDifferenceChanged):
		c.JSON(409, gin.H{"error": "The records changed or the link cannot be verified. Review again.", "code": "REVIEW_CHANGED"})
	case errors.As(err, &dup):
		c.JSON(http.StatusConflict, gin.H{
			"error": dup.Error() + " — nothing was sent to your AI provider",
			"code":  "DUPLICATE_STATEMENT",
			"prior": dup.Prior,
		})
	case errors.Is(err, ingestion.ErrUnsupportedMediaType):
		c.JSON(http.StatusUnsupportedMediaType, gin.H{"error": err.Error(), "code": "IMPORT_UNSUPPORTED_TYPE"})
	case errors.Is(err, ingestion.ErrEncryptedPDF):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "IMPORT_ENCRYPTED"})
	case errors.Is(err, ingestion.ErrInvalidPDF):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "IMPORT_INVALID_FILE"})
	case errors.Is(err, ingestion.ErrPDFToolsUnavailable):
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "PDF tools are not available in this server image", "code": "IMPORT_TOOLS_UNAVAILABLE"})
	case errors.Is(err, ingestion.ErrIncompleteExtraction):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "IMPORT_INCOMPLETE_EXTRACTION"})
	case errors.Is(err, ingestion.ErrEmptyExtraction):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "no transactions could be read from this document — try a clearer file", "code": "IMPORT_EMPTY_EXTRACTION"})
	case errors.Is(err, service.ErrImportFileTooLarge):
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": err.Error(), "code": "FILE_TOO_LARGE"})
	case errors.Is(err, service.ErrImportConsentMissing):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "IMPORT_CONSENT_REQUIRED"})
	case errors.Is(err, service.ErrImportTargetChanged):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "AI_TARGET_CHANGED"})
	case errors.Is(err, service.ErrImportNotConfigured):
		c.JSON(http.StatusConflict, gin.H{"error": "statement extraction is not configured. Ask an administrator to choose a connection in Settings.", "code": "AI_IMPORT_UNAVAILABLE"})
	case errors.Is(err, ai.ErrUnauthorized):
		c.JSON(http.StatusBadGateway, gin.H{"error": "the selected connection rejected its saved key — ask an administrator to update it in Settings", "code": "AI_PROVIDER_UNAUTHORIZED"})
	case errors.Is(err, service.ErrImportStagingUnavailable):
		c.JSON(http.StatusNotImplemented, gin.H{"error": err.Error(), "code": "AI_IMPORT_UNAVAILABLE"})
	case errors.Is(err, service.ErrImportJobNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "IMPORT_JOB_NOT_FOUND"})
	case errors.Is(err, service.ErrImportJobDiscarded):
		c.JSON(http.StatusConflict, gin.H{"error": "This preview was discarded. Choose the file again to start a new extraction.", "code": "IMPORT_JOB_DISCARDED"})
	case errors.Is(err, service.ErrImportBlocked):
		c.JSON(http.StatusConflict, gin.H{"error": "This preview has blocking checks and cannot be committed. Discard it or choose a corrected file.", "code": "IMPORT_BLOCKED"})
	case errors.Is(err, service.ErrImportAckRequired):
		c.JSON(http.StatusConflict, gin.H{"error": "Review the low-confidence rows and any unverified statement checks, confirm them, and try again.", "code": "IMPORT_ACK_REQUIRED"})
	case errors.Is(err, service.ErrImportCategoryRequired):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": err.Error(), "code": "IMPORT_CATEGORY_REQUIRED"})
	case errors.Is(err, service.ErrImportNotUndoable):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "IMPORT_NOT_UNDOABLE"})
	case errors.Is(err, service.ErrImportJobNotPending):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "IMPORT_JOB_NOT_PENDING"})
	default:
		h.writeServiceError(c, err)
	}
}

// writeImportParseError maps ingestion parse failures to 400s with a machine
// code the UI can branch on (e.g. IMPORT_UNMAPPABLE → show column pickers).
func (h *TransactionHandler) writeImportParseError(c *gin.Context, err error) {
	var unmappable *ingestion.UnmappableError
	switch {
	case errors.As(err, &unmappable):
		c.JSON(http.StatusBadRequest, gin.H{
			"error":   unmappable.Error(),
			"code":    "IMPORT_UNMAPPABLE",
			"headers": unmappable.Headers,
			"missing": unmappable.Missing,
		})
	case errors.Is(err, ingestion.ErrEmptyFile), errors.Is(err, ingestion.ErrNoDataRows):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "IMPORT_EMPTY"})
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "IMPORT_PARSE_ERROR"})
	}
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

func (h *TransactionHandler) Evidence(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	ctx := c.Request.Context()
	user := auth.MustUserID(ctx)
	if c.Request.Method == http.MethodPost {
		var in service.EvidenceChoice
		if c.ShouldBindJSON(&in) != nil {
			c.JSON(400, gin.H{"error": "Invalid choice", "code": "INVALID_REQUEST"})
			return
		}
		if err := h.svc.ChooseEvidence(ctx, user, id, in); err != nil {
			h.writeImportError(c, err)
			return
		}
	}
	rows, err := h.svc.Evidence(ctx, user, id)
	if err != nil {
		h.writeImportError(c, err)
		return
	}
	c.JSON(200, gin.H{"data": rows, "total": len(rows)})
}
