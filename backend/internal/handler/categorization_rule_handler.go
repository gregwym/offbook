package handler

import (
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

type CategorizationRuleHandler struct {
	svc *service.CategorizationRuleService
}

func NewCategorizationRuleHandler(s *service.CategorizationRuleService) *CategorizationRuleHandler {
	return &CategorizationRuleHandler{svc: s}
}

func (h *CategorizationRuleHandler) Register(g *gin.RouterGroup) {
	g.POST("/categorization-rules", h.Create)
	g.GET("/categorization-rules", h.List)
	g.GET("/categorization-rules/:id", h.Get)
	g.PATCH("/categorization-rules/:id", h.Update)
	g.DELETE("/categorization-rules/:id", h.Delete)
	g.POST("/categorization-rules/apply", h.Apply)
	g.GET("/categorization-rules/analysis", h.AnalysisStatus)
	g.POST("/categorization-rules/analysis", h.AnalysisAction)
	g.POST("/categorization-rules/preview", h.PreviewDraft)
	g.POST("/categorization-rules/reorder", h.Reorder)
	g.GET("/categorization-rules/apply-runs/latest", h.LatestApplyRun)
	g.POST("/categorization-rules/apply-runs/:id/undo", h.UndoApply)
}

// LatestApplyRun returns the caller's most recent committed apply run so the
// Rules page can keep offering Undo after a reload (#565). No run is
// {"data": null}, not a 404 — "never applied" is a normal state.
func (h *CategorizationRuleHandler) LatestApplyRun(c *gin.Context) {
	run, err := h.svc.LatestApplyRun(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	if errors.Is(err, service.ErrRuleApplyRunNotFound) {
		c.JSON(http.StatusOK, gin.H{"data": nil})
		return
	}
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": run})
}

// UndoApply reverts the caller's latest apply run (#565).
func (h *CategorizationRuleHandler) UndoApply(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	run, err := h.svc.UndoApply(c.Request.Context(), auth.MustUserID(c.Request.Context()), id)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": run})
}

type reorderRulesRequest struct {
	RuleIDs []int64 `json:"rule_ids" binding:"required"`
}

// Reorder sets the run order of all the caller's rules (first id runs
// first) and returns the rules in their new order.
func (h *CategorizationRuleHandler) Reorder(c *gin.Context) {
	var req reorderRulesRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	rules, err := h.svc.Reorder(c.Request.Context(), auth.MustUserID(c.Request.Context()), req.RuleIDs)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rules, "total": int64(len(rules))})
}

type applyRulesRequest struct {
	service.PatternRequest
	Scope  string `json:"scope"`
	DryRun bool   `json:"dry_run"`
}

// Apply runs the bulk re-categorize endpoint. Empty body defaults to
// scope="all"; explicit scope ∈ {all, uncategorized, plaid_default, organize}.
func (h *CategorizationRuleHandler) Apply(c *gin.Context) {
	var req applyRulesRequest
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
			return
		}
	}
	if req.Scope == "organize" {
		var result service.ApplyResult
		var err error
		if req.DryRun && req.Analyze {
			// Manual Organize analysis runs as a persisted background job.
			result, err = h.svc.StartAnalysisJob(c.Request.Context(), auth.MustUserID(c.Request.Context()), req.PatternRequest)
		} else {
			result, err = h.svc.Organize(c.Request.Context(), auth.MustUserID(c.Request.Context()), req.DryRun, req.PatternRequest)
		}
		if err != nil {
			var failure service.AnalysisFailure
			var selection *service.OrganizeSelectionError
			switch {
			case errors.Is(err, service.ErrPatternChanged):
				c.JSON(http.StatusConflict, gin.H{"error": service.ErrPatternChanged.Error(), "code": "PATTERN_CHANGED"})
			case errors.As(err, &selection):
				c.JSON(http.StatusUnprocessableEntity, gin.H{"error": selection.Error(), "code": "ORGANIZE_SELECTION_INVALID", "refused": selection.Refused})
			case errors.Is(err, service.ErrCategorizationSettings):
				c.JSON(http.StatusConflict, gin.H{"error": service.ErrCategorizationSettings.Error(), "code": "ANALYSIS_SETTINGS"})
			case errors.Is(err, service.ErrAnalysisBusy):
				c.JSON(http.StatusConflict, gin.H{"error": service.ErrAnalysisBusy.Error(), "code": "ANALYSIS_BUSY"})
			case errors.As(err, &failure):
				body := gin.H{"error": "Provider analysis failed", "code": failure, "pending_patterns": result.PendingPatterns}
				if result.SavedPatterns > 0 {
					body["data"] = result
				}
				c.JSON(http.StatusBadGateway, body)
			case errors.Is(err, service.ErrAnalysisSave):
				c.JSON(http.StatusInternalServerError, gin.H{"error": service.ErrAnalysisSave.Error(), "code": "ANALYSIS_SAVE", "saved_patterns": result.SavedPatterns, "pending_patterns": result.PendingPatterns})
			case req.Analyze:
				c.JSON(http.StatusInternalServerError, gin.H{"error": "History analysis failed", "code": "ANALYSIS_FAILED"})
			default:
				log.Printf("categorization: organize failed user=%d error=%v", auth.MustUserID(c.Request.Context()), err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error", "code": "INTERNAL"})
			}
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": result})
		return
	}
	run := h.svc.Apply
	if req.DryRun {
		run = h.svc.Preview
	}
	result, err := run(c.Request.Context(), auth.MustUserID(c.Request.Context()), req.Scope)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

// AnalysisStatus returns the latest persisted manual Organize analysis job so
// a page refresh, another device or restart can resume progress without
// depending on the original request.
func (h *CategorizationRuleHandler) AnalysisStatus(c *gin.Context) {
	view, err := h.svc.LatestAnalysisJob(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": view})
}

type analysisActionRequest struct {
	Action               string     `json:"action"`
	JobID                int64      `json:"job_id"`
	Reanalyze            bool       `json:"reanalyze"`
	Since                *time.Time `json:"since"`
	AnalysisKey          string     `json:"analysis_key"`
	ClassificationPrompt string     `json:"classification_prompt"`
}

// AnalysisAction starts, pauses, resumes, retries or discards the owner's
// persisted manual analysis job. Starting never waits for a provider batch in
// the HTTP request; the background worker does the paid calls.
func (h *CategorizationRuleHandler) AnalysisAction(c *gin.Context) {
	var req analysisActionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	if req.Action == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown analysis action", "code": "INVALID_REQUEST"})
		return
	}
	ctx := c.Request.Context()
	uid := auth.MustUserID(ctx)
	switch req.Action {
	case "start":
		result, err := h.svc.StartAnalysisJob(ctx, uid, service.PatternRequest{
			Analyze: true, Reanalyze: req.Reanalyze, Since: req.Since,
			AnalysisKey: req.AnalysisKey, ClassificationPrompt: req.ClassificationPrompt,
		})
		if err != nil {
			h.writeAnalysisError(c, result, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": result.AnalysisJob})
	case "pause":
		view, err := h.svc.PauseAnalysisJob(ctx, uid)
		if err != nil {
			h.writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": view})
	case "resume":
		view, err := h.svc.ResumeAnalysisJob(ctx, uid, false)
		if err != nil {
			h.writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": view})
	case "retry":
		view, err := h.svc.ResumeAnalysisJob(ctx, uid, true)
		if err != nil {
			h.writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": view})
	case "discard":
		if req.JobID <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "job_id is required", "code": "INVALID_REQUEST"})
			return
		}
		view, err := h.svc.DiscardAnalysisJob(ctx, uid, req.JobID)
		if err != nil {
			h.writeServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": view})
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "unknown analysis action", "code": "INVALID_REQUEST"})
	}
}

func (h *CategorizationRuleHandler) writeAnalysisError(c *gin.Context, result service.ApplyResult, err error) {
	var failure service.AnalysisFailure
	switch {
	case errors.Is(err, service.ErrPatternChanged):
		c.JSON(http.StatusConflict, gin.H{"error": service.ErrPatternChanged.Error(), "code": "PATTERN_CHANGED", "pending_patterns": result.PendingPatterns})
	case errors.Is(err, service.ErrCategorizationSettings):
		c.JSON(http.StatusConflict, gin.H{"error": service.ErrCategorizationSettings.Error(), "code": "ANALYSIS_SETTINGS"})
	case errors.Is(err, service.ErrAnalysisBusy):
		c.JSON(http.StatusConflict, gin.H{"error": service.ErrAnalysisBusy.Error(), "code": "ANALYSIS_BUSY"})
	case errors.As(err, &failure):
		body := gin.H{"error": "Provider analysis failed", "code": failure, "pending_patterns": result.PendingPatterns}
		if result.SavedPatterns > 0 {
			body["data"] = result
		}
		c.JSON(http.StatusBadGateway, body)
	case errors.Is(err, service.ErrAnalysisSave):
		c.JSON(http.StatusInternalServerError, gin.H{"error": service.ErrAnalysisSave.Error(), "code": "ANALYSIS_SAVE", "saved_patterns": result.SavedPatterns, "pending_patterns": result.PendingPatterns})
	default:
		h.writeServiceError(c, err)
	}
}

type previewDraftRequest struct {
	RuleID    *int64 `json:"rule_id"`
	Pattern   string `json:"pattern"`
	MatchType string `json:"match_type"`
	// CategoryID: omit or null to keep each row's category (#553).
	CategoryID *int64 `json:"category_id"`
	AssetID    *int64 `json:"asset_id"`
	// RenameMerchant: optional merchant rename on match (#534).
	RenameMerchant *string `json:"rename_merchant"`
	// HideMatches: hide matching transactions (#536).
	HideMatches bool `json:"hide_matches"`
	// MarkReviewed: mark matching transactions reviewed (#538).
	MarkReviewed bool `json:"mark_reviewed"`
	// AddTags: tags to add to matching transactions (#546).
	AddTags []string `json:"add_tags"`
	// AccountID / AmountMin / AmountMax: optional conditions (#550).
	AccountID *int64           `json:"account_id"`
	AmountMin *decimal.Decimal `json:"amount_min"`
	AmountMax *decimal.Decimal `json:"amount_max"`
	Priority  int              `json:"priority"`
	IsActive  *bool            `json:"is_active"`
}

// PreviewDraft reports the impact of an unsaved rule (create or edit)
// without writing anything.
func (h *CategorizationRuleHandler) PreviewDraft(c *gin.Context) {
	var req previewDraftRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	active := req.IsActive == nil || *req.IsActive
	result, err := h.svc.PreviewDraft(c.Request.Context(), auth.MustUserID(c.Request.Context()), service.DraftRuleInput{
		RuleID:         req.RuleID,
		Pattern:        req.Pattern,
		MatchType:      req.MatchType,
		CategoryID:     req.CategoryID,
		AssetID:        req.AssetID,
		RenameMerchant: req.RenameMerchant,
		HideMatches:    req.HideMatches,
		MarkReviewed:   req.MarkReviewed,
		AddTags:        req.AddTags,
		AccountID:      req.AccountID,
		AmountMin:      req.AmountMin,
		AmountMax:      req.AmountMax,
		Priority:       req.Priority,
		IsActive:       active,
	})
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": result})
}

type createRuleRequest struct {
	Pattern   string `json:"pattern"`
	MatchType string `json:"match_type"`
	// CategoryID: omit or null to keep each row's category (#553).
	CategoryID *int64 `json:"category_id"`
	AssetID    *int64 `json:"asset_id"`
	// RenameMerchant: optional merchant rename on match (#534).
	RenameMerchant *string `json:"rename_merchant"`
	// HideMatches: hide matching transactions (#536).
	HideMatches bool `json:"hide_matches"`
	// MarkReviewed: mark matching transactions reviewed (#538).
	MarkReviewed bool `json:"mark_reviewed"`
	// AddTags: tags to add to matching transactions (#546).
	AddTags []string `json:"add_tags"`
	// AccountID / AmountMin / AmountMax: optional conditions (#550).
	AccountID *int64           `json:"account_id"`
	AmountMin *decimal.Decimal `json:"amount_min"`
	AmountMax *decimal.Decimal `json:"amount_max"`
	Priority  int              `json:"priority"`
	IsActive  *bool            `json:"is_active"`
}

func (h *CategorizationRuleHandler) Create(c *gin.Context) {
	var req createRuleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	r, err := h.svc.Create(c.Request.Context(), auth.MustUserID(c.Request.Context()), service.CreateRuleInput{
		Pattern:        req.Pattern,
		MatchType:      req.MatchType,
		CategoryID:     req.CategoryID,
		AssetID:        req.AssetID,
		RenameMerchant: req.RenameMerchant,
		HideMatches:    req.HideMatches,
		MarkReviewed:   req.MarkReviewed,
		AddTags:        req.AddTags,
		AccountID:      req.AccountID,
		AmountMin:      req.AmountMin,
		AmountMax:      req.AmountMax,
		Priority:       req.Priority,
		IsActive:       req.IsActive,
	})
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusCreated, gin.H{"data": r})
}

func (h *CategorizationRuleHandler) Get(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	r, err := h.svc.Get(c.Request.Context(), auth.MustUserID(c.Request.Context()), id)
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": r})
}

func (h *CategorizationRuleHandler) List(c *gin.Context) {
	rules, err := h.svc.List(c.Request.Context(), auth.MustUserID(c.Request.Context()))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": rules, "total": int64(len(rules))})
}

type updateRuleRequest struct {
	Pattern    *string `json:"pattern"`
	MatchType  *string `json:"match_type"`
	CategoryID *int64  `json:"category_id"`
	// ClearCategoryID: keep each row's category from now on (#553).
	ClearCategoryID bool   `json:"clear_category_id"`
	AssetID         *int64 `json:"asset_id"`
	ClearAssetID    bool   `json:"clear_asset_id"`
	// RenameMerchant: a blank string clears the rename (#534).
	RenameMerchant *string `json:"rename_merchant"`
	// HideMatches: turn hiding on or off (#536).
	HideMatches *bool `json:"hide_matches"`
	// MarkReviewed: turn review marking on or off (#538).
	MarkReviewed *bool `json:"mark_reviewed"`
	// AddTags: replace the rule's tags; [] clears them (#546).
	AddTags *[]string `json:"add_tags"`
	// Conditions (#550): set a value, or send clear_* true to drop it.
	AccountID      *int64           `json:"account_id"`
	ClearAccountID bool             `json:"clear_account_id"`
	AmountMin      *decimal.Decimal `json:"amount_min"`
	ClearAmountMin bool             `json:"clear_amount_min"`
	AmountMax      *decimal.Decimal `json:"amount_max"`
	ClearAmountMax bool             `json:"clear_amount_max"`
	Priority       *int             `json:"priority"`
	IsActive       *bool            `json:"is_active"`
}

func (h *CategorizationRuleHandler) Update(c *gin.Context) {
	id, ok := parseID(c)
	if !ok {
		return
	}
	var req updateRuleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return
	}
	r, err := h.svc.Update(c.Request.Context(), auth.MustUserID(c.Request.Context()), id, service.UpdateRuleInput{
		Pattern:         req.Pattern,
		MatchType:       req.MatchType,
		CategoryID:      req.CategoryID,
		ClearCategoryID: req.ClearCategoryID,
		AssetID:         req.AssetID,
		ClearAssetID:    req.ClearAssetID,
		RenameMerchant:  req.RenameMerchant,
		HideMatches:     req.HideMatches,
		MarkReviewed:    req.MarkReviewed,
		AddTags:         req.AddTags,
		AccountID:       req.AccountID,
		ClearAccountID:  req.ClearAccountID,
		AmountMin:       req.AmountMin,
		ClearAmountMin:  req.ClearAmountMin,
		AmountMax:       req.AmountMax,
		ClearAmountMax:  req.ClearAmountMax,
		Priority:        req.Priority,
		IsActive:        req.IsActive,
	})
	if err != nil {
		h.writeServiceError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": r})
}

func (h *CategorizationRuleHandler) Delete(c *gin.Context) {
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

func (h *CategorizationRuleHandler) writeServiceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrRuleNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "RULE_NOT_FOUND"})
	case errors.Is(err, service.ErrInvalidRegex):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REGEX"})
	case errors.Is(err, service.ErrUnknownCategory):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "UNKNOWN_CATEGORY"})
	case errors.Is(err, service.ErrCategoryAdminRequired):
		c.JSON(http.StatusForbidden, gin.H{"error": "Only an instance administrator can manage categories.", "code": "CATEGORY_ADMIN_REQUIRED"})
	case errors.Is(err, service.ErrCategoryRoleProtected):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "CATEGORY_ROLE_PROTECTED"})
	case errors.Is(err, service.ErrInvalidRuleOrder):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_RULE_ORDER"})
	case errors.Is(err, service.ErrUnknownRuleAccount):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "UNKNOWN_ACCOUNT"})
	case errors.Is(err, service.ErrInvalidTags):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_TAGS"})
	case errors.Is(err, service.ErrRuleHasNoAction):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "RULE_HAS_NO_ACTION"})
	case errors.Is(err, service.ErrRuleApplyRunNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "RULE_APPLY_RUN_NOT_FOUND"})
	case errors.Is(err, service.ErrAnalysisJobNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error(), "code": "ANALYSIS_JOB_NOT_FOUND"})
	case errors.Is(err, service.ErrRuleApplyNotUndoable):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "RULE_APPLY_NOT_UNDOABLE"})
	case errors.Is(err, service.ErrInvalidApplyScope):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_SCOPE"})
	case errors.Is(err, service.ErrEmptyPattern),
		errors.Is(err, service.ErrInvalidMatchType),
		errors.Is(err, service.ErrInvalidPriority),
		errors.Is(err, service.ErrRenameTooLong),
		errors.Is(err, service.ErrInvalidAmountRange):
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_RULE"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
	}
}
