package handler

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/apierror"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/household"
)

type HouseholdHandler struct {
	svc *household.Service
}

func NewHouseholdHandler(s *household.Service) *HouseholdHandler {
	return &HouseholdHandler{svc: s}
}

// Register attaches routes to the authenticated /api/v1 group.
//
//	POST   /household                     create
//	GET    /household                     the user's household and its members
//	PATCH  /household                     rename (owner)
//	DELETE /household                     dissolve (owner)
//	POST   /household/invites             mint invite token (owner)
//	POST   /invites/accept                join with an invite token
//	DELETE /household/members/me          leave
//	PATCH  /household/members/:userID     change role (owner)
//	DELETE /household/members/:userID     remove (owner)
//	POST   /household/transfer-owner      hand over ownership (owner)
//
//	GET    /accounts/:id/shares           what the household sees of an account
//	PUT    /accounts/:id/shares           set or clear it
//	GET    /household/account-shares      my accounts and their levels
//	GET    /household/accounts/:id/transactions  one fully visible account's ledger
//
// A person is in one household at most, so the paths do not name it. Leaving,
// dissolving and sharing also take household_id, the one the page showed: they
// answer 409 when the person is in another one by now.
func (h *HouseholdHandler) Register(g *gin.RouterGroup) {
	g.POST("/household", h.Create)
	g.GET("/household", h.Get)
	g.PATCH("/household", h.Rename)
	g.DELETE("/household", h.Dissolve)
	g.POST("/household/invites", h.CreateInvite)
	g.POST("/invites/accept", h.AcceptInvite)
	g.DELETE("/household/members/me", h.LeaveSelf)
	g.PATCH("/household/members/:userID", h.UpdateMemberRole)
	g.DELETE("/household/members/:userID", h.RemoveMember)
	g.POST("/household/transfer-owner", h.TransferOwner)

	g.GET("/accounts/:id/shares", h.ListShares)
	g.PUT("/accounts/:id/shares", h.SetShare)
	g.GET("/household/account-shares", h.AccountShares)
	g.GET("/household/accounts/:id/transactions", h.AccountTransactions)
}

// --- request shapes ---

type householdNameRequest struct {
	Name string `json:"name"`
}

type createInviteRequest struct {
	Role string `json:"role"`
}

// The token is in the body, because the server logs every path.
type acceptInviteRequest struct {
	Token string `json:"token" binding:"required"`
}

type setShareRequest struct {
	HouseholdID int64  `json:"household_id" binding:"required"`
	Visibility  string `json:"visibility"`
}

type updateMemberRoleRequest struct {
	Role string `json:"role"`
}

type transferOwnerRequest struct {
	UserID int64 `json:"user_id"`
}

// --- handlers ---

func (h *HouseholdHandler) Create(c *gin.Context) {
	var req householdNameRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	hh, err := h.svc.Create(c.Request.Context(), auth.MustUserID(c.Request.Context()), req.Name)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": hh})
}

func (h *HouseholdHandler) Get(c *gin.Context) {
	detail, err := h.svc.Get(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": detail})
}

func (h *HouseholdHandler) Rename(c *gin.Context) {
	var req householdNameRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	hh, err := h.svc.Rename(c.Request.Context(), auth.MustUserID(c.Request.Context()), req.Name)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": hh})
}

func (h *HouseholdHandler) Dissolve(c *gin.Context) {
	seen, ok := seenHousehold(c)
	if !ok {
		return
	}
	if err := h.svc.Dissolve(c.Request.Context(), auth.MustUserID(c.Request.Context()), seen); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *HouseholdHandler) CreateInvite(c *gin.Context) {
	var req createInviteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		// Empty body is allowed — role defaults to contributor.
		req = createInviteRequest{}
	}
	res, err := h.svc.CreateInvite(c.Request.Context(), auth.MustUserID(c.Request.Context()), req.Role)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": res})
}

func (h *HouseholdHandler) AcceptInvite(c *gin.Context) {
	var req acceptInviteRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	res, err := h.svc.AcceptInvite(c.Request.Context(), auth.MustUserID(c.Request.Context()), req.Token)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

func (h *HouseholdHandler) LeaveSelf(c *gin.Context) {
	seen, ok := seenHousehold(c)
	if !ok {
		return
	}
	if err := h.svc.Leave(c.Request.Context(), auth.MustUserID(c.Request.Context()), seen); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *HouseholdHandler) UpdateMemberRole(c *gin.Context) {
	targetUserID, err := strconv.ParseInt(c.Param("userID"), 10, 64)
	if err != nil || targetUserID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "userID must be a positive integer", "code": "INVALID_REQUEST"})
		return
	}
	var req updateMemberRoleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	mem, err := h.svc.UpdateMemberRole(c.Request.Context(), auth.MustUserID(c.Request.Context()), targetUserID, req.Role)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": mem})
}

func (h *HouseholdHandler) RemoveMember(c *gin.Context) {
	targetUserID, err := strconv.ParseInt(c.Param("userID"), 10, 64)
	if err != nil || targetUserID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "userID must be a positive integer", "code": "INVALID_REQUEST"})
		return
	}
	if err := h.svc.RemoveMember(c.Request.Context(), auth.MustUserID(c.Request.Context()), targetUserID); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *HouseholdHandler) TransferOwner(c *gin.Context) {
	var req transferOwnerRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	if req.UserID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "user_id must be a positive integer", "code": "INVALID_REQUEST"})
		return
	}
	if err := h.svc.TransferOwner(c.Request.Context(), auth.MustUserID(c.Request.Context()), req.UserID); err != nil {
		h.writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (h *HouseholdHandler) ListShares(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	shares, err := h.svc.ListShares(c.Request.Context(), auth.MustUserID(c.Request.Context()), id)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": shares, "total": int64(len(shares))})
}

func (h *HouseholdHandler) SetShare(c *gin.Context) {
	accountID, ok := parseID(c)
	if !ok {
		return
	}
	var req setShareRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	share, err := h.svc.SetShare(c.Request.Context(), auth.MustUserID(c.Request.Context()), accountID, req.HouseholdID, req.Visibility)
	if err != nil {
		h.writeError(c, err)
		return
	}
	if share == nil {
		// Visibility==private → row cleared (idempotent).
		c.Status(http.StatusNoContent)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": share})
}

// AccountShares handles GET /household/account-shares: the caller's own
// visible accounts with the level their household sees of each.
func (h *HouseholdHandler) AccountShares(c *gin.Context) {
	rows, err := h.svc.AccountVisibilities(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rows, "total": int64(len(rows))})
}

// AccountTransactions handles GET /household/accounts/:id/transactions: one
// page of a fully visible shared account's ledger, read-only.
func (h *HouseholdHandler) AccountTransactions(c *gin.Context) {
	accountID, ok := parseID(c)
	if !ok {
		return
	}
	limit, offset, ok := readReportPage(c)
	if !ok {
		return
	}
	page, err := h.svc.AccountLedger(c.Request.Context(), auth.MustUserID(c.Request.Context()), accountID, limit, offset)
	if err != nil {
		h.writeError(c, err)
		return
	}
	c.JSON(http.StatusOK, page)
}

// seenHousehold reads the household that the page showed.
func seenHousehold(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Query("household_id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "household_id must be a positive integer", "code": "INVALID_REQUEST"})
		return 0, false
	}
	return id, true
}

// writeError maps household domain errors to HTTP status codes.
func (h *HouseholdHandler) writeError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, household.ErrInviteNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "INVITE_NOT_FOUND"})
	case errors.Is(err, service.ErrNoHousehold),
		errors.Is(err, household.ErrAccountNotOwned),
		errors.Is(err, household.ErrAccountNotVisible):
		// Treat as 404 so non-members can't fingerprint existence.
		c.JSON(http.StatusNotFound, gin.H{"error": "not found", "code": "NOT_FOUND"})
	case errors.Is(err, household.ErrForbidden):
		c.JSON(http.StatusForbidden, gin.H{"error": err.Error(), "code": "FORBIDDEN"})
	case errors.Is(err, household.ErrLastOwner):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "LAST_OWNER"})
	case errors.Is(err, household.ErrChanged):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "HOUSEHOLD_CHANGED"})
	case errors.Is(err, household.ErrCannotModifySelf):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "CANNOT_MODIFY_SELF"})
	case errors.Is(err, household.ErrMemberNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "MEMBER_NOT_FOUND"})
	case errors.Is(err, household.ErrAlreadyMember):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "ALREADY_MEMBER"})
	case errors.Is(err, household.ErrInviteAlreadyAccepted):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "INVITE_ACCEPTED"})
	case errors.Is(err, household.ErrInviteExpired):
		c.JSON(http.StatusGone, gin.H{"error": err.Error(), "code": "INVITE_EXPIRED"})
	case errors.Is(err, household.ErrEmptyName),
		errors.Is(err, household.ErrInvalidRole),
		errors.Is(err, household.ErrCannotPromoteToOwner),
		errors.Is(err, household.ErrInvalidVisibility):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
	default:
		apierror.Internal(c, err)
	}
}
