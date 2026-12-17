package router_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestGlobalAISettings_HTTP covers the administrator-managed global settings
// surface (#960): old per-user AI writes are rejected, connection secrets and
// URL paths never come back, model lists are queried only by admins, and a
// normal member cannot edit or see the connection list.
func TestGlobalAISettings(t *testing.T) {
	db := openTestDB(t).Begin()
	t.Cleanup(func() { db.Rollback() })
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	// Isolate the global tables inside the rolled-back transaction.
	check(db.Exec("DELETE FROM ai_use_cases").Error)
	check(db.Exec("DELETE FROM ai_connections").Error)

	token := fmt.Sprintf("global-ai-%d", time.Now().UnixNano())
	var gotAuth, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-6-luna"},{"id":"gpt-5.6-sol"}]}`))
	}))
	defer upstream.Close()

	password := "synthetic-global-ai-fixture"
	hash, err := auth.HashPassword(password)
	check(err)
	usd := testutil.LookupUSDAssetID(t, db)
	admin := model.User{
		Email: token + "-admin@example.test", PasswordHash: hash, IsAdmin: true,
		PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	member := model.User{
		Email: token + "-member@example.test", PasswordHash: hash,
		PrimaryCurrencyAssetID: usd, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	check(db.Create(&admin).Error)
	check(db.Create(&member).Error)
	app := router.New(config.Config{SessionSecret: "synthetic-global-ai-session"}, db)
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
	adminCookie := login(admin.Email)
	memberCookie := login(member.Email)

	// Old per-user AI writes are refused and return a refresh requirement.
	legacy := request("PATCH", "/me/settings", `{"preferred_provider":"openai","api_token":"old-secret","preferred_model":"gpt-6-luna"}`, adminCookie, http.StatusConflict)
	if !strings.Contains(legacy.Body.String(), `"code":"SETTINGS_REFRESH_REQUIRED"`) {
		t.Fatalf("legacy PATCH: %s", legacy.Body.String())
	}
	oldCount := int64(0)
	check(db.Model(&model.UserSettings{}).Where("user_id = ? AND (preferred_provider <> 'claude' OR preferred_model IS NOT NULL OR api_endpoint IS NOT NULL OR api_token_enc IS NOT NULL)", admin.ID).Count(&oldCount).Error)
	if oldCount != 0 {
		t.Fatalf("legacy AI fields were written: %d rows", oldCount)
	}

	initial := request("GET", "/ai/settings", "", adminCookie, http.StatusOK).Body.String()
	var initialReply struct {
		Data struct {
			CanManage   bool   `json:"can_manage"`
			Version     string `json:"version"`
			Connections []any  `json:"connections"`
			UseCases    []struct {
				Key     string `json:"key"`
				Enabled bool   `json:"enabled"`
			} `json:"use_cases"`
		} `json:"data"`
	}
	check(json.Unmarshal([]byte(initial), &initialReply))
	if !initialReply.Data.CanManage || initialReply.Data.Version == "" || len(initialReply.Data.UseCases) != 4 {
		t.Fatalf("initial settings: %s", initial)
	}
	for _, uc := range initialReply.Data.UseCases {
		if uc.Enabled {
			t.Fatalf("migration must start all use cases off: %s", initial)
		}
	}

	created := request("POST", "/ai/connections", fmt.Sprintf(`{"name":"Primary","protocol":"openai","endpoint":%q,"api_key":"global-secret-key"}`, upstream.URL+"/private/v1"), adminCookie, http.StatusCreated).Body.String()
	if !strings.Contains(created, `"id":`) || !strings.Contains(created, `"host":"127.0.0.1:`) || strings.Contains(created, "global-secret-key") || strings.Contains(created, "/private/v1") {
		t.Fatalf("create connection leaked or missed fields: %s", created)
	}
	var connReply struct {
		Data struct {
			ID       int64 `json:"id"`
			Revision int64 `json:"revision"`
		} `json:"data"`
	}
	check(json.Unmarshal([]byte(created), &connReply))

	models := request("GET", fmt.Sprintf("/ai/connections/%d/models", connReply.Data.ID), "", adminCookie, http.StatusOK).Body.String()
	if strings.Contains(models, "global-secret-key") || fmt.Sprint(gotAuth) != "Bearer global-secret-key" || gotPath != "/private/v1/models" || !strings.Contains(models, `"gpt-5.6-sol"`) {
		t.Fatalf("models=%s auth=%q path=%q", models, gotAuth, gotPath)
	}

	// Non-admin sees no connection list or editor permission and cannot write.
	memberView := request("GET", "/ai/settings", "", memberCookie, http.StatusOK).Body.String()
	if !strings.Contains(memberView, `"can_manage":false`) || strings.Contains(memberView, `"connections"`) {
		t.Fatalf("member settings: %s", memberView)
	}
	request("POST", "/ai/connections", `{"name":"No","protocol":"openai"}`, memberCookie, http.StatusForbidden)
	request("GET", fmt.Sprintf("/ai/connections/%d/models", connReply.Data.ID), "", memberCookie, http.StatusForbidden)

	// Admin enables categorization for everyone with an optimistic revision.
	current := request("GET", "/ai/settings", "", adminCookie, http.StatusOK).Body.String()
	var currentReply struct {
		Data struct {
			Version string `json:"version"`
		} `json:"data"`
	}
	check(json.Unmarshal([]byte(current), &currentReply))
	version := currentReply.Data.Version
	saved := request("PUT", "/ai/use-cases/categorization", fmt.Sprintf(`{"connection_id":%d,"model":"gpt-6-luna","effort":"high","revision":0,"config_version":%q,"confirm":true}`, connReply.Data.ID, version), adminCookie, http.StatusOK).Body.String()
	if !strings.Contains(saved, `"enabled":true`) || !strings.Contains(saved, `"effort":"high"`) || strings.Contains(saved, "global-secret-key") {
		t.Fatalf("saved use case: %s", saved)
	}
	// Repeating with the stale config version is refused rather than overwritten.
	request("PUT", "/ai/use-cases/personal_qa", fmt.Sprintf(`{"connection_id":%d,"model":"gpt-6-luna","revision":0,"config_version":%q}`, connReply.Data.ID, version), adminCookie, http.StatusConflict)

	// A referenced connection cannot be deleted.
	request("DELETE", fmt.Sprintf("/ai/connections/%d", connReply.Data.ID), "", adminCookie, http.StatusConflict)
}
