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

func TestAIModelListReportsThinkingDepths(t *testing.T) {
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
	unknown := modelsReply.Data.Capabilities["proxy-new"].Effort
	if unknown.Status != "unknown" || len(unknown.Options) != 0 {
		t.Fatalf("unknown capability = %+v", unknown)
	}

	// Missing model metadata never stops a save: the owner's choice is stored
	// as given.
	modelsFail.Store(true)
	if resp := request("GET", fmt.Sprintf("/ai/connections/%d/models", connReply.Data.ID), "", cookie, http.StatusBadGateway); !strings.Contains(resp.Body.String(), `"code":"MODELS_UNAVAILABLE"`) {
		t.Fatalf("model list outage response = %s", resp.Body)
	}
	if saved := request("PUT", "/ai/use-cases/statement_extraction", fmt.Sprintf(`{"connection_id":%d,"model":"proxy-new","effort":"high"}`, connReply.Data.ID), cookie, http.StatusOK).Body.String(); !strings.Contains(saved, `"model":"proxy-new","effort":"high"`) {
		t.Fatalf("saved = %s", saved)
	}
}

func TestOllamaReportsThinkingDepths(t *testing.T) {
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
	if saved := request("PUT", "/ai/use-cases/statement_extraction", fmt.Sprintf(`{"connection_id":%d,"model":"future-model","effort":"future-level"}`, connReply.Data.ID), cookie, http.StatusOK).Body.String(); !strings.Contains(saved, `"effort":"future-level"`) {
		t.Fatalf("saved = %s", saved)
	}
}
