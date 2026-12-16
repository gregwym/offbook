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

// TestUserSettingsModels_HTTP covers saved-provider model discovery: the
// backend uses the saved endpoint and token, never returns the token, keeps
// thinking depth in settings, and answers MODELS_UNAVAILABLE for Claude
// without a key and for Ollama (#954).
func TestUserSettingsModels_HTTP(t *testing.T) {
	db := openTestDB(t).Begin()
	t.Cleanup(func() { db.Rollback() })
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	token := fmt.Sprintf("models-%d", time.Now().UnixNano())
	var gotAuth, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-6-luna"},{"id":"gpt-5.6-sol"}]}`))
	}))
	defer upstream.Close()
	password := "synthetic-models-fixture"
	hash, err := auth.HashPassword(password)
	check(err)
	user := model.User{
		Email: token + "@example.test", PasswordHash: hash,
		PrimaryCurrencyAssetID: testutil.LookupUSDAssetID(t, db),
		LastScope:              model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	check(db.Create(&user).Error)
	app := router.New(config.Config{SessionSecret: "synthetic-models-session"}, db)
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
	cookie := request("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, user.Email, password), nil, http.StatusOK).Result().Cookies()[0]
	settingsBody := fmt.Sprintf(`{"preferred_provider":"openai","api_endpoint":%q,"api_token":"saved-key-954","preferred_model":"gpt-6-luna","reasoning_effort":"high","auto_categorize":true,"confirm_categorization":true}`, upstream.URL+"/v1")
	saved := request("PATCH", "/me/settings", settingsBody, cookie, http.StatusOK).Body.String()
	if strings.Contains(saved, "saved-key-954") || !strings.Contains(saved, `"reasoning_effort":"high"`) || !strings.Contains(saved, `"reasoning_efforts":["none","low","medium","high"]`) {
		t.Fatalf("settings response: %s", saved)
	}
	models := request("GET", "/me/settings/models", "", cookie, http.StatusOK).Body.String()
	var reply struct {
		Data struct {
			Models []string `json:"models"`
		} `json:"data"`
	}
	check(json.Unmarshal([]byte(models), &reply))
	if strings.Contains(models, "saved-key-954") || fmt.Sprint(reply.Data.Models) != "[gpt-5.6-sol gpt-6-luna]" || gotAuth != "Bearer saved-key-954" || gotPath != "/v1/models" {
		t.Fatalf("models=%s auth=%q path=%q", models, gotAuth, gotPath)
	}
	request("PATCH", "/me/settings", `{"preferred_provider":"ollama"}`, cookie, http.StatusOK)
	if unavailable := request("GET", "/me/settings/models", "", cookie, http.StatusBadGateway).Body.String(); !strings.Contains(unavailable, `"code":"MODELS_UNAVAILABLE"`) || strings.Contains(unavailable, "saved-key-954") {
		t.Fatalf("ollama fallback: %s", unavailable)
	}
	request("PATCH", "/me/settings", `{"preferred_provider":"claude"}`, cookie, http.StatusOK)
	if unavailable := request("GET", "/me/settings/models", "", cookie, http.StatusBadGateway).Body.String(); !strings.Contains(unavailable, `"code":"MODELS_UNAVAILABLE"`) {
		t.Fatalf("claude without key fallback: %s", unavailable)
	}
}
