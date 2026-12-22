package router_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// An administrator's save is the confirmation: no acknowledgement field, and
// the last save wins. Keys and URL paths never come back, and members cannot
// see or change connections.
func TestAISettingsSaveWithoutConfirm(t *testing.T) {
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

	var gotAuth, gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		_, _ = w.Write([]byte(`{"data":[{"id":"model-one"},{"id":"model-two"}]}`))
	}))
	defer upstream.Close()
	sampleReply, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
		"message":       map[string]any{"content": `{"verdicts":[{"ref":0,"category_slug":"coffee","confidence":0.9,"reason":"Name"}]}`},
		"finish_reason": "stop",
	}}})

	password := "synthetic-ai-settings-password"
	hash, err := auth.HashPassword(password)
	check(err)
	people := map[bool]model.User{}
	for _, admin := range []bool{true, false} {
		u := model.User{
			Email: fmt.Sprintf("ai-settings-%t-%d@example.test", admin, time.Now().UnixNano()), PasswordHash: hash, IsAdmin: admin,
			PrimaryCurrencyAssetID: testutil.LookupUSDAssetID(t, db), LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
		}
		check(db.Create(&u).Error)
		people[admin] = u
	}
	app := router.NewWithOptions(config.Config{SessionSecret: "synthetic-ai-settings-session"}, db, router.Options{
		AISampleTransport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(sampleReply))}, nil
		}),
	})
	request := func(cookie *http.Cookie, method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(cookie)
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		if res.Code != want {
			t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, want, res.Body)
		}
		if strings.Contains(res.Body.String(), "secret-key") || strings.Contains(res.Body.String(), "/private/v1") {
			t.Fatalf("%s %s leaked a key or a URL path: %s", method, path, res.Body)
		}
		return res.Body.String()
	}
	login := func(admin bool) *http.Cookie {
		body := fmt.Sprintf(`{"email":%q,"password":%q}`, people[admin].Email, password)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/signin", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		app.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("sign in: %d %s", res.Code, res.Body)
		}
		return res.Result().Cookies()[0]
	}
	admin, member := login(true), login(false)

	var created struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	body := request(admin, "POST", "/ai/connections", fmt.Sprintf(`{"name":"Primary","protocol":"openai","endpoint":%q,"api_key":"first-secret-key"}`, upstream.URL+"/private/v1"), http.StatusCreated)
	check(json.Unmarshal([]byte(body), &created))
	conn := fmt.Sprintf("/ai/connections/%d", created.Data.ID)
	if models := request(admin, "GET", conn+"/models", "", http.StatusOK); gotAuth != "Bearer first-secret-key" || gotPath != "/private/v1/models" || !strings.Contains(models, `"model-two"`) {
		t.Fatalf("models=%s auth=%q path=%q", models, gotAuth, gotPath)
	}

	use := func(modelID string) string {
		return fmt.Sprintf(`{"connection_id":%d,"model":%q,"effort":"high"}`, created.Data.ID, modelID)
	}
	if saved := request(admin, "PUT", "/ai/use-cases/categorization", use("model-one"), http.StatusOK); !strings.Contains(saved, `"enabled":true`) || !strings.Contains(saved, `"model":"model-one"`) {
		t.Fatalf("saved: %s", saved)
	}
	if saved := request(admin, "PUT", "/ai/use-cases/categorization", use("model-two"), http.StatusOK); !strings.Contains(saved, `"model":"model-two"`) || strings.Contains(saved, "model-one") {
		t.Fatalf("the last save must win: %s", saved)
	}
	request(admin, "PATCH", conn, `{"api_key":"second-secret-key"}`, http.StatusOK)
	if request(admin, "GET", conn+"/models", "", http.StatusOK); gotAuth != "Bearer second-secret-key" {
		t.Fatalf("the replaced key was not used: %q", gotAuth)
	}
	if sample := request(admin, "POST", "/ai/use-cases/categorization/sample", "", http.StatusOK); !strings.Contains(sample, `"category_name":"Coffee"`) {
		t.Fatalf("sample: %s", sample)
	}
	request(admin, "DELETE", conn, "", http.StatusConflict)

	if view := request(member, "GET", "/ai/settings", "", http.StatusOK); !strings.Contains(view, `"can_manage":false`) || strings.Contains(view, `"connections"`) {
		t.Fatalf("member settings: %s", view)
	}
	for _, call := range [][2]string{
		{"POST", "/ai/connections"}, {"PATCH", conn}, {"DELETE", conn}, {"GET", conn + "/models"},
		{"PUT", "/ai/use-cases/statement_extraction"}, {"POST", "/ai/use-cases/categorization/sample"},
	} {
		request(member, call[0], call[1], `{}`, http.StatusForbidden)
	}
	request(admin, "PUT", "/ai/use-cases/categorization", `{}`, http.StatusOK)
	request(admin, "DELETE", conn, "", http.StatusNoContent)
}
