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
	var pending atomic.Value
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
		patterns, _, perr := categorization.ParseCompactPrompt(req.Messages[1].Content)
		if perr != nil {
			t.Error("bad prompt", perr)
			return
		}
		n := calls.Add(1)
		t.Logf("call %d: %d groups, effort=%q", n, len(patterns), req.Effort)
		if req.Effort != "none" {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"length","message":{"content":""}}]}`)
			return
		}
		if (n == 1 && len(patterns) != 20) || (n > 1 && n < 5 && len(patterns) != 2) {
			t.Error("repeated groups")
			return
		}
		if n == 1 {
			if _, err := svc.Daily(r.Context(), uid, new(1)); err != service.ErrAnalysisBusy {
				t.Error("overlapping daily analysis", err)
			}
		}
		if n == 3 {
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"content":"not json"}}]}`)
			return
		}
		if n == 4 {
			pending.Store(*patterns[0].MerchantName)
			const mixed = `{"verdicts":[{"ref":0,"category_slug":"unknown-shop","confidence":0.8},{"ref":1,"category_slug":"groceries","confidence":0.9}]}`
			fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"content":%q}}]}`, mixed)
			return
		}
		if n == 5 {
			if len(patterns) != 1 || *patterns[0].MerchantName != pending.Load() {
				t.Error("retry sent a saved group or lost the invalid group")
			}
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
		if want == 502 && reply.Pending != 2-reply.Data.SavedPatterns {
			t.Fatal("wrong progress", reply.Pending)
		}
		return reply.Data
	}
	p := post("", 200, "")
	if p.PendingPatterns != 21 || p.AnalysisKey == "" {
		t.Fatal(p.PendingPatterns)
	}
	mkTxn(t, db, uid, acct, merchant("New shop"))
	post(p.AnalysisKey, 409, "PATTERN_CHANGED")
	p = post("", 200, "")
	if p.PendingPatterns != 22 {
		t.Fatal(p.PendingPatterns)
	}
	if calls.Load() != 0 {
		t.Fatal("stale preview sent")
	}
	first := post(p.AnalysisKey, 200, "")
	if first.PendingPatterns != 2 || first.SavedPatterns != 20 {
		t.Fatal(first.PendingPatterns)
	}
	post(p.AnalysisKey, 409, "PATTERN_CHANGED")
	post(first.AnalysisKey, 502, "ANALYSIS_TRUNCATED")
	if cache, err := repository.PatternVerdicts(t.Context(), db, uid); err != nil || len(cache) != 20 || post("", 200, "").PendingPatterns != 2 {
		t.Fatal("lost progress or cached truncated batch", len(cache), err)
	}
	// An unusable reply leaves its tasks pending and names them, so the
	// client can move on and retry only those later.
	failed := post(first.AnalysisKey, 200, "")
	if cache, err := repository.PatternVerdicts(t.Context(), db, uid); err != nil || len(cache) != 20 || len(failed.FailedTasks) != 2 || failed.SavedPatterns != 0 || failed.PendingPatterns != 2 || post("", 200, "").PendingPatterns != 2 {
		t.Fatal("lost progress or cached incomplete batch", len(cache), err)
	}
	partial := post(first.AnalysisKey, 200, "")
	fresh := post("", 200, "")
	cache, err := repository.PatternVerdicts(t.Context(), db, uid)
	if err != nil || len(cache) != 21 || partial.SavedPatterns != 1 || partial.PendingPatterns != 1 || len(partial.FailedTasks) != 1 ||
		!partial.DryRun || len(partial.Groups) == 0 || partial.AnalysisKey != fresh.AnalysisKey || fresh.PendingPatterns != 1 || calls.Load() != 4 {
		t.Fatal("lost partial progress", len(cache), partial.SavedPatterns, fresh.PendingPatterns, err)
	}
	post(first.AnalysisKey, 409, "PATTERN_CHANGED")
	last := post(partial.AnalysisKey, 200, "")
	if last.PendingPatterns != 0 || last.SavedPatterns != 1 {
		t.Fatal(last.PendingPatterns)
	}
	if got := post(last.AnalysisKey, 200, ""); got.Calls != 0 || calls.Load() != 5 {
		t.Fatal("replayed")
	}
	var changed int64
	if err := db.Model(&model.Transaction{}).Where("user_id=? AND (category_id IS NOT NULL OR reviewed_at IS NOT NULL)", uid).Count(&changed).Error; err != nil || changed != 0 {
		t.Fatal(changed, err)
	}
}
