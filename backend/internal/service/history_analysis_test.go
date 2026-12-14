package service_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ai"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func TestPatternHistory_AnalysisResume(t *testing.T) {
	_, uid, acct, _, db := newRuleApplySvc(t)
	svc, settings := patternsForTest(t, db, uid, nil)
	for i := range 21 {
		mkTxn(t, db, uid, acct, merchant(fmt.Sprintf("Shop %d", i)))
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Effort   string `json:"reasoning_effort"`
			Max      int    `json:"max_completion_tokens"`
			Messages []struct{ Content string }
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) != 2 || req.Max != 2048 {
			t.Error("wrong request")
			return
		}
		var user struct{ Patterns []categorization.Candidate }
		if json.Unmarshal([]byte(req.Messages[1].Content), &user) != nil {
			t.Error("bad prompt")
			return
		}
		n := calls.Add(1)
		t.Logf("call %d: %d groups, effort=%q", n, len(user.Patterns), req.Effort)
		if req.Effort != "none" {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"length","message":{"content":""}}]}`)
			return
		}
		if (n == 1 && len(user.Patterns) != 20) || (n > 1 && len(user.Patterns) != 1) {
			t.Error("repeated groups")
		}
		if n == 1 {
			if _, err := svc.Daily(r.Context(), uid, new(1)); err != service.ErrAnalysisBusy {
				t.Error("overlapping daily analysis", err)
			}
		}
		if n == 3 {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"verdicts\":[]}"}}]}`)
			return
		}
		if n == 2 {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"length","message":{"content":"{\"verdicts\":[]}"}}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"{\"verdicts\":[{\"ref\":0,\"category_slug\":\"groceries\",\"confidence\":0.9}]}"}}]}`)
	}))
	defer srv.Close()
	_, err := settings.Update(t.Context(), uid, service.UpdateUserSettingsInput{PreferredModel: new("gpt-6-luna"), ConfirmCategorization: true, AutoCategorize: new(true)})
	if err != nil {
		t.Fatal(err)
	}
	svc.WithPatterns(settings, func(p *service.ResolvedProvider) (categorization.Categorizer, error) {
		p.Endpoint = srv.URL
		return ai.NewPatternCategorizer(p)
	}, 20)
	r := gin.New()
	api := r.Group("/api/v1", func(c *gin.Context) { c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), uid)) })
	handler.NewCategorizationRuleHandler(svc).Register(api)
	post := func(key string, want int, code string) service.ApplyResult {
		t.Helper()
		body := fmt.Sprintf(`{"scope":"organize","dry_run":true,"analyze":%t,"analysis_key":%q}`, key != "", key)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/categorization-rules/apply", strings.NewReader(body)))
		var reply struct {
			Pending int `json:"pending_patterns"`
			Data    service.ApplyResult
			Code    string
		}
		if json.Unmarshal(w.Body.Bytes(), &reply) != nil || w.Code != want || reply.Code != code {
			t.Fatalf("HTTP %d (%d bytes), code=%s", w.Code, w.Body.Len(), reply.Code)
		}
		if code == "ANALYSIS_TRUNCATED" && reply.Pending != 1 {
			t.Fatal("wrong progress", reply.Pending)
		}
		return reply.Data
	}
	p := post("", 200, "")
	if p.PendingPatterns != 21 || p.AnalysisKey == "" {
		t.Fatal(p.PendingPatterns)
	}
	post("stale", 409, "PATTERN_CHANGED")
	if calls.Load() != 0 {
		t.Fatal("stale preview sent")
	}
	if got := post(p.AnalysisKey, 200, ""); got.PendingPatterns != 1 || got.SavedPatterns != 20 {
		t.Fatal(got.PendingPatterns)
	}
	post(p.AnalysisKey, 502, "ANALYSIS_TRUNCATED")
	cache, err := repository.PatternVerdicts(t.Context(), db, uid)
	if err != nil || len(cache) != 20 || post("", 200, "").PendingPatterns != 1 {
		t.Fatal("lost progress or cached truncation", len(cache), err)
	}
	if got := post(p.AnalysisKey, 200, ""); got.PendingPatterns != 0 {
		t.Fatal(got.PendingPatterns)
	}
	if got := post(p.AnalysisKey, 200, ""); got.Calls != 0 || calls.Load() != 3 {
		t.Fatal("replayed")
	}
	var changed int64
	if err := db.Model(&model.Transaction{}).Where("user_id=? AND (category_id IS NOT NULL OR reviewed_at IS NOT NULL)", uid).Count(&changed).Error; err != nil || changed != 0 {
		t.Fatal(changed, err)
	}
}
