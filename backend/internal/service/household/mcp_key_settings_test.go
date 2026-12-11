package household_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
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

func TestMCPKeysAfterHouseholdDissolves(t *testing.T) {
	ctx := t.Context()
	households, _, db := newSvc(t)
	owner := seedUser(t, db, "dissolve-owner")
	member := seedUser(t, db, "dissolve-member")
	book := seedHouseholdRow(t, db, owner, "Closing household", 30)
	addMember(t, db, book.ID, owner, model.RoleOwner, nil)
	addMember(t, db, book.ID, member, model.RoleContributor, nil)

	cfg := config.Config{SessionSecret: testSecret, FrontendURL: "http://localhost"}
	engine := router.New(cfg, db)
	ownerSettings := readKeySession(t, db, engine, testSecret, owner)
	memberSettings := readKeySession(t, db, engine, testSecret, member)
	householdKey := ownerSettings(http.MethodPut, model.ScopeHousehold, http.StatusOK)
	personalKey := memberSettings(http.MethodPut, model.ScopePersonal, http.StatusOK)
	keys := auth.NewMCPKeyService(repository.NewMCPKeyRepository(db), testSecret)
	grant, err := keys.Authenticate(ctx, householdKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := households.Dissolve(ctx, owner, book.ID); err != nil {
		t.Fatal(err)
	}

	ownerSettings(http.MethodGet, "", http.StatusOK)
	ownerSettings(http.MethodPut, model.ScopeHousehold, http.StatusForbidden)
	if _, err := keys.Authenticate(ctx, householdKey); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("authentication after dissolution: %v", err)
	}
	if err := keys.CheckReadBook(ctx, owner, book.ID, grant.KeyHash); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("previous grant after dissolution: %v", err)
	}

	memberSettings(http.MethodPut, model.ScopeHousehold, http.StatusForbidden)
	memberSettings(http.MethodGet, model.ScopePersonal, http.StatusOK)
	personalGrant, err := keys.Authenticate(ctx, personalKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.CheckReadBook(ctx, member, 0, personalGrant.KeyHash); err != nil {
		t.Fatalf("personal book after dissolution: %v", err)
	}
}
