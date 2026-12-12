package handler

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service/auth"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

type PlaidHandler struct {
	svc *plaidsvc.Service
	// env gates the sandbox-only reset-login endpoint (#364 acceptance
	// tests). Plaid itself already rejects that call outside sandbox; this
	// is a fast, clear 404 instead of a round trip to find that out.
	env string
}

func NewPlaidHandler(s *plaidsvc.Service, plaidEnv string) *PlaidHandler {
	return &PlaidHandler{svc: s, env: plaidEnv}
}

// Register wires the Plaid Link flow under the secured /api/v1 group.
// The service may be unconfigured on instances without PLAID_CLIENT_ID; in
// that case the handlers 503 with a clear code so the frontend can hide
// the Connect button.
func (h *PlaidHandler) Register(g *gin.RouterGroup) {
	g.POST("/plaid/institutions/search", h.SearchInstitutions)
	g.POST("/plaid/link/token", h.CreateLinkToken)
	g.POST("/plaid/link/exchange", h.ExchangePublicToken)
	g.GET("/plaid/items", h.ListItems)
	g.DELETE("/plaid/items/:item_id", h.DisconnectItem)
	g.POST("/plaid/items/:item_id/sync", h.SyncItem)
	g.GET("/plaid/items/:item_id/relink", h.RelinkReview)
	g.POST("/plaid/items/:item_id/relink", h.ConfirmRelink)
	g.POST("/plaid/items/:item_id/sync-accounts", h.SyncAccounts)
	g.POST("/plaid/items/:item_id/sync-transactions", h.SyncTransactions)
	g.POST("/plaid/items/:item_id/archived-history", h.RecoverArchivedHistory)
	g.POST("/plaid/items/:item_id/archived-history/undo", h.UndoRecoveredHistory)
	g.POST("/plaid/items/:item_id/sync-investment-transactions", h.SyncInvestmentTransactions)
	g.POST("/plaid/items/:item_id/sync-holdings", h.SyncHoldings)
	g.GET("/plaid/items/:item_id/errors", h.ListSyncErrors)
	g.POST("/plaid/errors/:error_id/retry", h.RetrySyncError)
	g.POST("/plaid/errors/:error_id/dismiss", h.DismissSyncError)
	g.POST("/plaid/items/:item_id/sandbox/reset-login", h.ResetSandboxItemLogin)
}

func (h *PlaidHandler) SearchInstitutions(c *gin.Context) {
	var req struct {
		Query string `json:"query"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Query) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Enter an institution name.", "code": "INVALID_REQUEST"})
		return
	}
	institutions, err := h.svc.SearchInstitutions(c.Request.Context(), strings.TrimSpace(req.Query))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": institutions})
}

type createLinkTokenRequest struct {
	PlaidItemID   string `json:"plaid_item_id"`
	InstitutionID string `json:"institution_id"`
}

func (h *PlaidHandler) CreateLinkToken(c *gin.Context) {
	userID := auth.MustUserID(c.Request.Context())

	var req createLinkTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid Link request.", "code": "INVALID_REQUEST"})
		return
	}
	institutionID := strings.TrimSpace(req.InstitutionID)
	if (req.PlaidItemID == "") == (institutionID == "") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Select an institution for a new connection or an existing connection to update.", "code": "INVALID_REQUEST"})
		return
	}

	var (
		tok plaidsvc.LinkToken
		err error
	)
	if req.PlaidItemID != "" {
		tok, err = h.svc.CreateUpdateLinkToken(c.Request.Context(), userID, req.PlaidItemID)
	} else {
		tok, err = h.svc.CreateLinkToken(c.Request.Context(), userID, institutionID)
	}
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"data": gin.H{
			"link_token": tok.Token,
			"expiration": tok.Expiration,
		},
	})
}

// ResetSandboxItemLogin forces the item into ITEM_LOGIN_REQUIRED via
// Plaid's sandbox-only endpoint, so acceptance tests can exercise the #364
// re-auth flow deterministically. 404s on any non-sandbox instance.
func (h *PlaidHandler) ResetSandboxItemLogin(c *gin.Context) {
	if h.env != "" && h.env != "sandbox" {
		c.JSON(http.StatusNotFound, gin.H{"error": "not found", "code": "NOT_FOUND"})
		return
	}
	plaidItemID := c.Param("item_id")
	if plaidItemID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "item_id is required", "code": "INVALID_REQUEST"})
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	if err := h.svc.ResetSandboxItemLogin(c.Request.Context(), userID, plaidItemID); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

type exchangePublicTokenRequest struct {
	PublicToken string `json:"public_token"`
}

func (h *PlaidHandler) ExchangePublicToken(c *gin.Context) {
	var req exchangePublicTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	item, err := h.svc.ExchangePublicToken(c.Request.Context(), userID, req.PublicToken)
	if err != nil {
		h.writeError(c, err)
		return
	}
	// Deliberately narrow response shape: callers should not need (or want)
	// the access_token or any other internal fields. item_id is enough to
	// reference this connection in subsequent calls.
	c.JSON(http.StatusCreated, gin.H{
		"data": gin.H{
			"id":          item.ID,
			"item_id":     item.PlaidItemID,
			"institution": item.InstitutionName,
			"status":      item.Status,
		},
	})
}

func (h *PlaidHandler) SyncItem(c *gin.Context) {
	userID := auth.MustUserID(c.Request.Context())
	if err := h.svc.SyncItem(c.Request.Context(), userID, c.Param("item_id")); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// SyncAccounts pulls /accounts/get (+ best-effort /identity/get) for the
// given item and upserts matching accounts rows. Response is intentionally
// narrow: counts and enabled sync products, without account details.
func (h *PlaidHandler) SyncAccounts(c *gin.Context) {
	plaidItemID := c.Param("item_id")
	if plaidItemID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "item_id is required", "code": "INVALID_REQUEST"})
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	result, err := h.svc.SyncAccounts(c.Request.Context(), userID, plaidItemID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

// SyncTransactions runs /transactions/sync for the given item, persisting
// added transactions and the resulting cursor. Response is a narrow
// {inserted, modified, removed, failed} count — never the transactions
// themselves. failed > 0 means rows landed in plaid_sync_errors; see
// GET /plaid/items/:id/errors.
func (h *PlaidHandler) SyncTransactions(c *gin.Context) {
	plaidItemID := c.Param("item_id")
	if plaidItemID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "item_id is required", "code": "INVALID_REQUEST"})
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	result, err := h.svc.SyncTransactions(c.Request.Context(), userID, plaidItemID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"data": gin.H{
			"inserted": result.Inserted,
			"modified": result.Modified,
			"removed":  result.Removed,
			"failed":   result.Failed,
		},
	})
}

// SyncInvestmentTransactions drains /investments/transactions/get for
// the item, writing paired-row trades or single-leg cash rows (#238).
// Response mirrors SyncTransactions: a narrow counts envelope.
func (h *PlaidHandler) SyncInvestmentTransactions(c *gin.Context) {
	plaidItemID := c.Param("item_id")
	if plaidItemID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "item_id is required", "code": "INVALID_REQUEST"})
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	result, err := h.svc.SyncInvestmentTransactions(c.Request.Context(), userID, plaidItemID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

// SyncHoldings pulls a /investments/holdings/get snapshot and adjusts
// positions on disagreement (ADR-0013 §3 — no synthetic transactions).
func (h *PlaidHandler) SyncHoldings(c *gin.Context) {
	plaidItemID := c.Param("item_id")
	if plaidItemID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "item_id is required", "code": "INVALID_REQUEST"})
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	result, err := h.svc.SyncHoldings(c.Request.Context(), userID, plaidItemID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

// ListItems returns the user's linked Plaid items for the Settings page,
// each annotated with its unresolved DLQ count so the UI can render the
// ⚠️ badge in one round trip (no per-item N+1). AccessToken is never
// included — model.PlaidItem has `json:"-"` on AccessTokenEnc.
func (h *PlaidHandler) ListItems(c *gin.Context) {
	userID := auth.MustUserID(c.Request.Context())
	items, err := h.svc.ListItemsWithSyncErrors(c.Request.Context(), userID)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": items, "total": len(items)})
}

// ListSyncErrors returns the DLQ rows for one Plaid item. Query parameter
// ?status=unresolved (default) hides retried/dismissed rows; ?status=all
// returns the full history. The raw_payload is the full Plaid transaction
// JSON, echoed back so the modal can show it as-is.
func (h *PlaidHandler) ListSyncErrors(c *gin.Context) {
	plaidItemID := c.Param("item_id")
	if plaidItemID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "item_id is required", "code": "INVALID_REQUEST"})
		return
	}
	// Default to unresolved-only — the badge-driven flow wants actionable
	// rows. ?status=all opens the door for an audit view later.
	var unresolvedOnly bool
	switch c.Query("status") {
	case "", "unresolved":
		unresolvedOnly = true
	case "all":
		unresolvedOnly = false
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "status must be 'unresolved' or 'all'", "code": "INVALID_REQUEST"})
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	rows, err := h.svc.ListSyncErrors(c.Request.Context(), userID, plaidItemID, unresolvedOnly)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows, "total": len(rows)})
}

// RetrySyncError replays the row's raw_payload through the same mapping
// path as a live sync. On success the row is marked resolved=retried_ok
// (204). On a known replay failure (payload still bad) the row stays
// unresolved and the handler returns 422 so the UI can keep the row in
// the list.
func (h *PlaidHandler) RetrySyncError(c *gin.Context) {
	id, ok := parseErrorID(c)
	if !ok {
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	if err := h.svc.RetrySyncError(c.Request.Context(), userID, id); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// DismissSyncError marks the row resolved=dismissed without replaying it.
// 204 on success; 404 if the row is missing or already resolved.
func (h *PlaidHandler) DismissSyncError(c *gin.Context) {
	id, ok := parseErrorID(c)
	if !ok {
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	if err := h.svc.DismissSyncError(c.Request.Context(), userID, id); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// parseErrorID extracts and validates the :error_id path param.
// Writes the 400 response itself; returns ok=false when invalid.
func parseErrorID(c *gin.Context) (int64, bool) {
	raw := c.Param("error_id")
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "error_id must be a positive integer", "code": "INVALID_REQUEST"})
		return 0, false
	}
	return id, true
}

// DisconnectItem stops syncing an Item. An explicit undo returns the original
// connection so the caller can resume its normal sync.
func (h *PlaidHandler) DisconnectItem(c *gin.Context) {
	plaidItemID := c.Param("item_id")
	if plaidItemID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "item_id is required", "code": "INVALID_REQUEST"})
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	if c.Query("undo_replacement") == "true" {
		originalID, err := h.svc.UndoReplacement(c.Request.Context(), userID, plaidItemID)
		if err != nil {
			h.writeError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"item_id": originalID}})
		return
	}
	if err := h.svc.DisconnectItem(c.Request.Context(), userID, plaidItemID); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *PlaidHandler) RelinkReview(c *gin.Context) {
	userID := auth.MustUserID(c.Request.Context())
	review, err := h.svc.RelinkReview(c.Request.Context(), userID, c.Param("item_id"))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": review})
}

func (h *PlaidHandler) ConfirmRelink(c *gin.Context) {
	var input plaidsvc.RelinkSelection
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid match", "code": "INVALID_REQUEST"})
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	if err := h.svc.ConfirmRelink(c.Request.Context(), userID, c.Param("item_id"), input); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *PlaidHandler) RecoverArchivedHistory(c *gin.Context) {
	var input struct {
		Accounts []plaidsvc.ArchivedBankSelection `json:"accounts" binding:"required,min=1,dive"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Choose the accounts and preview to recover", "code": "INVALID_REQUEST"})
		return
	}
	result, err := h.svc.RecoverArchivedBankHistory(c.Request.Context(), auth.MustUserID(c.Request.Context()), c.Param("item_id"), input.Accounts)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": result})
}

func (h *PlaidHandler) UndoRecoveredHistory(c *gin.Context) {
	var input struct {
		ReceiptID int64 `json:"receipt_id" binding:"gt=0"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Choose the batch to undo", "code": "INVALID_REQUEST"})
		return
	}
	if err := h.svc.UndoRecoveredBankHistory(c.Request.Context(), auth.MustUserID(c.Request.Context()), c.Param("item_id"), input.ReceiptID); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *PlaidHandler) writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, plaidsvc.ErrUndoReplacementRequired),
		errors.Is(err, plaidsvc.ErrUndoReplacementChanged),
		errors.Is(err, plaidsvc.ErrOriginalConnectionUnavailable),
		errors.Is(err, plaidsvc.ErrPendingReplacementDependsOnOriginal):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "PLAID_REPLACEMENT_UNDO"})
	case errors.Is(err, plaidsvc.ErrArchiveHistoryChanged):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "ARCHIVED_HISTORY_CHANGED"})
	case errors.Is(err, plaidsvc.ErrRelinkReview), errors.Is(err, plaidsvc.ErrRelinkSelection):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "PLAID_RELINK_REVIEW"})
	case errors.Is(err, plaidsvc.ErrNotConfigured):
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": err.Error(),
			"code":  "PLAID_NOT_CONFIGURED",
		})
	case errors.Is(err, plaidsvc.ErrInvalidPublicToken):
		c.JSON(http.StatusBadRequest, gin.H{
			"error": err.Error(),
			"code":  "INVALID_REQUEST",
		})
	case errors.Is(err, plaidsvc.ErrUnsupportedInstitution):
		c.JSON(http.StatusBadRequest, gin.H{
			"error": "This institution does not support transactions or investment holdings through Plaid.",
			"code":  "INVALID_REQUEST",
		})
	case errors.Is(err, plaidsvc.ErrItemNotFound):
		c.JSON(http.StatusNotFound, gin.H{
			"error": err.Error(),
			"code":  "PLAID_ITEM_NOT_FOUND",
		})
	case errors.Is(err, plaidsvc.ErrSyncErrorNotFound):
		c.JSON(http.StatusNotFound, gin.H{
			"error": err.Error(),
			"code":  "PLAID_SYNC_ERROR_NOT_FOUND",
		})
	case errors.Is(err, plaidsvc.ErrSyncErrorReplay):
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"error": err.Error(),
			"code":  "PLAID_SYNC_ERROR_REPLAY",
		})
	default:
		c.JSON(http.StatusBadGateway, gin.H{
			"error": err.Error(),
			"code":  "PLAID_UPSTREAM",
		})
	}
}
