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
	g.POST("/plaid/link/token", h.CreateLinkToken)
	g.POST("/plaid/link/exchange", h.ExchangePublicToken)
	g.GET("/plaid/items", h.ListItems)
	g.DELETE("/plaid/items/:item_id", h.DisconnectItem)
	g.POST("/plaid/items/:item_id/sync", h.SyncItem)
	g.PATCH("/plaid/items/:item_id/preferences", h.UpdateItemPreferences)
	g.GET("/plaid/items/:item_id/relink", h.RelinkReview)
	g.POST("/plaid/items/:item_id/relink", h.ConfirmRelink)
	g.GET("/plaid/items/:item_id/errors", h.ListSyncErrors)
	g.POST("/plaid/errors/:error_id/retry", h.RetrySyncError)
	g.POST("/plaid/errors/:error_id/dismiss", h.DismissSyncError)
	if h.env == "sandbox" {
		g.POST("/plaid/items/:item_id/sandbox/reset-login", h.ResetSandboxItemLogin)
	}
}

type createLinkTokenRequest struct {
	PlaidItemID string               `json:"plaid_item_id"`
	Product     plaidsvc.LinkProduct `json:"product"`
}

func (h *PlaidHandler) CreateLinkToken(c *gin.Context) {
	userID := auth.MustUserID(c.Request.Context())

	var req createLinkTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid Link request.", "code": "INVALID_REQUEST"})
		return
	}
	req.PlaidItemID = strings.TrimSpace(req.PlaidItemID)
	newLink := req.Product == plaidsvc.LinkTransactions || req.Product == plaidsvc.LinkInvestments
	if (req.PlaidItemID == "" && !newLink) || (req.PlaidItemID != "" && req.Product != "") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid Link request.", "code": "INVALID_REQUEST"})
		return
	}

	var (
		tok plaidsvc.LinkToken
		err error
	)
	if req.PlaidItemID != "" {
		tok, err = h.svc.CreateUpdateLinkToken(c.Request.Context(), userID, req.PlaidItemID)
	} else {
		tok, err = h.svc.CreateLinkToken(c.Request.Context(), userID, req.Product)
	}
	if err != nil {
		h.writeError(c, err)
		return
	}
	data := gin.H{"link_token": tok.Token, "expiration": tok.Expiration}
	if tok.Notice != "" {
		data["notice"] = tok.Notice
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

// ResetSandboxItemLogin forces the item into ITEM_LOGIN_REQUIRED via
// Plaid's sandbox-only endpoint, so acceptance tests can exercise the #364
// re-auth flow deterministically. Only a sandbox instance has this route.
func (h *PlaidHandler) ResetSandboxItemLogin(c *gin.Context) {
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

type updateItemPreferencesRequest struct {
	SyncPaused         *bool  `json:"sync_paused"`
	ReauthReminderDays *int64 `json:"reauth_reminder_days"`
}

// UpdateItemPreferences saves the owner's pause and reminder-delay choices
// for one of their connections. Omitted fields stay unchanged.
func (h *PlaidHandler) UpdateItemPreferences(c *gin.Context) {
	var req updateItemPreferencesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid preferences request.", "code": "INVALID_REQUEST"})
		return
	}
	userID := auth.MustUserID(c.Request.Context())
	summary, err := h.svc.UpdateItemPreferences(c.Request.Context(), userID, c.Param("item_id"), plaidsvc.ItemPreferences{
		SyncPaused:         req.SyncPaused,
		ReauthReminderDays: req.ReauthReminderDays,
	})
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": summary})
}

func (h *PlaidHandler) SyncItem(c *gin.Context) {
	userID := auth.MustUserID(c.Request.Context())
	if err := h.svc.SyncItem(c.Request.Context(), userID, c.Param("item_id")); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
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

// DisconnectItem ends an Item at Plaid and stops syncing it. An older connection to the same
// accounts takes them back on its next sync.
func (h *PlaidHandler) DisconnectItem(c *gin.Context) {
	plaidItemID := c.Param("item_id")
	if plaidItemID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "item_id is required", "code": "INVALID_REQUEST"})
		return
	}
	userID := auth.MustUserID(c.Request.Context())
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

func (h *PlaidHandler) writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, plaidsvc.ErrRelinkSelection):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "PLAID_RELINK_REVIEW"})
	case errors.Is(err, plaidsvc.ErrInvalidPreferences):
		c.JSON(http.StatusBadRequest, gin.H{
			"error": err.Error(),
			"code":  "INVALID_REQUEST",
		})
	case errors.Is(err, plaidsvc.ErrNotConfigured):
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"error": "Plaid is not configured on this instance. Ask the admin to set PLAID_CLIENT_ID and PLAID_SECRET.",
			"code":  "PLAID_NOT_CONFIGURED",
		})
	case errors.Is(err, plaidsvc.ErrInvalidPublicToken):
		c.JSON(http.StatusBadRequest, gin.H{
			"error": err.Error(),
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
