package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/organize"
)

// OrganizeHandler serves category suggestions and the owner's decisions
// (ADR 0043). Asking the model happens in the background; these requests only
// start, stop and read it.
type OrganizeHandler struct{ svc *organize.Service }

func NewOrganizeHandler(svc *organize.Service) *OrganizeHandler { return &OrganizeHandler{svc: svc} }

func (h *OrganizeHandler) Register(g *gin.RouterGroup) {
	g.GET("/organize", func(c *gin.Context) {
		h.reply(c)(h.svc.View(c.Request.Context(), h.user(c)))
	})
	g.POST("/organize/estimate", func(c *gin.Context) {
		h.reply(c)(h.svc.Estimate(c.Request.Context(), h.user(c)))
	})
	g.GET("/organize/run", func(c *gin.Context) {
		h.reply(c)(h.svc.Progress(c.Request.Context(), h.user(c)))
	})
	g.POST("/organize/run", func(c *gin.Context) {
		var in struct {
			Everything bool `json:"everything"`
		}
		if h.bind(c, &in) {
			h.reply(c)(h.svc.Start(c.Request.Context(), h.user(c), in.Everything))
		}
	})
	g.POST("/organize/run/pause", func(c *gin.Context) {
		h.reply(c)(h.svc.Pause(c.Request.Context(), h.user(c)))
	})
	g.DELETE("/organize/run", func(c *gin.Context) {
		h.reply(c)(nil, h.svc.Discard(c.Request.Context(), h.user(c)))
	})
	g.GET("/organize/suggestions", func(c *gin.Context) {
		list, err := h.svc.Improvements(c.Request.Context(), h.user(c))
		h.reply(c)(append([]organize.Improvement{}, list...), err)
	})
	g.POST("/organize/suggestions/apply", func(c *gin.Context) {
		var in struct {
			suggestionKey
			Version string `json:"version" binding:"required"`
		}
		if h.bind(c, &in) {
			h.reply(c)(h.svc.Accept(c.Request.Context(), h.user(c), in.Key, in.Version))
		}
	})
	g.POST("/organize/suggestions/dismiss", func(c *gin.Context) {
		var in suggestionKey
		if h.bind(c, &in) {
			h.reply(c)(nil, h.svc.Dismiss(c.Request.Context(), h.user(c), in.Key))
		}
	})
	g.POST("/organize/apply", func(c *gin.Context) {
		var in struct {
			Decisions []organize.Decision `json:"decisions"`
		}
		if h.bind(c, &in) {
			h.reply(c)(h.svc.Apply(c.Request.Context(), h.user(c), in.Decisions))
		}
	})
}

type suggestionKey struct {
	Key string `json:"key" binding:"required"`
}

func (*OrganizeHandler) user(c *gin.Context) int64 { return auth.MustUserID(c.Request.Context()) }

func (*OrganizeHandler) bind(c *gin.Context, in any) bool {
	if err := c.ShouldBindJSON(in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error(), "code": "INVALID_REQUEST"})
		return false
	}
	return true
}

func (*OrganizeHandler) reply(c *gin.Context) func(any, error) {
	return func(data any, err error) {
		switch {
		case errors.Is(err, service.ErrCategorizationSettings):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": string(service.AnalysisSettings)})
		case errors.Is(err, organize.ErrSuggestionGone):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "SUGGESTION_GONE"})
		case errors.Is(err, organize.ErrSuggestionChanged):
			c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "code": "SUGGESTION_CHANGED"})
		case err != nil:
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error(), "code": "INTERNAL"})
		default:
			c.JSON(http.StatusOK, gin.H{"data": data})
		}
	}
}
