package router_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestAIUseCaseModelCapabilitiesContract(t *testing.T) {
	db := openTestDB(t).Begin()
	t.Cleanup(func() { db.Rollback() })
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(db.Exec("DELETE FROM ai_use_cases").Error)
	check(db.Exec("DELETE FROM ai_connections").Error)

	var modelsFail atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/private/v1/models" || r.Header.Get("Authorization") != "Bearer global-secret-key" {
			http.Error(w, "unexpected upstream request", http.StatusBadRequest)
			return
		}
		if modelsFail.Load() {
			http.Error(w, "metadata down", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-6-luna"},{"id":"gpt-6.2-sol"},{"id":"proxy-new"}]}`))
	}))
	defer upstream.Close()

	password := "synthetic-effort-password"
	hash, err := auth.HashPassword(password)
	check(err)
	usd := testutil.LookupUSDAssetID(t, db)
	admin := model.User{
		Email: fmt.Sprintf("effort-%d@example.test", time.Now().UnixNano()), PasswordHash: hash, IsAdmin: true,
		PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	check(db.Create(&admin).Error)
	app := router.New(config.Config{SessionSecret: "synthetic-effort-session"}, db)
	request := func(method, path, body string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, want, res.Body)
		}
		return res
	}
	login := func(email string) *http.Cookie {
		w := request("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, email, password), nil, http.StatusOK)
		return w.Result().Cookies()[0]
	}
	cookie := login(admin.Email)
	created := request("POST", "/ai/connections", fmt.Sprintf(`{"name":"Proxy","protocol":"openai","endpoint":%q,"api_key":"global-secret-key"}`, upstream.URL+"/private/v1"), cookie, http.StatusCreated).Body.Bytes()
	var connReply struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	check(json.Unmarshal(created, &connReply))

	modelsBody := request("GET", fmt.Sprintf("/ai/connections/%d/models", connReply.Data.ID), "", cookie, http.StatusOK).Body.String()
	if strings.Contains(modelsBody, "global-secret-key") || strings.Contains(modelsBody, "/private/v1") {
		t.Fatalf("model list leaked secret or path: %s", modelsBody)
	}
	var modelsReply struct {
		Data struct {
			Models       []string `json:"models"`
			Capabilities map[string]struct {
				Effort struct {
					Status  string   `json:"status"`
					Options []string `json:"options"`
				} `json:"effort"`
			} `json:"capabilities"`
		} `json:"data"`
	}
	check(json.Unmarshal([]byte(modelsBody), &modelsReply))
	if fmt.Sprint(modelsReply.Data.Models) != "[gpt-6-luna gpt-6.2-sol proxy-new]" {
		t.Fatalf("models = %v", modelsReply.Data.Models)
	}
	luna := modelsReply.Data.Capabilities["gpt-6-luna"].Effort
	if luna.Status != "supported" || !strings.Contains(fmt.Sprint(luna.Options), "none") || !strings.Contains(fmt.Sprint(luna.Options), "xhigh") || !strings.Contains(fmt.Sprint(luna.Options), "max") {
		t.Fatalf("luna capability = %+v", luna)
	}
	sol := modelsReply.Data.Capabilities["gpt-6.2-sol"].Effort
	if sol.Status != "supported" || strings.Contains(fmt.Sprint(sol.Options), "none") || fmt.Sprint(sol.Options) != "[low medium high xhigh max]" {
		t.Fatalf("sol capability = %+v", sol)
	}
	unknown := modelsReply.Data.Capabilities["proxy-new"].Effort
	if unknown.Status != "unknown" || len(unknown.Options) != 0 {
		t.Fatalf("unknown capability = %+v", unknown)
	}

	settings := decodeAISettings(t, request("GET", "/ai/settings", "", cookie, http.StatusOK).Body.Bytes())
	version := settings.Data.Version
	request("PUT", "/ai/use-cases/personal_qa", fmt.Sprintf(`{"connection_id":%d,"model":"gpt-6.2-sol","effort":"none","revision":0,"config_version":%q}`, connReply.Data.ID, version), cookie, http.StatusBadRequest)
	if resp := request("PUT", "/ai/use-cases/personal_qa", fmt.Sprintf(`{"connection_id":%d,"model":"proxy-new","effort":"high","revision":0,"config_version":%q}`, connReply.Data.ID, version), cookie, http.StatusBadRequest); !strings.Contains(resp.Body.String(), `"code":"INVALID_REASONING_EFFORT"`) {
		t.Fatalf("unknown model effort response = %s", resp.Body)
	}
	saved := request("PUT", "/ai/use-cases/personal_qa", fmt.Sprintf(`{"connection_id":%d,"model":"gpt-6.2-sol","effort":"xhigh","revision":0,"config_version":%q}`, connReply.Data.ID, version), cookie, http.StatusOK).Body.Bytes()
	decoded := decodeAISettings(t, saved)
	qa := useCaseByKey(t, decoded, model.AIUseCasePersonalQA)
	if qa.Effort == nil || *qa.Effort != "xhigh" {
		t.Fatalf("saved QA = %+v", qa)
	}
	reopened := decodeAISettings(t, request("GET", "/ai/settings", "", cookie, http.StatusOK).Body.Bytes())
	if got := useCaseByKey(t, reopened, model.AIUseCasePersonalQA); got.Effort == nil || *got.Effort != "xhigh" {
		t.Fatalf("reopened QA effort = %+v", got)
	}

	// Unchanged saved choice survives a metadata outage; a changed target does not.
	current := decodeAISettings(t, request("GET", "/ai/settings", "", cookie, http.StatusOK).Body.Bytes())
	modelsFail.Store(true)
	again := decodeAISettings(t, request("PUT", "/ai/use-cases/personal_qa", fmt.Sprintf(`{"connection_id":%d,"model":"gpt-6.2-sol","effort":"xhigh","revision":%d,"config_version":%q}`, connReply.Data.ID, qa.Revision, current.Data.Version), cookie, http.StatusOK).Body.Bytes())
	if got := useCaseByKey(t, again, model.AIUseCasePersonalQA); got.Effort == nil || *got.Effort != "xhigh" {
		t.Fatalf("unchanged outage save changed effort: %+v", got)
	}
	maxed := useCaseByKey(t, again, model.AIUseCasePersonalQA)
	if resp := request("GET", fmt.Sprintf("/ai/connections/%d/models", connReply.Data.ID), "", cookie, http.StatusBadGateway); !strings.Contains(resp.Body.String(), `"code":"MODELS_UNAVAILABLE"`) {
		t.Fatalf("model list outage response = %s", resp.Body)
	}
	// A compatible proxy's own /models may be unavailable (the QA mock
	// scenario); a documented exact OpenAI Chat Completions ID still saves an
	// explicit level using the checked table without any extra list call.
	changed := decodeAISettings(t, request("PUT", "/ai/use-cases/personal_qa", fmt.Sprintf(`{"connection_id":%d,"model":"gpt-6-luna","effort":"xhigh","revision":%d,"config_version":%q}`, connReply.Data.ID, maxed.Revision, again.Data.Version), cookie, http.StatusOK).Body.Bytes())
	changedQA := useCaseByKey(t, changed, model.AIUseCasePersonalQA)
	if changedQA.Effort == nil || *changedQA.Effort != "xhigh" {
		t.Fatalf("documented OpenAI proxy save = %+v", changedQA)
	}
	if resp := request("PUT", "/ai/use-cases/personal_qa", fmt.Sprintf(`{"connection_id":%d,"model":"proxy-new-2","effort":"high","revision":%d,"config_version":%q}`, connReply.Data.ID, changedQA.Revision, changed.Data.Version), cookie, http.StatusBadRequest); !strings.Contains(resp.Body.String(), `"code":"INVALID_REASONING_EFFORT"`) {
		t.Fatalf("unknown changed target response = %s", resp.Body)
	}
	modelsFail.Store(false)
	request("PUT", "/ai/use-cases/personal_qa", fmt.Sprintf(`{"connection_id":%d,"model":"proxy-new-2","effort":null,"revision":%d,"config_version":%q}`, connReply.Data.ID, changedQA.Revision, changed.Data.Version), cookie, http.StatusOK)
}

func TestOllamaMetadataAuthorizesNewUseCaseEffortWithoutRelease(t *testing.T) {
	db := openTestDB(t).Begin()
	t.Cleanup(func() { db.Rollback() })
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(db.Exec("DELETE FROM ai_use_cases").Error)
	check(db.Exec("DELETE FROM ai_connections").Error)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"future-model"}]}`))
		case "/api/show":
			var body struct {
				Model string `json:"model"`
			}
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil || body.Model != "future-model" {
				http.Error(w, "bad show request", http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"thinking":{"values":["minimal","future-level"],"default":"minimal"}}`))
		default:
			http.Error(w, "unexpected path", http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	password := "synthetic-effort-password"
	hash, err := auth.HashPassword(password)
	check(err)
	usd := testutil.LookupUSDAssetID(t, db)
	admin := model.User{
		Email: fmt.Sprintf("ollama-effort-%d@example.test", time.Now().UnixNano()), PasswordHash: hash, IsAdmin: true,
		PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	check(db.Create(&admin).Error)
	app := router.New(config.Config{SessionSecret: "synthetic-effort-session"}, db)
	request := func(method, path, body string, cookie *http.Cookie, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, want, res.Body)
		}
		return res
	}
	cookie := request("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, admin.Email, password), nil, http.StatusOK).Result().Cookies()[0]
	created := request("POST", "/ai/connections", fmt.Sprintf(`{"name":"Local","protocol":"ollama","endpoint":%q,"api_key":""}`, upstream.URL), cookie, http.StatusCreated).Body.String()
	var connReply struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	check(json.Unmarshal([]byte(created), &connReply))
	modelsBody := request("GET", fmt.Sprintf("/ai/connections/%d/models", connReply.Data.ID), "", cookie, http.StatusOK).Body.String()
	if !strings.Contains(modelsBody, `"status":"supported"`) || !strings.Contains(modelsBody, `"minimal"`) || !strings.Contains(modelsBody, `"future-level"`) {
		t.Fatalf("Ollama capability response = %s", modelsBody)
	}
	version := decodeAISettings(t, request("GET", "/ai/settings", "", cookie, http.StatusOK).Body.Bytes()).Data.Version
	saved := decodeAISettings(t, request("PUT", "/ai/use-cases/statement_extraction", fmt.Sprintf(`{"connection_id":%d,"model":"future-model","effort":"future-level","revision":0,"config_version":%q}`, connReply.Data.ID, version), cookie, http.StatusOK).Body.Bytes())
	if got := useCaseByKey(t, saved, model.AIUseCaseStatementExtraction); got.Effort == nil || *got.Effort != "future-level" {
		t.Fatalf("saved Ollama effort = %+v", got)
	}
}
