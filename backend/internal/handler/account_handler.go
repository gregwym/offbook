package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/apierror"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

type AccountHandler struct {
	svc *service.AccountService
}

func NewAccountHandler(s *service.AccountService) *AccountHandler {
	return &AccountHandler{svc: s}
}

// Register attaches account routes to the given /api/v1 group.
func (h *AccountHandler) Register(g *gin.RouterGroup) {
	g.POST("/accounts", h.Create)
	g.GET("/accounts", h.List)
	g.GET("/accounts/:id", h.Get)
	g.PATCH("/accounts/:id", h.Update)
	g.DELETE("/accounts/:id", h.Delete)
	g.GET("/accounts/:id/identity", h.Identity)
	g.PATCH("/accounts/:id/identity", h.SaveIdentity)
	g.POST("/accounts/:id/balance", h.UpdateBalance)
	g.PUT("/accounts/:id/holding-choice", h.ChooseHolding)
	g.POST("/accounts/:id/reconciliation/adjustment", h.ConfirmDifference)
	g.POST("/accounts/:id/reconciliation/statement", h.CardStatement)
}

// JSON request shape for POST /accounts. The wire field `balance` becomes
// the opening cash position quantity per ADR-0013 — there is no scalar
// balance column anymore.
type createAccountRequest struct {
	Name                string           `json:"name"`
	InstitutionSlug     string           `json:"institution_slug"`
	AccountType         string           `json:"account_type"`
	Currency            string           `json:"currency"`
	Balance             *decimal.Decimal `json:"balance"`
	BalanceAsOf         *string          `json:"balance_as_of"`
	LastFour            *string          `json:"last_four"`
	IsActive            *bool            `json:"is_active"`
	TaxTreatment        *string          `json:"tax_treatment"`
	Unsecured           *bool            `json:"unsecured"`
	FixedAssetAccountID json.RawMessage  `json:"fixed_asset_account_id"`
}

func (h *AccountHandler) Create(c *gin.Context) {
	var req createAccountRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	in := service.CreateAccountInput{
		Name:            req.Name,
		InstitutionSlug: req.InstitutionSlug,
		AccountType:     req.AccountType,
		Currency:        req.Currency,
		LastFour:        req.LastFour,
		IsActive:        req.IsActive,
		TaxTreatment:    req.TaxTreatment,
		Unsecured:       req.Unsecured,
	}
	if req.Balance != nil {
		in.OpeningBalance = *req.Balance
	}
	if len(req.FixedAssetAccountID) > 0 && string(req.FixedAssetAccountID) != "null" {
		var link int64
		if err := json.Unmarshal(req.FixedAssetAccountID, &link); err != nil || link <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "fixed_asset_account_id must be a fixed asset account id", "code": "INVALID_ACCOUNT"})
			return
		}
		in.FixedAssetAccountID = &link
	}
	if req.BalanceAsOf != nil && *req.BalanceAsOf != "" {
		d, err := time.Parse("2006-01-02", *req.BalanceAsOf)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "balance_as_of must be YYYY-MM-DD", "code": "INVALID_REQUEST"})
			return
		}
		in.BalanceAsOf = &d
	}
	a, err := h.svc.Create(c.Request.Context(), auth.MustUserID(c.Request.Context()), in)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": a})
}

func (h *AccountHandler) Get(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	a, err := h.svc.OwnerDetail(c.Request.Context(), auth.MustUserID(c.Request.Context()), id)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": a})
}

func (h *AccountHandler) List(c *gin.Context) {
	f := repository.AccountFilter{
		InstitutionSlug: c.Query("institution_slug"),
		AccountType:     c.Query("account_type"),
	}
	if v := c.Query("is_active"); v != "" {
		switch v {
		case "true":
			t := true
			f.IsActive = &t
		case "false":
			fv := false
			f.IsActive = &fv
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": "is_active must be true or false", "code": "INVALID_REQUEST"})
			return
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

	ctx := c.Request.Context()
	var accounts any
	var total int64
	var err error
	if f.IsActive != nil && !*f.IsActive {
		accounts, total, err = h.svc.ListHidden(ctx, auth.MustUserID(ctx), f)
	} else {
		accounts, total, err = h.svc.ListResponse(ctx, auth.MustUserID(ctx), f)
	}
	if err != nil {
		apierror.Internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"data":   accounts,
		"total":  total,
		"limit":  resolvedLimit(f.Limit),
		"offset": f.Offset,
	})
}

// updateAccountRequest excludes balance — per ADR-0013 balance is derived
// from positions × prices. To change balance, write a transaction (cash
// account) or upsert the position (trade leg).
type updateAccountRequest struct {
	Name                *string         `json:"name"`
	InstitutionSlug     *string         `json:"institution_slug"`
	AccountType         *string         `json:"account_type"`
	Currency            *string         `json:"currency"`
	LastFour            *string         `json:"last_four"`
	IsActive            *bool           `json:"is_active"`
	TaxTreatment        *string         `json:"tax_treatment"`
	Unsecured           *bool           `json:"unsecured"`
	FixedAssetAccountID json.RawMessage `json:"fixed_asset_account_id"`
}

func (h *AccountHandler) Update(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var req updateAccountRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	in := service.UpdateAccountInput{
		Name: req.Name, InstitutionSlug: req.InstitutionSlug, AccountType: req.AccountType,
		Currency: req.Currency, LastFour: req.LastFour, IsActive: req.IsActive,
		TaxTreatment: req.TaxTreatment, Unsecured: req.Unsecured,
	}
	if req.FixedAssetAccountID != nil {
		if string(req.FixedAssetAccountID) == "null" {
			in.ClearFixedAssetAccountID = true
		} else {
			var link int64
			if err := json.Unmarshal(req.FixedAssetAccountID, &link); err != nil || link <= 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": "fixed_asset_account_id must be a fixed asset account id", "code": "INVALID_ACCOUNT"})
				return
			}
			in.FixedAssetAccountID = &link
		}
	}
	a, err := h.svc.Update(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, in)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": a})
}

func (h *AccountHandler) Delete(c *gin.Context) {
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

// updateBalanceRequest is a user-reported balance for a manual account
// (#504). Balance is signed like the account's displayed balance; as_of is
// "YYYY-MM-DD" and defaults to today.
type updateBalanceRequest struct {
	Balance *decimal.Decimal `json:"balance"`
	AsOf    *string          `json:"as_of"`
}

func (h *AccountHandler) UpdateBalance(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var req updateBalanceRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	if req.Balance == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "balance is required", "code": "INVALID_REQUEST"})
		return
	}
	in := service.UpdateBalanceInput{Balance: *req.Balance}
	if req.AsOf != nil && *req.AsOf != "" {
		d, err := time.Parse("2006-01-02", *req.AsOf)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "as_of must be YYYY-MM-DD", "code": "INVALID_REQUEST"})
			return
		}
		in.AsOf = &d
	}
	res, err := h.svc.UpdateBalance(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, in)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// Identity is the only read of an account's holder and full numbers. Account
// lists, reports, MCP and AI requests never include them.
func (h *AccountHandler) Identity(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	out, err := h.svc.Identity(c.Request.Context(), auth.MustUserID(c.Request.Context()), id)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (h *AccountHandler) SaveIdentity(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var req model.AccountIdentityChanges
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	out, err := h.svc.SaveIdentity(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, req)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}

func (h *AccountHandler) writeServiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrDifferenceChanged):
		c.JSON(http.StatusConflict, gin.H{"error": "Review the updated difference before confirming.", "code": "DIFFERENCE_CHANGED"})
	case errors.Is(err, service.ErrAccountNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "ACCOUNT_NOT_FOUND"})
	case errors.Is(err, service.ErrEmptyName),
		errors.Is(err, service.ErrEmptyInstitution),
		errors.Is(err, service.ErrInvalidType),
		errors.Is(err, service.ErrInvalidCurrency),
		errors.Is(err, service.ErrInvalidLastFour),
		errors.Is(err, service.ErrInvalidTaxTreatment),
		errors.Is(err, service.ErrInvalidFixedAssetLink),
		errors.Is(err, service.ErrOnlyLoanFixedAsset),
		errors.Is(err, service.ErrUnsecuredWithAsset),
		errors.Is(err, service.ErrInvalidAccount):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_ACCOUNT"})
	case errors.Is(err, service.ErrBalanceAsOfInFuture), errors.Is(err, service.ErrBalanceNeedsHoldings):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
	default:
		apierror.Internal(c, err)
	}
}

func (h *AccountHandler) ChooseHolding(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var req service.HoldingChoice
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Review the current holding first.", "code": "INVALID_REQUEST"})
		return
	}
	err := h.svc.ChooseHolding(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, req)
	if errors.Is(err, service.ErrDifferenceChanged) {
		c.JSON(http.StatusConflict, gin.H{"error": "Holding changed. Refresh before saving.", "code": "HOLDING_CHANGED"})
		return
	}
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func parseID(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "id must be a positive integer", "code": "INVALID_REQUEST"})
		return 0, false
	}
	return id, true
}

func resolvedLimit(requested int) int {
	if requested <= 0 {
		return 50
	}
	if requested > 200 {
		return 200
	}
	return requested
}

func (h *AccountHandler) CardStatement(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var req service.CardStatementInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Check the statement date and balance.", "code": "INVALID_REQUEST"})
		return
	}
	preview, err := h.svc.CardStatement(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, req)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": preview})
}

func (h *AccountHandler) ConfirmDifference(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var req service.DifferencePreview
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Review a current difference first.", "code": "INVALID_REQUEST"})
		return
	}
	row, err := h.svc.ConfirmDifference(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, req)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": row})
}
