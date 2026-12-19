package service_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/categorization"
)

func analysisRouter(svc *service.CategorizationRuleService, uid int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	api := r.Group("/api/v1", func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), uid))
		c.Next()
	})
	handler.NewCategorizationRuleHandler(svc).Register(api)
	return r
}

func analysisPost(t *testing.T, svc *service.CategorizationRuleService, uid int64, body string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/categorization-rules/analysis", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	analysisRouter(svc, uid).ServeHTTP(w, req)
	var reply map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatalf("decode analysis reply status=%d body=%s err=%v", w.Code, w.Body, err)
	}
	data, _ := reply["data"].(map[string]any)
	return w.Code, data
}

func discardAnalysis(t *testing.T, svc *service.CategorizationRuleService, uid, jobID int64) map[string]any {
	t.Helper()
	code, data := analysisPost(t, svc, uid, fmt.Sprintf(`{"action":"discard","job_id":%d}`, jobID))
	if code != http.StatusOK || data == nil || data["state"] != "discarded" {
		t.Fatalf("discard status=%d data=%+v", code, data)
	}
	return data
}

func analysisGet(t *testing.T, svc *service.CategorizationRuleService, uid int64) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	analysisRouter(svc, uid).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/categorization-rules/analysis", nil))
	var reply map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || w.Code != http.StatusOK {
		t.Fatalf("analysis GET status=%d body=%s err=%v", w.Code, w.Body, err)
	}
	data, _ := reply["data"].(map[string]any)
	return data
}

func organizeHTTP(t *testing.T, svc *service.CategorizationRuleService, uid int64, body string) map[string]any {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/categorization-rules/apply", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	analysisRouter(svc, uid).ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("organize apply status=%d body=%s", w.Code, w.Body)
	}
	var reply map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	data, _ := reply["data"].(map[string]any)
	return data
}

func countRows(t *testing.T, g *gorm.DB, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := g.Raw(query, args...).Scan(&n).Error; err != nil {
		t.Fatalf("count query failed: %v", err)
	}
	return n
}

func manualJobItems(t *testing.T, g *gorm.DB, uid, jobID int64) int64 {
	t.Helper()
	return countRows(t, g, `SELECT COUNT(*) FROM classification_work_items WHERE user_id = ? AND job_id = ? AND kind = 'manual'`, uid, jobID)
}

func ownedVerdicts(t *testing.T, g *gorm.DB, jobID int64) int64 {
	t.Helper()
	return countRows(t, g, `SELECT COUNT(*) FROM classification_analysis_verdicts WHERE job_id = ?`, jobID)
}

func TestManualAnalysisDiscard(t *testing.T) {
	t.Run("running discard stops future batches and preserves budget decisions and automatic work", func(t *testing.T) {
		g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
		rows := []*model.Transaction{
			mkTxn(t, g, uid, acct, merchant("Discard Market")),
			mkTxn(t, g, uid, acct, merchant("Discard Cafe")),
			mkTxn(t, g, uid, acct, merchant("Discard Books")),
		}
		own := categorySlugID(t, g, "shopping")
		manualRow := mkTxn(t, g, uid, acct, merchant("Keep Manual"), withManualCategory(own), func(r *model.Transaction) {
			r.ReviewedAt = new(time.Now().UTC())
		})
		startOrdinaryJob(t, svc, uid)
		job := jobFromDB(t, g, uid)
		// One automatic queue item must stay isolated from the manual round.
		if _, err := repository.NewClassificationQueueRepository(g).EnqueueTransactions(t.Context(), uid, []int64{manualRow.ID}, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		future := time.Now().UTC().Add(24 * time.Hour)
		if err := g.Exec(`UPDATE classification_work_items SET available_at = ?, updated_at = ? WHERE user_id = ? AND kind = 'auto'`, future, future, uid).Error; err != nil {
			t.Fatal(err)
		}
		autoKey := "auto:v1:keep-independent"
		autoPattern := `{"ref":0,"confidence":0.9,"reason":"synthetic auto"}`
		if err := repository.NewAICategorizationVerdictRepository(g).Upsert(t.Context(), &model.AICategorizationVerdict{
			UserID: uid, MerchantKey: autoKey, Pattern: &autoPattern, CategoryID: own, Confidence: .9, Provider: "fake",
		}); err != nil {
			t.Fatal(err)
		}
		beforeManual := reloadTxn(t, g, uid, manualRow.ID)

		// Complete one paid batch and leave the rest of the round running.
		if _, err := manualWorkerFor(g, fake, settings, svc, 1).RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		progress := jobFromDB(t, g, uid)
		if progress.State != "running" || progress.CompletedTasks != 1 || progress.RemainingTasks != 2 || ownedVerdicts(t, g, job.ID) != 1 {
			t.Fatalf("progress job=%+v owned=%d calls=%d", progress, ownedVerdicts(t, g, job.ID), fake.calls)
		}
		budgetBefore := countRows(t, g, `SELECT COALESCE(SUM(calls), 0) FROM classification_budget_days`)
		callsBefore := fake.calls

		discarded := discardAnalysis(t, svc, uid, job.ID)
		if discarded["discarded_at"] == nil {
			t.Fatalf("discard response missing timestamp: %+v", discarded)
		}
		stopped := jobFromDB(t, g, uid)
		if stopped.State != "discarded" || stopped.DiscardedAt == nil || stopped.RemainingTasks != 0 || stopped.FailedTasks != 0 || stopped.LockedUntil != nil {
			t.Fatalf("discarded job=%+v", stopped)
		}
		if manualJobItems(t, g, uid, job.ID) != 0 || ownedVerdicts(t, g, job.ID) != 0 {
			t.Fatalf("manual items=%d owned verdicts=%d", manualJobItems(t, g, uid, job.ID), ownedVerdicts(t, g, job.ID))
		}
		if countRows(t, g, `SELECT COUNT(*) FROM classification_work_items WHERE user_id = ? AND kind = 'auto' AND state = 'pending'`, uid) != 1 ||
			countRows(t, g, `SELECT COUNT(*) FROM ai_categorization_verdicts WHERE user_id = ? AND merchant_key = ?`, uid, autoKey) != 1 {
			t.Fatal("discard changed automatic classification work or cache")
		}
		if after := reloadTxn(t, g, uid, manualRow.ID); after.CategoryID == nil || *after.CategoryID != own || after.ReviewedAt == nil ||
			!after.ReviewedAt.Equal(*beforeManual.ReviewedAt) {
			t.Fatalf("discard changed existing manual decision: %+v", after)
		}
		if got := countRows(t, g, `SELECT COALESCE(SUM(calls), 0) FROM classification_budget_days`); got != budgetBefore {
			t.Fatalf("budget calls=%d want=%d", got, budgetBefore)
		}
		// Resume/retry cannot revive the discarded state, and the worker
		// sends no more batches or automatically starts a replacement.
		for _, action := range []string{"resume", "retry"} {
			code, data := analysisPost(t, svc, uid, fmt.Sprintf(`{"action":%q}`, action))
			if code != http.StatusOK || data == nil || data["state"] != "discarded" {
				t.Fatalf("%s on discarded status=%d data=%+v", action, code, data)
			}
		}
		if latest := analysisGet(t, svc, uid); latest == nil || latest["state"] != "discarded" {
			t.Fatalf("latest status=%+v", latest)
		}
		if _, err := manualWorkerFor(g, fake, settings, svc, 10).RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		if fake.calls != callsBefore || jobFromDB(t, g, uid).State != "discarded" {
			t.Fatalf("worker ran after discard calls=%d want=%d job=%+v", fake.calls, callsBefore, jobFromDB(t, g, uid))
		}
		preview, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{})
		if err != nil || preview.PendingPatterns == 0 || preview.AnalysisJob != nil {
			t.Fatalf("preview after discard=%+v err=%v", preview, err)
		}
		for _, row := range rows {
			got := reloadTxn(t, g, uid, row.ID)
			if got.CategoryID != nil || got.ReviewedAt != nil {
				t.Fatalf("discard wrote or applied ledger row: %+v", got)
			}
		}
	})

	t.Run("paused failed completed unapplied and partially applied rounds discard safely", func(t *testing.T) {
		for _, state := range []string{"paused", "failed", "completed", "partial"} {
			t.Run(state, func(t *testing.T) {
				g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
				mkTxn(t, g, uid, acct, merchant("State Market"))
				mkTxn(t, g, uid, acct, merchant("State Cafe"))
				startOrdinaryJob(t, svc, uid)
				job := jobFromDB(t, g, uid)
				switch state {
				case "paused":
					if _, err := svc.PauseAnalysisJob(t.Context(), uid); err != nil {
						t.Fatal(err)
					}
				case "failed":
					if _, err := manualWorkerFor(g, fake, settings, svc, 1).RunOnce(t.Context()); err != nil {
						t.Fatal(err)
					}
					if _, err := settings.Update(t.Context(), uid, service.UpdateUserSettingsInput{PreferredModel: new("other-model"), AutoCategorize: new(true), ConfirmCategorization: true}); err != nil {
						t.Fatal(err)
					}
					if _, err := manualWorkerFor(g, fake, settings, svc, 10).RunOnce(t.Context()); err != nil {
						t.Fatal(err)
					}
					if got := jobFromDB(t, g, uid); got.State != "failed" {
						t.Fatalf("expected failed job, got %+v", got)
					}
				case "completed", "partial":
					if _, err := manualWorkerFor(g, fake, settings, svc, 10).RunOnce(t.Context()); err != nil {
						t.Fatal(err)
					}
					if got := jobFromDB(t, g, uid); got.State != "completed" || ownedVerdicts(t, g, job.ID) != 2 {
						t.Fatalf("completed job=%+v owned=%d", got, ownedVerdicts(t, g, job.ID))
					}
					preview, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{})
					if err != nil || len(preview.Groups) != 2 {
						t.Fatalf("completed preview=%+v err=%v", preview, err)
					}
					raw := organizeHTTP(t, svc, uid, `{"scope":"organize","dry_run":true}`)
					round, _ := raw["analysis_round"].(map[string]any)
					if round == nil || round["id"] != float64(job.ID) || round["state"] != "completed" {
						t.Fatalf("organize preview missing completed round: %+v", raw["analysis_round"])
					}
					oldKeys := []string{preview.Groups[0].Key, preview.Groups[1].Key}
					var runID int64
					if state == "partial" {
						applied, err := svc.Organize(t.Context(), uid, false, service.PatternRequest{Selected: []string{oldKeys[0]}, Choices: map[string]int64{}})
						if err != nil || applied.RunID == nil || applied.Recategorized != 1 {
							t.Fatalf("partial apply=%+v err=%v", applied, err)
						}
						runID = *applied.RunID
						rows, err := repository.NewTransactionRepository(g).ListForCategorizationScope(t.Context(), uid, repository.CategorizationScopeOrganize, 0, 100)
						if err != nil {
							t.Fatal(err)
						}
						changed := 0
						for i := range rows {
							if rows[i].CategoryID != nil {
								changed++
							}
						}
						if changed != 1 {
							t.Fatalf("partially applied rows=%d want 1", changed)
						}
						// A half-applied round still shows its remaining round.
						raw = organizeHTTP(t, svc, uid, `{"scope":"organize","dry_run":true}`)
						round, _ = raw["analysis_round"].(map[string]any)
						if round == nil || round["id"] != float64(job.ID) {
							t.Fatalf("partial round missing: %+v", raw["analysis_round"])
						}
					}
					budgetBefore := countRows(t, g, `SELECT COALESCE(SUM(calls), 0) FROM classification_budget_days`)
					callsBefore := fake.calls
					discardAnalysis(t, svc, uid, job.ID)
					if got := jobFromDB(t, g, uid); got.State != "discarded" || got.DiscardedAt == nil {
						t.Fatalf("discarded=%+v", got)
					}
					if manualJobItems(t, g, uid, job.ID) != 0 || ownedVerdicts(t, g, job.ID) != 0 {
						t.Fatalf("left items=%d owned=%d", manualJobItems(t, g, uid, job.ID), ownedVerdicts(t, g, job.ID))
					}
					if got := countRows(t, g, `SELECT COALESCE(SUM(calls), 0) FROM classification_budget_days`); got != budgetBefore {
						t.Fatalf("budget=%d want=%d", got, budgetBefore)
					}
					if _, err := manualWorkerFor(g, fake, settings, svc, 10).RunOnce(t.Context()); err != nil || fake.calls != callsBefore {
						t.Fatalf("discard auto reran calls=%d want=%d err=%v", fake.calls, callsBefore, err)
					}
					// The old page's group key is no longer valid after discard.
					if _, err := svc.Organize(t.Context(), uid, false, service.PatternRequest{Selected: []string{oldKeys[1]}, Choices: map[string]int64{}}); !errors.Is(err, service.ErrPatternChanged) {
						t.Fatalf("old page apply after discard err=%v want ErrPatternChanged", err)
					}
					reopened, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{})
					if err != nil || reopened.PendingPatterns == 0 {
						t.Fatalf("reopened preview=%+v err=%v", reopened, err)
					}
					raw = organizeHTTP(t, svc, uid, `{"scope":"organize","dry_run":true}`)
					if raw["analysis_round"] != nil || raw["analysis_job"] != nil {
						t.Fatalf("discarded round revived on reopen: %+v", raw)
					}
					if state == "partial" {
						// The applied category stays; undo still reverts its run.
						rows, err := repository.NewTransactionRepository(g).ListForCategorizationScope(t.Context(), uid, repository.CategorizationScopeOrganize, 0, 100)
						if err != nil {
							t.Fatal(err)
						}
						changed := 0
						for i := range rows {
							if rows[i].CategoryID != nil {
								changed++
								if *rows[i].CategoryID != categorySlugID(t, g, "groceries") || rows[i].ReviewedAt == nil {
									t.Fatalf("applied row changed by discard: %+v", rows[i])
								}
							}
						}
						if changed != 1 {
							t.Fatalf("applied rows after discard=%d want 1", changed)
						}
						if undo, err := svc.UndoApply(t.Context(), uid, runID); err != nil || undo.UndoneAt == nil {
							t.Fatalf("undo after discard=%+v err=%v", undo, err)
						}
					}
				}
				if state == "paused" || state == "failed" {
					discardAnalysis(t, svc, uid, job.ID)
					if got := jobFromDB(t, g, uid); got.State != "discarded" || got.DiscardedAt == nil {
						t.Fatalf("discarded %s job=%+v", state, got)
					}
					if manualJobItems(t, g, uid, job.ID) != 0 || ownedVerdicts(t, g, job.ID) != 0 {
						t.Fatalf("%s left items=%d owned=%d", state, manualJobItems(t, g, uid, job.ID), ownedVerdicts(t, g, job.ID))
					}
					callsBefore := fake.calls
					for _, action := range []string{"resume", "retry"} {
						code, data := analysisPost(t, svc, uid, fmt.Sprintf(`{"action":%q}`, action))
						if code != http.StatusOK || data == nil || data["state"] != "discarded" {
							t.Fatalf("%s discarded %s status=%d data=%+v", action, state, code, data)
						}
					}
					if _, err := manualWorkerFor(g, fake, settings, svc, 10).RunOnce(t.Context()); err != nil || fake.calls != callsBefore {
						t.Fatalf("worker after %s discard calls=%d want=%d err=%v", state, fake.calls, callsBefore, err)
					}
					reopened, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{})
					if err != nil || reopened.AnalysisJob != nil || reopened.PendingPatterns == 0 {
						t.Fatalf("%s reopened=%+v err=%v", state, reopened, err)
					}
				}
			})
		}
	})

	t.Run("late in-flight result does not flow back after discard", func(t *testing.T) {
		g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
		mkTxn(t, g, uid, acct, merchant("Late Market"))
		startOrdinaryJob(t, svc, uid)
		job := jobFromDB(t, g, uid)
		discarded := false
		fake.respond = func(in []categorization.Candidate) []categorization.Verdict {
			if !discarded {
				discarded = true
				discardAnalysis(t, svc, uid, job.ID)
			}
			return groceryAnswer(in)
		}
		if _, err := manualWorkerFor(g, fake, settings, svc, 10).RunOnce(t.Context()); err != nil {
			t.Fatalf("worker after in-flight discard: %v", err)
		}
		if fake.calls != 1 || ownedVerdicts(t, g, job.ID) != 0 || manualJobItems(t, g, uid, job.ID) != 0 {
			t.Fatalf("late result calls=%d owned=%d items=%d", fake.calls, ownedVerdicts(t, g, job.ID), manualJobItems(t, g, uid, job.ID))
		}
		got := jobFromDB(t, g, uid)
		if got.State != "discarded" || got.SummaryState != "" || got.SummaryResult != nil {
			t.Fatalf("job after late response=%+v", got)
		}
		if countRows(t, g, `SELECT COUNT(*) FROM classification_budget_days`) != 1 {
			t.Fatalf("spent call budget was not preserved")
		}
		preview, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{})
		if err != nil || preview.PendingPatterns == 0 {
			t.Fatalf("late preview=%+v err=%v", preview, err)
		}
		for _, g2 := range preview.Groups {
			if g2.To == "Groceries" {
				t.Fatalf("late result appeared in preview: %+v", g2)
			}
		}
	})

	t.Run("global reanalysis discard clears owned results and summary without undoing categories", func(t *testing.T) {
		f := newGlobalSuggestionFixture(t)
		f.fake.review = f.categorySuggestionReview
		offer, _ := f.startGlobal(t)
		job := jobFromDB(t, f.db, f.uid)
		if _, err := manualWorkerFor(f.db, f.fake, f.settings, f.svc, 10).RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		completed := jobFromDB(t, f.db, f.uid)
		if completed.State != "completed" || completed.SummaryState != "completed" || ownedVerdicts(t, f.db, job.ID) == 0 {
			t.Fatalf("completed global=%+v owned=%d", completed, ownedVerdicts(t, f.db, job.ID))
		}
		beforeCategories := categorySnapshot(t, f.db, f.uid)
		preview, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince})
		if err != nil || len(preview.CategorySuggestions) != 3 || len(preview.Groups) == 0 {
			t.Fatalf("global preview=%+v err=%v", preview, err)
		}
		oldKey := preview.Groups[0].Key
		callsBefore := f.fake.calls
		budgetBefore := countRows(t, f.db, `SELECT COALESCE(SUM(calls), 0) FROM classification_budget_days`)
		discardAnalysis(t, f.svc, f.uid, job.ID)
		discarded := jobFromDB(t, f.db, f.uid)
		if discarded.State != "discarded" || discarded.SummaryState != "" || discarded.SummaryResult != nil || ownedVerdicts(t, f.db, job.ID) != 0 {
			t.Fatalf("discarded global=%+v owned=%d", discarded, ownedVerdicts(t, f.db, job.ID))
		}
		if manualJobItems(t, f.db, f.uid, job.ID) != 0 {
			t.Fatalf("global manual items=%d", manualJobItems(t, f.db, f.uid, job.ID))
		}
		after, err := f.svc.Organize(t.Context(), f.uid, true, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince})
		if err != nil || len(after.CategorySuggestions) != 0 || after.PendingPatterns == 0 {
			t.Fatalf("global after discard=%+v err=%v", after, err)
		}
		if _, err := f.svc.Organize(t.Context(), f.uid, false, service.PatternRequest{Reanalyze: true, Since: offer.ReanalyzeSince, Selected: []string{oldKey}, Choices: map[string]int64{}}); !errors.Is(err, service.ErrPatternChanged) {
			t.Fatalf("stale global apply err=%v want ErrPatternChanged", err)
		}
		if _, err := f.svc.StartAnalysisJob(t.Context(), f.uid, service.PatternRequest{
			Analyze: true, Reanalyze: true, Since: offer.ReanalyzeSince, AnalysisKey: offer.AnalysisKey,
		}); !errors.Is(err, service.ErrPatternChanged) {
			t.Fatalf("stale global start err=%v want ErrPatternChanged", err)
		}
		if before := categorySnapshot(t, f.db, f.uid); before != beforeCategories {
			t.Fatal("global discard changed existing categories")
		}
		if f.fake.calls != callsBefore || countRows(t, f.db, `SELECT COALESCE(SUM(calls), 0) FROM classification_budget_days`) != budgetBefore {
			t.Fatalf("global discard reran calls=%d want=%d", f.fake.calls, callsBefore)
		}
	})

	t.Run("legacy job discard preserves unowned shared cache and explains", func(t *testing.T) {
		g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
		mkTxn(t, g, uid, acct, merchant("Legacy Market"))
		startOrdinaryJob(t, svc, uid)
		job := jobFromDB(t, g, uid)
		if _, err := manualWorkerFor(g, fake, settings, svc, 10).RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		var owned struct {
			MerchantKey string
			Pattern     *string
			CategoryID  *int64
			Confidence  float64
			Provider    string
		}
		if err := g.Raw(`SELECT merchant_key, pattern, category_id, confidence, provider FROM classification_analysis_verdicts WHERE job_id = ? LIMIT 1`, job.ID).Scan(&owned).Error; err != nil || owned.Pattern == nil {
			t.Fatalf("owned verdict=%+v err=%v", owned, err)
		}
		// Simulate a pre-upgrade job: its suggestion lived only in the shared
		// cache and the round has no ownership flag.
		if err := repository.NewAICategorizationVerdictRepository(g).Upsert(t.Context(), &model.AICategorizationVerdict{
			UserID: uid, MerchantKey: owned.MerchantKey, Pattern: owned.Pattern, CategoryID: valueInt64(owned.CategoryID), Confidence: owned.Confidence, Provider: owned.Provider,
		}); err != nil {
			t.Fatal(err)
		}
		if err := g.Exec(`DELETE FROM classification_analysis_verdicts WHERE job_id = ?`, job.ID).Error; err != nil {
			t.Fatal(err)
		}
		if err := g.Model(&model.ClassificationAnalysisJob{}).Where("id = ?", job.ID).Update("round_tracked", false).Error; err != nil {
			t.Fatal(err)
		}
		// The old page previewed the shared suggestion before discard.
		before, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{})
		if err != nil || len(before.Groups) == 0 {
			t.Fatalf("legacy preview before discard=%+v err=%v", before, err)
		}
		oldKey := before.Groups[0].Key
		discarded := discardAnalysis(t, svc, uid, job.ID)
		note, _ := discarded["discard_note"].(string)
		if note == "" {
			t.Fatalf("legacy discard missing explanation: %+v", discarded)
		}
		if countRows(t, g, `SELECT COUNT(*) FROM ai_categorization_verdicts WHERE user_id = ? AND merchant_key = ?`, uid, owned.MerchantKey) != 1 {
			t.Fatal("legacy discard deleted unowned shared suggestion")
		}
		// A stale page cannot apply the pre-discard selection key; the
		// retained unowned suggestion needs a fresh explicit choice.
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/categorization-rules/apply",
			strings.NewReader(fmt.Sprintf(`{"scope":"organize","dry_run":false,"selected":[%q],"choices":{}}`, oldKey)))
		req.Header.Set("Content-Type", "application/json")
		analysisRouter(svc, uid).ServeHTTP(w, req)
		if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"PATTERN_CHANGED"`) {
			t.Fatalf("old legacy page apply status=%d body=%s want 409 PATTERN_CHANGED", w.Code, w.Body)
		}
		if countRows(t, g, `SELECT COUNT(*) FROM rule_apply_runs WHERE user_id = ?`, uid) != 0 ||
			countRows(t, g, `SELECT COUNT(*) FROM transactions WHERE user_id = ? AND category_id IS NOT NULL`, uid) != 0 {
			t.Fatal("stale legacy page apply changed ledger rows or created an undo run")
		}
		preview, err := svc.Organize(t.Context(), uid, true, service.PatternRequest{})
		if err != nil || len(preview.Groups) == 0 {
			t.Fatalf("legacy preview after discard=%+v err=%v", preview, err)
		}
		raw := organizeHTTP(t, svc, uid, `{"scope":"organize","dry_run":true}`)
		if note2, _ := raw["discard_note"].(string); note2 == "" {
			t.Fatalf("reopened legacy preview missing explanation: %+v", raw)
		}
		if preview.Groups[0].Key == oldKey {
			t.Fatal("refreshed legacy preview reused the stale selection key")
		}
		applied, err := svc.Organize(t.Context(), uid, false, service.PatternRequest{Selected: []string{preview.Groups[0].Key}})
		if err != nil || applied.Recategorized != 1 {
			t.Fatalf("explicit refreshed legacy apply=%+v err=%v", applied, err)
		}
	})

	t.Run("discard is owner scoped", func(t *testing.T) {
		g, uid, acct, fake, settings, svc := manualAnalysisFixture(t, 1)
		mkTxn(t, g, uid, acct, merchant("Owner Market"))
		startOrdinaryJob(t, svc, uid)
		ownerJob := jobFromDB(t, g, uid)

		_, uid2, acct2, fake2, settings2, svc2 := manualAnalysisFixture(t, 1)
		mkTxn(t, g, uid2, acct2, merchant("Other Market"))
		startOrdinaryJob(t, svc2, uid2)
		otherJob := jobFromDB(t, g, uid2)

		code, _ := analysisPost(t, svc2, uid2, fmt.Sprintf(`{"action":"discard","job_id":%d}`, ownerJob.ID))
		if code != http.StatusNotFound {
			t.Fatalf("cross-user discard status=%d want 404", code)
		}
		if got := jobFromDB(t, g, uid); got.State != "running" || manualJobItems(t, g, uid, ownerJob.ID) == 0 {
			t.Fatalf("cross-user discard changed owner job=%+v", got)
		}
		if got := jobFromDB(t, g, uid2); got.State != "running" || manualJobItems(t, g, uid2, otherJob.ID) == 0 {
			t.Fatalf("owner discard changed other job=%+v", got)
		}
		discardAnalysis(t, svc, uid, ownerJob.ID)
		if got := jobFromDB(t, g, uid2); got.State != "running" || manualJobItems(t, g, uid2, otherJob.ID) == 0 {
			t.Fatalf("owner discard affected other user job=%+v", got)
		}
		if got := jobFromDB(t, g, uid); got.State != "discarded" {
			t.Fatalf("owner job=%+v", got)
		}
		_ = settings
		_ = fake
		_ = settings2
		_ = fake2
	})
}
