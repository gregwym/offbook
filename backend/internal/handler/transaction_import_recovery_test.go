package handler

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

func TestMain(m *testing.M) {
	os.Exit(testutil.RunWithTestDB(m))
}

type statementTestEnv struct {
	g         *gorm.DB
	userID    int64
	accountID int64
	box       *crypto.SecretBox
	svc       *service.TransactionService
	gsvc      *service.GlobalAISettingsService
	h         *TransactionHandler
	router    *gin.Engine
}

func newStatementTestEnv(t *testing.T) *statementTestEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	g := testutil.OpenTestDB(t)
	usd := testutil.LookupUSDAssetID(t, g)
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	user := &model.User{
		Email: "stmt-" + suffix + "@example.test", PasswordHash: "x", IsAdmin: true,
		PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	if err := g.Create(user).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	account := &model.Account{
		UserID: user.ID, Name: "stmt-account-" + suffix, InstitutionSlug: "fixture",
		AccountType: "checking", PrimaryQuoteAssetID: usd, IsActive: true,
	}
	if err := g.Create(account).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	sum := sha256.Sum256([]byte("synthetic-handler-session-" + suffix))
	box, err := crypto.NewSecretBox(sum[:])
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewTransactionService(repository.NewTransactionRepository(g), repository.NewAccountRepository(g), repository.NewCategoryRepository(g)).
		WithJobRepo(repository.NewIngestionJobRepository(g))
	gsvc := service.NewGlobalAISettingsService(g, box)
	h := NewTransactionHandler(svc).WithGlobalAI(gsvc)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), user.ID))
		c.Next()
	})
	h.Register(api)

	t.Cleanup(func() {
		_ = g.Exec("DELETE FROM ai_use_cases").Error
		_ = g.Exec("DELETE FROM ai_connections").Error
		g.Unscoped().Where("account_id = ?", account.ID).Delete(&model.Transaction{})
		g.Unscoped().Where("account_id = ?", account.ID).Delete(&model.Position{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.IngestionJob{})
		g.Unscoped().Delete(&model.Account{}, account.ID)
		g.Unscoped().Delete(&model.User{}, user.ID)
	})
	return &statementTestEnv{g: g, userID: user.ID, accountID: account.ID, box: box, svc: svc, gsvc: gsvc, h: h, router: r}
}

func (e *statementTestEnv) bindExtraction(t *testing.T, endpoint, modelID string) (connID int64, version string) {
	t.Helper()
	conn, err := e.gsvc.CreateConnection(t.Context(), e.userID, service.CreateAIConnectionInput{Name: "Mock " + modelID, Protocol: "openai", Endpoint: endpoint + "/v1", APIKey: "synthetic-key-" + modelID})
	if err != nil {
		t.Fatalf("create connection: %v", err)
	}
	if _, err := e.gsvc.SaveUseCase(t.Context(), e.userID, model.AIUseCaseStatementExtraction, service.SaveAIUseCaseInput{
		ConnectionID: &conn.ID, Model: modelID,
	}); err != nil {
		t.Fatalf("bind extraction: %v", err)
	}
	return conn.ID, e.settingsVersion(t)
}

func (e *statementTestEnv) settingsVersion(t *testing.T) string {
	t.Helper()
	settings, err := e.gsvc.Get(t.Context(), e.userID)
	if err != nil {
		t.Fatal(err)
	}
	return settings.Version
}

func (e *statementTestEnv) switchExtraction(t *testing.T, connID int64, modelID string) string {
	t.Helper()
	if _, err := e.gsvc.SaveUseCase(t.Context(), e.userID, model.AIUseCaseStatementExtraction, service.SaveAIUseCaseInput{
		ConnectionID: &connID, Model: modelID,
	}); err != nil {
		t.Fatalf("switch extraction: %v", err)
	}
	next, err := e.gsvc.Get(t.Context(), e.userID)
	if err != nil {
		t.Fatal(err)
	}
	return next.Version
}

func (e *statementTestEnv) turnExtractionOff(t *testing.T) string {
	t.Helper()
	if _, err := e.gsvc.SaveUseCase(t.Context(), e.userID, model.AIUseCaseStatementExtraction, service.SaveAIUseCaseInput{}); err != nil {
		t.Fatalf("turn extraction off: %v", err)
	}
	next, err := e.gsvc.Get(t.Context(), e.userID)
	if err != nil {
		t.Fatal(err)
	}
	return next.Version
}

func mockExtractionBody() []byte {
	inner := map[string]any{
		"statement": map[string]any{"institution": "Example Bank", "account_type": "checking", "currency": "USD", "page_count": 1},
		"pages":     []any{map[string]any{"page": 1, "kind": "transactions", "rows_count": 1, "complete": true}},
		"rows": []any{map[string]any{
			"date": "2026-05-15", "amount": "-4.50", "description": "Coffee", "confidence": 0.95,
			"page": 1, "source_text": "05/15 Coffee -4.50",
		}},
		"summary": map[string]any{"opening": "100.00", "net": "-4.50", "closing": "95.50"},
	}
	content, _ := json.Marshal(inner)
	reply, _ := json.Marshal(map[string]any{
		"choices": []any{map[string]any{
			"finish_reason": "stop",
			"message":       map[string]any{"role": "assistant", "content": string(content)},
		}},
	})
	return reply
}

func (e *statementTestEnv) postExtract(t *testing.T, filename string, data []byte, version string) *httptest.ResponseRecorder {
	t.Helper()
	req := statementfile.Multipart(t, fmt.Sprintf("/api/v1/imports?account_id=%d", e.accountID), filename, data, map[string]string{
		"consent": "true", "config_version": version, "allow_duplicate": "true",
	})
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *statementTestEnv) postExtractJSON(t *testing.T, filename string, data []byte, version string) (int, int64, string) {
	t.Helper()
	rec := e.postExtract(t, filename, data, version)
	var env struct {
		Data struct {
			ID     int64  `json:"id"`
			Status string `json:"status"`
			Code   string `json:"code"`
		} `json:"data"`
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	if rec.Code >= 400 {
		return rec.Code, env.Data.ID, env.Code
	}
	return rec.Code, env.Data.ID, env.Data.Status
}

func (e *statementTestEnv) jobState(t *testing.T, jobID int64) *model.IngestionJob {
	t.Helper()
	job, err := repository.NewIngestionJobRepository(e.g).GetForUser(t.Context(), e.userID, jobID)
	if err != nil {
		t.Fatalf("get job %d: %v", jobID, err)
	}
	return job
}

func (e *statementTestEnv) waitJobDone(t *testing.T, jobID int64) *model.IngestionJob {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		job := e.jobState(t, jobID)
		if job.Status != "processing" {
			return job
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %d stayed processing: %+v", jobID, job)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

var photoSeq atomic.Int64

func syntheticPhoto(label string) []byte {
	return []byte("\x89PNG\r\n\x1a\n" + label + fmt.Sprintf("-%d", photoSeq.Add(1)))
}

// TestStatementConsentAndRouting_BlockingReceiverSendsOnce drives the real
// import route against a mock receiver that keeps the first response open.
// Resubmitting while the response is in flight, polling/listing, closing and
// resuming, or racing several simultaneous requests must all return the same
// job and reach the receiver exactly once for that file.
func TestStatementConsentAndRouting_BlockingReceiverSendsOnce(t *testing.T) {
	env := newStatementTestEnv(t)
	var calls atomic.Int32
	started := make(chan struct{}, 4)
	release := make(chan struct{})
	body := mockExtractionBody()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		calls.Add(1)
		started <- struct{}{}
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-vision")

	photo := syntheticPhoto("blocked")
	code, jobID, status := env.postExtractJSON(t, "blocked.png", photo, version)
	if code != http.StatusAccepted || jobID == 0 || status != "processing" {
		t.Fatalf("first extract = code %d job %d status %q", code, jobID, status)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("mock receiver was not reached")
	}
	// A second request while the first response is still open returns the
	// same job and must not launch another send.
	code2, jobID2, _ := env.postExtractJSON(t, "blocked.png", photo, version)
	if code2 != http.StatusAccepted || jobID2 != jobID {
		t.Fatalf("resubmit while in flight = code %d job %d, want 202 same job %d", code2, jobID2, jobID)
	}
	if calls.Load() != 1 {
		t.Fatalf("receiver calls after resubmit = %d, want 1", calls.Load())
	}
	// Closing and reopening polls the same job and lists it as active.
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/imports/%d", jobID), nil)
	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get job = %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/imports?account_id=%d", env.accountID), nil)
	rec = httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list activity = %d", rec.Code)
	}
	var activity struct {
		Active []struct {
			ID int64 `json:"id"`
		} `json:"active"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &activity); err != nil {
		t.Fatal(err)
	}
	foundActive := false
	for _, a := range activity.Active {
		if a.ID == jobID {
			foundActive = true
		}
	}
	if !foundActive {
		t.Fatalf("active list did not include resumable job: %s", rec.Body)
	}
	close(release)
	done := env.waitJobDone(t, jobID)
	if done.Status != "extracted" {
		t.Fatalf("job after release = %+v, want extracted", done)
	}
	if calls.Load() != 1 {
		t.Fatalf("receiver calls after completion = %d, want 1", calls.Load())
	}
	// The list says that a preview waits. Only the job itself carries it.
	view := func(path string) string {
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Body.String()
	}
	if list := view(fmt.Sprintf("/api/v1/imports?account_id=%d", env.accountID)); !strings.Contains(list, `"phase":"preview"`) || strings.Contains(list, `"preview":{`) {
		t.Fatalf("list of a waiting preview = %s", list)
	}
	if one := view(fmt.Sprintf("/api/v1/imports/%d", jobID)); !strings.Contains(one, `"preview":{`) {
		t.Fatalf("waiting job = %s", one)
	}

	// Simultaneous first requests for a new file: exactly one creates the job
	// and only that creator starts execution.
	photo2 := syntheticPhoto("concurrent")
	const racers = 6
	var wg sync.WaitGroup
	ids := make([]int64, racers)
	codes := make([]int, racers)
	start := make(chan struct{})
	for i := range racers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			codes[i], ids[i], _ = env.postExtractJSON(t, "concurrent.png", photo2, version)
		}(i)
	}
	close(start)
	wg.Wait()
	firstID := int64(0)
	for i := range racers {
		if codes[i] != http.StatusAccepted || ids[i] == 0 {
			t.Fatalf("racer %d = code %d job %d", i, codes[i], ids[i])
		}
		if firstID == 0 {
			firstID = ids[i]
		}
		if ids[i] != firstID {
			t.Fatalf("racer %d got job %d, want %d", i, ids[i], firstID)
		}
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		// The receiver may still be blocked from the first job only; for the
		// second job it should also be reached. Drain one token if needed.
	}
	done2 := env.waitJobDone(t, firstID)
	if done2.Status != "extracted" {
		t.Fatalf("concurrent job = %+v, want extracted", done2)
	}
	if calls.Load() != 2 {
		t.Fatalf("receiver calls after concurrent requests = %d, want 2 total", calls.Load())
	}
}

// TestStatementRecovery_SettingsExpiredBeforeSend changes the global settings
// in both windows: after confirmation was accepted but before the runner
// starts, and while the background runner waits before its pre-send recheck.
// Neither the old nor the new destination may receive a request.
func TestStatementRecovery_SettingsExpiredBeforeSend(t *testing.T) {
	env := newStatementTestEnv(t)
	var oldCalls, newCalls atomic.Int32
	body := mockExtractionBody()
	oldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oldCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer oldSrv.Close()
	newSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		newCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	defer newSrv.Close()

	newConn, err := env.gsvc.CreateConnection(t.Context(), env.userID, service.CreateAIConnectionInput{
		Name: "Mock new", Protocol: "openai", Endpoint: newSrv.URL + "/v1", APIKey: "synthetic-key-new",
	})
	if err != nil {
		t.Fatal(err)
	}
	oldConnID, vOld := env.bindExtraction(t, oldSrv.URL, "model-old")

	// Window 1: confirmation accepted and job persisted at vOld; settings
	// switch to the new connection before the runner starts.
	doc := ingestion.Document{Filename: "window1.png", MIME: "image/png", Data: syntheticPhoto("window1")}
	now := time.Now().UTC()
	resolvedOld, err := env.gsvc.ResolveVersion(t.Context(), model.AIUseCaseStatementExtraction, vOld)
	if err != nil || resolvedOld == nil {
		t.Fatalf("resolve old target: %+v err %v", resolvedOld, err)
	}
	job, created, err := env.svc.StartStatementExtraction(t.Context(), env.userID, env.accountID, oldConnID, doc, &now, vOld, true)
	if err != nil || !created {
		t.Fatalf("start window1 job: created=%v err=%v", created, err)
	}
	vNew := env.switchExtraction(t, newConn.ID, "model-new")
	if vNew == vOld {
		t.Fatal("switching the use case did not change the configuration version")
	}
	env.h.runImport(resolvedOld, env.userID, env.accountID, job.ID, doc)
	failed1 := env.jobState(t, job.ID)
	if failed1.Status != "failed" || failed1.ErrorCode == nil || *failed1.ErrorCode != "target_changed" || failed1.DispatchState != "not_sent" {
		t.Fatalf("window1 job = %+v, want failed/target_changed/not_sent", failed1)
	}
	if oldCalls.Load() != 0 || newCalls.Load() != 0 {
		t.Fatalf("window1 sends old=%d new=%d, want 0/0", oldCalls.Load(), newCalls.Load())
	}

	// Window 2: the real route accepts the current vNew and starts the
	// background runner; block it after local preparation, switch back to the
	// old connection, then let the pre-send recheck run.
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	env.h.beforeDispatchRecheck = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}
	defer func() { env.h.beforeDispatchRecheck = nil }()
	doc2 := syntheticPhoto("window2")
	code, jobID2, status := env.postExtractJSON(t, "window2.png", doc2, vNew)
	if code != http.StatusAccepted || jobID2 == 0 || status != "processing" {
		t.Fatalf("window2 route = code %d job %d status %q", code, jobID2, status)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("runner did not reach pre-send recheck hook")
	}
	env.switchExtraction(t, oldConnID, "model-old")
	close(release)
	failed2 := env.waitJobDone(t, jobID2)
	if failed2.Status != "failed" || failed2.ErrorCode == nil || *failed2.ErrorCode != "target_changed" || failed2.DispatchState != "not_sent" {
		t.Fatalf("window2 job = %+v, want failed/target_changed/not_sent", failed2)
	}
	if oldCalls.Load() != 0 || newCalls.Load() != 0 {
		t.Fatalf("window2 sends old=%d new=%d, want 0/0", oldCalls.Load(), newCalls.Load())
	}

	// Disabled extraction: a job persisted before an administrator turns the
	// use case off also fails without sending.
	vCurrent := env.switchExtraction(t, oldConnID, "model-old")
	doc3 := ingestion.Document{Filename: "window3.png", MIME: "image/png", Data: syntheticPhoto("window3")}
	resolved3, err := env.gsvc.ResolveVersion(t.Context(), model.AIUseCaseStatementExtraction, vCurrent)
	if err != nil || resolved3 == nil {
		t.Fatalf("resolve vCurrent: %+v %v", resolved3, err)
	}
	job3, created, err := env.svc.StartStatementExtraction(t.Context(), env.userID, env.accountID, oldConnID, doc3, &now, vCurrent, true)
	if err != nil || !created {
		t.Fatalf("start off job: created=%v err=%v", created, err)
	}
	env.turnExtractionOff(t)
	env.h.runImport(resolved3, env.userID, env.accountID, job3.ID, doc3)
	failed3 := env.jobState(t, job3.ID)
	if failed3.Status != "failed" || failed3.ErrorCode == nil || *failed3.ErrorCode != "target_changed" || failed3.DispatchState != "not_sent" {
		t.Fatalf("disabled job = %+v, want failed/target_changed/not_sent", failed3)
	}
	if oldCalls.Load() != 0 || newCalls.Load() != 0 {
		t.Fatalf("disabled sends old=%d new=%d, want 0/0", oldCalls.Load(), newCalls.Load())
	}

	// Reconfirming against the new target after an explicit switch sends once.
	vFinal := env.switchExtraction(t, newConn.ID, "model-new")
	doc4 := syntheticPhoto("reconfirmed")
	codeFinal, jobIDFinal, statusFinal := env.postExtractJSON(t, "reconfirmed.png", doc4, vFinal)
	if codeFinal != http.StatusAccepted || jobIDFinal == 0 || statusFinal != "processing" {
		t.Fatalf("reconfirmed route = code %d job %d status %q", codeFinal, jobIDFinal, statusFinal)
	}
	doneFinal := env.waitJobDone(t, jobIDFinal)
	if doneFinal.Status != "extracted" {
		t.Fatalf("reconfirmed job = %+v, want extracted", doneFinal)
	}
	if oldCalls.Load() != 0 || newCalls.Load() != 1 {
		t.Fatalf("reconfirmed sends old=%d new=%d, want 0/1", oldCalls.Load(), newCalls.Load())
	}
}

// Reading a file can take several requests. None is sent once its account is
// hidden, and after it is shown again the import says what happened.
func TestStatementReading_StopsWhenTheAccountIsHidden(t *testing.T) {
	for name, sent := range map[string]int32{"before the first request": 0, "before a repeated one": 1} {
		t.Run(name, func(t *testing.T) {
			env := newStatementTestEnv(t)
			hide := func(hidden bool) {
				if err := env.g.Model(&model.Account{}).Where("id = ?", env.accountID).Update("is_active", !hidden).Error; err != nil {
					t.Error(err)
				}
			}
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) > 1 {
					_, _ = w.Write(mockExtractionBody())
					return
				}
				hide(true)
				w.WriteHeader(http.StatusBadRequest) // it is asked again with a smaller limit
				_, _ = w.Write([]byte(`{"error":{"message":"max_completion_tokens is too large"}}`))
			}))
			defer provider.Close()
			_, version := env.bindExtraction(t, provider.URL, "model-hidden")
			if sent == 0 {
				env.h.beforeDispatchRecheck = func() { hide(true) }
			}
			code, jobID, _ := env.postExtractJSON(t, "hidden.png", syntheticPhoto("hidden"), version)
			if code != http.StatusAccepted {
				t.Fatalf("start = %d", code)
			}
			job := env.waitJobDone(t, jobID)
			if calls.Load() != sent {
				t.Errorf("%d requests were sent, want %d", calls.Load(), sent)
			}
			if job.Status != "failed" || job.ErrorCode == nil || *job.ErrorCode != "account_hidden" {
				t.Errorf("job = %+v", job)
			}
			hide(false)
			failed, err := env.svc.ListFailedImports(t.Context(), env.userID, env.accountID)
			if err != nil || len(failed) != 1 || !failed[0].Attention {
				t.Errorf("failed imports = %+v, %v", failed, err)
			}
		})
	}
}

// A failed reading stays in the account's import list with its reason, and
// asks for attention until the owner dismisses it. The same file can be read
// again.
func TestImportHistory_ListsFailures(t *testing.T) {
	env := newStatementTestEnv(t)
	cut := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"length","message":{"role":"assistant","content":"{"}}]}`))
	}))
	defer cut.Close()
	_, version := env.bindExtraction(t, cut.URL, "mock-vision")
	_, jobID, _ := env.postExtractJSON(t, "cut.png", syntheticPhoto("cut"), version)
	env.waitJobDone(t, jobID)

	type failure struct {
		ID        int64  `json:"id"`
		Code      string `json:"error_code"`
		Message   string `json:"error_message"`
		Attention bool   `json:"attention"`
	}
	list := func() []failure {
		t.Helper()
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/imports?account_id=%d", env.accountID), nil))
		var body struct {
			Failed []failure `json:"failed"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
			t.Fatalf("list = %d %s (%v)", rec.Code, rec.Body, err)
		}
		return body.Failed
	}
	got := list()
	if len(got) != 1 || got[0].ID != jobID || got[0].Code != "incomplete" || got[0].Message == "" || !got[0].Attention {
		t.Fatalf("failed = %+v, want job %d incomplete that asks for attention", got, jobID)
	}
	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/v1/imports/%d/discard", jobID), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("dismiss = %d %s", rec.Code, rec.Body)
	}
	if again := list(); len(again) != 1 || again[0].Code != "incomplete" || again[0].Attention {
		t.Fatalf("failed after dismissal = %+v, want the reason without attention", again)
	}
	code, retryID, _ := env.postExtractJSON(t, "cut.png", syntheticPhoto("cut"), version)
	if code != http.StatusAccepted || retryID == 0 || retryID == jobID {
		t.Fatalf("same file again = %d job %d, want a new job after %d", code, retryID, jobID)
	}
	env.waitJobDone(t, retryID)
	if again := list(); len(again) != 2 || again[0].ID != retryID || !again[0].Attention || again[1].Attention {
		t.Fatalf("failed after the second reading = %+v, want only job %d to ask for attention", again, retryID)
	}
}
