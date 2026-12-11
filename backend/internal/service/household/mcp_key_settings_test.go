package household_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"gorm.io/gorm"
)

func readKeySession(t *testing.T, db *gorm.DB, engine http.Handler, secret string, reader int64) func(string, string, int) string {
	t.Helper()
	session, err := auth.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	dbSession := &model.Session{UserID: reader, TokenHash: auth.HashToken(session, secret), ExpiresAt: time.Now().Add(time.Hour)}
	if err := db.Create(dbSession).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Delete(dbSession) })

	return func(method, scope string, expected int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/me/mcp-key", strings.NewReader(`{"scope":"`+scope+`"}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: session})
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		if rec.Code != expected {
			t.Fatalf("%s key HTTP %d, want %d", method, rec.Code, expected)
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("key response can be cached")
		}
		if method == http.MethodGet && expected == http.StatusOK {
			var response struct{ Data map[string]string }
			if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || len(response.Data) != 1 || response.Data["scope"] != scope {
				t.Fatal("status should expose only the selected book")
			}
		}
		if method != http.MethodPut || expected != 200 {
			return ""
		}
		var response struct{ Data struct{ Key string } }
		if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil || response.Data.Key == "" {
			t.Fatal("missing read key")
		}
		return response.Data.Key
	}
}

func TestMCPKeySettings_SessionAndBook(t *testing.T) {
	_, db := newAggregator(t)
	user := seedUser(t, db, "key-settings")
	cfg := config.Config{SessionSecret: "isolated-key-settings-secret", FrontendURL: "http://localhost"}
	engine := router.New(cfg, db)
	change := readKeySession(t, db, engine, cfg.SessionSecret, user)
	change(http.MethodPut, "household", http.StatusForbidden)
	key := change(http.MethodPut, "personal", http.StatusOK)
	change(http.MethodGet, "personal", http.StatusOK)
	// A read key cannot manage keys or stand in for the signed-in user.
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		req := httptest.NewRequest(method, "/api/v1/me/mcp-key", strings.NewReader(`{"scope":"personal"}`))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("%s key HTTP %d with a read key", method, w.Code)
		}
	}
	change(http.MethodDelete, "", http.StatusNoContent)
	change(http.MethodGet, "", http.StatusOK)
}
