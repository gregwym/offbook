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
	db.Exec("DELETE FROM classification_budget_days")
	db.Exec("DELETE FROM classification_work_items WHERE user_id = ?", uid)
	db.Exec("DELETE FROM classification_analysis_jobs WHERE user_id = ?", uid)
	t.Cleanup(func() {
		db.Exec("DELETE FROM classification_budget_days")
		db.Exec("DELETE FROM classification_work_items WHERE user_id = ?", uid)
		db.Exec("DELETE FROM classification_analysis_jobs WHERE user_id = ?", uid)
	})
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
	post := func(body string, want int) service.ApplyResult {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/categorization-rules/apply", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("apply status=%d want=%d body=%s", w.Code, want, w.Body)
		}
		var reply struct {
			Data service.ApplyResult `json:"data"`
			Code string              `json:"code"`
		}
		if json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("apply reply: %s", w.Body)
		}
		return reply.Data
	}
	doAction := func(body string, want int) (*service.AnalysisJobView, string) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/categorization-rules/analysis", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("action status=%d want=%d body=%s", w.Code, want, w.Body)
		}
		var reply struct {
			Data *service.AnalysisJobView `json:"data"`
			Code string                   `json:"code"`
		}
		if json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("action reply: %s", w.Body)
		}
		return reply.Data, reply.Code
	}
	getJob := func() *service.AnalysisJobView {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/categorization-rules/analysis", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body)
		}
		var reply struct {
			Data *service.AnalysisJobView `json:"data"`
		}
		if json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("status reply: %s", w.Body)
		}
		return reply.Data
	}
	worker := manualWorkerFor(db, &fakeCategorizer{}, settings, svc, 10)
	p := post(`{"scope":"organize","dry_run":true}`, http.StatusOK)
	if p.PendingPatterns != 21 || p.AnalysisKey == "" {
		t.Fatal(p.PendingPatterns)
	}
	mkTxn(t, db, uid, acct, merchant("New shop"))
	if _, code := doAction(fmt.Sprintf(`{"action":"start","analysis_key":%q}`, p.AnalysisKey), http.StatusConflict); code != "PATTERN_CHANGED" {
		t.Fatalf("stale start code=%s", code)
	}
	p = post(`{"scope":"organize","dry_run":true}`, http.StatusOK)
	if p.PendingPatterns != 22 {
		t.Fatal(p.PendingPatterns)
	}
	if calls.Load() != 0 {
		t.Fatal("stale preview sent")
	}
	first, _ := doAction(fmt.Sprintf(`{"action":"start","analysis_key":%q}`, p.AnalysisKey), http.StatusOK)
	if first == nil || first.State != "running" || first.TotalGroups != 22 || first.RemainingGroups != 22 {
		t.Fatalf("started=%+v", first)
	}
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("first worker: %v", err)
	}
	// call1 saved 20 tasks; call2 was truncated, so the job failed closed with
	// the two remaining groups still pending.
	truncated := getJob()
	if truncated == nil || truncated.State != "failed" || truncated.ErrorCode != string(service.AnalysisTruncated) ||
		truncated.CompletedGroups != 20 || truncated.RemainingGroups != 2 || truncated.FailedGroups != 2 || calls.Load() != 2 {
		t.Fatalf("truncated=%+v calls=%d", truncated, calls.Load())
	}
	if cache, err := repository.PatternVerdicts(t.Context(), db, uid); err != nil || len(cache) != 20 || post(`{"scope":"organize","dry_run":true}`, http.StatusOK).PendingPatterns != 2 {
		t.Fatal("lost progress or cached truncated batch", len(cache), err)
	}
	if _, code := doAction(fmt.Sprintf(`{"action":"start","analysis_key":%q}`, p.AnalysisKey), http.StatusConflict); code != "PATTERN_CHANGED" {
		t.Fatalf("old preview start code=%s", code)
	}
	if retried, _ := doAction(`{"action":"retry"}`, http.StatusOK); retried == nil || retried.State != "running" || retried.FailedGroups != 0 || retried.RemainingGroups != 2 {
		t.Fatalf("retry after truncated=%+v", retried)
	}
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("second worker: %v", err)
	}
	invalid := getJob()
	if invalid == nil || invalid.State != "failed" || invalid.ErrorCode != string(service.AnalysisInvalid) ||
		invalid.CompletedGroups != 20 || invalid.RemainingGroups != 2 || invalid.FailedGroups != 2 || calls.Load() != 3 {
		t.Fatalf("invalid=%+v calls=%d", invalid, calls.Load())
	}
	if cache, err := repository.PatternVerdicts(t.Context(), db, uid); err != nil || len(cache) != 20 {
		t.Fatal("lost progress or cached incomplete batch", len(cache), err)
	}
	// The next retry reports a mixed reply: one valid row is saved, the
	// invalid ref stays pending and is the only group sent on the final retry.
	if retried, _ := doAction(`{"action":"retry"}`, http.StatusOK); retried == nil || retried.State != "running" {
		t.Fatalf("retry after invalid=%+v", retried)
	}
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("third worker: %v", err)
	}
	partialJob := getJob()
	if partialJob == nil || partialJob.State != "failed" || partialJob.ErrorCode != string(service.AnalysisInvalid) ||
		partialJob.CompletedGroups != 21 || partialJob.RemainingGroups != 1 || partialJob.FailedGroups != 1 || calls.Load() != 4 {
		t.Fatalf("partial job=%+v calls=%d", partialJob, calls.Load())
	}
	fresh := post(`{"scope":"organize","dry_run":true}`, http.StatusOK)
	if fresh.PendingPatterns != 1 || len(fresh.Groups) == 0 {
		t.Fatalf("fresh preview=%+v", fresh)
	}
	if _, code := doAction(fmt.Sprintf(`{"action":"start","analysis_key":%q}`, p.AnalysisKey), http.StatusConflict); code != "PATTERN_CHANGED" {
		t.Fatalf("stale key after partial code=%s", code)
	}
	if retried, _ := doAction(`{"action":"retry"}`, http.StatusOK); retried == nil || retried.State != "running" || retried.RemainingGroups != 1 {
		t.Fatalf("final retry=%+v", retried)
	}
	if _, err := worker.RunOnce(t.Context()); err != nil {
		t.Fatalf("final worker: %v", err)
	}
	completed := getJob()
	if completed == nil || completed.State != "completed" || completed.CompletedGroups != 22 || completed.RemainingGroups != 0 || completed.FailedGroups != 0 || calls.Load() != 5 {
		t.Fatalf("completed=%+v calls=%d", completed, calls.Load())
	}
	if cache, err := repository.PatternVerdicts(t.Context(), db, uid); err != nil || len(cache) != 22 {
		t.Fatal("lost final abstention", len(cache), err)
	}
	if got := post(`{"scope":"organize","dry_run":true}`, http.StatusOK); got.PendingPatterns != 0 || calls.Load() != 5 {
		t.Fatal("replayed")
	}
	if _, code := doAction(fmt.Sprintf(`{"action":"start","analysis_key":%q}`, p.AnalysisKey), http.StatusConflict); code != "PATTERN_CHANGED" || calls.Load() != 5 {
		t.Fatalf("replayed start code=%s calls=%d", code, calls.Load())
	}
	var changed int64
	if err := db.Model(&model.Transaction{}).Where("user_id=? AND (category_id IS NOT NULL OR reviewed_at IS NOT NULL)", uid).Count(&changed).Error; err != nil || changed != 0 {
		t.Fatal(changed, err)
	}
}
