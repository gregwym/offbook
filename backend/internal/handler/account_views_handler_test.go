package handler_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

type accountViewsAPI struct {
	t      *testing.T
	router *gin.Engine
}

func newAccountViewsAPI(t *testing.T) (*accountViewsAPI, *model.User, *model.User) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	g := testutil.OpenTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	mkUser := func(name string) *model.User {
		u := model.User{
			Email: name + "-" + time.Now().Format("150405.000000000") + "@example.test", PasswordHash: "x",
			PrimaryCurrencyAssetID: testutil.LookupUSDAssetID(t, g), LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
		}
		if err := g.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		return &u
	}
	first, second := mkUser("first"), mkUser("second")
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		if apiUser != nil {
			c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), *apiUser))
		}
		c.Next()
	})
	savedReports := service.NewSavedReportService(repository.NewSavedReportRepository(g))
	handler.NewUserSettingsHandler(service.NewUserSettingsService(repository.NewUserSettingsRepository(g))).
		WithSavedReports(savedReports).Register(api)
	handler.NewSavedReportHandler(savedReports).Register(api)
	return &accountViewsAPI{t: t, router: r}, first, second
}

// apiUser is the account whose calls the helper below makes.
var apiUser *int64

func (a *accountViewsAPI) do(as *model.User, method, path, body string) *httptest.ResponseRecorder {
	a.t.Helper()
	apiUser = &as.ID
	w := httptest.NewRecorder()
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	a.router.ServeHTTP(w, req)
	return w
}

func TestUserSettingsNavOrderPerBook(t *testing.T) {
	a, first, second := newAccountViewsAPI(t)
	const path = "/me/settings"
	res := a.do(first, http.MethodGet, path, "")
	if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "nav_order") {
		t.Fatalf("fresh settings: %d %s", res.Code, res.Body)
	}
	res = a.do(first, http.MethodPatch, path, `{"nav_order_personal":["budgets","insights","settings"]}`)
	if res.Code != http.StatusOK ||
		!strings.Contains(res.Body.String(), `"nav_order_personal":["budgets","insights","settings"]`) ||
		strings.Contains(res.Body.String(), "nav_order_household") {
		t.Fatalf("set personal: %d %s", res.Code, res.Body)
	}
	res = a.do(first, http.MethodPatch, path, `{"nav_order_household":["goals","settings"]}`)
	if res.Code != http.StatusOK ||
		!strings.Contains(res.Body.String(), `"nav_order_personal":["budgets","insights","settings"]`) ||
		!strings.Contains(res.Body.String(), `"nav_order_household":["goals","settings"]`) {
		t.Fatalf("set household: %d %s", res.Code, res.Body)
	}
	// Another preference leaves both book orders alone.
	res = a.do(first, http.MethodPatch, path, `{"classification_preferences":"Tea is Coffee."}`)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"nav_order_household":["goals","settings"]`) {
		t.Fatalf("other preference: %d %s", res.Code, res.Body)
	}
	// Reset clears only the named book.
	res = a.do(first, http.MethodPatch, path, `{"nav_order_personal":null}`)
	if res.Code != http.StatusOK || strings.Contains(res.Body.String(), "nav_order_personal") ||
		!strings.Contains(res.Body.String(), `"nav_order_household":["goals","settings"]`) {
		t.Fatalf("clear personal: %d %s", res.Code, res.Body)
	}
	if res = a.do(first, http.MethodPatch, path, `{"nav_order_personal":"not-a-list"}`); res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "INVALID_REQUEST") {
		t.Fatalf("bad shape: %d %s", res.Code, res.Body)
	}
	// The second account keeps its own settings.
	if res = a.do(second, http.MethodGet, path, ""); res.Code != http.StatusOK || strings.Contains(res.Body.String(), "nav_order") {
		t.Fatalf("second settings: %d %s", res.Code, res.Body)
	}
	if res = a.do(first, http.MethodGet, path, ""); res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"nav_order_household":["goals","settings"]`) {
		t.Fatalf("first settings after second read: %d %s", res.Code, res.Body)
	}
}

type savedReportBody struct {
	Data struct {
		ID    int64  `json:"id"`
		Scope string `json:"scope"`
		Name  string `json:"name"`
		Query string `json:"query"`
	} `json:"data"`
}

func (a *accountViewsAPI) create(as *model.User, body string, code int) savedReportBody {
	a.t.Helper()
	res := a.do(as, http.MethodPost, "/me/saved-reports", body)
	if res.Code != code {
		a.t.Fatalf("create %s: %d %s", body, res.Code, res.Body)
	}
	var out savedReportBody
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		a.t.Fatal(err)
	}
	return out
}

func (a *accountViewsAPI) list(as *model.User) []savedReportBody {
	a.t.Helper()
	res := a.do(as, http.MethodGet, "/me/saved-reports", "")
	if res.Code != http.StatusOK {
		a.t.Fatalf("list: %d %s", res.Code, res.Body)
	}
	var out struct {
		Data []struct {
			ID    int64  `json:"id"`
			Scope string `json:"scope"`
			Name  string `json:"name"`
			Query string `json:"query"`
		} `json:"data"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		a.t.Fatal(err)
	}
	rows := make([]savedReportBody, len(out.Data))
	for i, row := range out.Data {
		rows[i].Data.ID, rows[i].Data.Scope, rows[i].Data.Name, rows[i].Data.Query = row.ID, row.Scope, row.Name, row.Query
	}
	return rows
}

func TestSavedReportsPerUserAndBook(t *testing.T) {
	a, first, second := newAccountViewsAPI(t)
	groceries := `{"scope":"personal","name":"Groceries","query":"tab=spending&category_id=1"}`
	firstRow := a.create(first, groceries, http.StatusCreated)
	if firstRow.Data.ID == 0 || firstRow.Data.Scope != "personal" || firstRow.Data.Name != "Groceries" {
		t.Fatalf("created: %+v", firstRow)
	}
	// The settings read that opens the app carries the owner's saved reports.
	res := a.do(first, http.MethodGet, "/me/settings", "")
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"saved_reports":[{"id":`) ||
		!strings.Contains(res.Body.String(), `"name":"Groceries"`) {
		t.Fatalf("settings with reports: %d %s", res.Code, res.Body)
	}
	if otherRes := a.do(second, http.MethodGet, "/me/settings", ""); otherRes.Code != http.StatusOK ||
		!strings.Contains(otherRes.Body.String(), `"saved_reports":[]`) {
		t.Fatalf("second settings before any report: %d %s", otherRes.Code, otherRes.Body)
	}
	// The same name in the other book is a separate report.
	household := a.create(first, `{"scope":"household","name":"Groceries","query":"tab=spending&category_id=1"}`, http.StatusCreated)
	if household.Data.ID == firstRow.Data.ID || household.Data.Scope != "household" {
		t.Fatalf("household: %+v", household)
	}
	// Another member does not see it and gets their own row.
	other := a.create(second, groceries, http.StatusCreated)
	if other.Data.ID == firstRow.Data.ID {
		t.Fatal("second account reused the first row")
	}
	if rows := a.list(second); len(rows) != 1 || rows[0].Data.ID != other.Data.ID {
		t.Fatalf("second list: %+v", rows)
	}
	// The household book belongs to each person too: the second member's
	// household report is their own row, not the first member's.
	otherHousehold := a.create(second, `{"scope":"household","name":"Groceries","query":"tab=spending&category_id=1"}`, http.StatusCreated)
	if otherHousehold.Data.ID == household.Data.ID {
		t.Fatal("second account reused the first household row")
	}
	if rows := a.list(second); len(rows) != 2 || rows[0].Data.ID != otherHousehold.Data.ID || rows[1].Data.ID != other.Data.ID {
		t.Fatalf("second list after household: %+v", rows)
	}
	// An exact duplicate is the same saved report, not a second copy.
	dup := a.create(first, groceries, http.StatusOK)
	if dup.Data.ID != firstRow.Data.ID {
		t.Fatalf("exact duplicate made a new row: %+v", dup)
	}
	// Only the same name with different content is kept beside it.
	changed := a.create(first, `{"scope":"personal","name":"Groceries","query":"tab=spending&category_id=2"}`, http.StatusCreated)
	if changed.Data.ID == firstRow.Data.ID {
		t.Fatal("same name with different content overwrote the first")
	}
	rows := a.list(first)
	if len(rows) != 3 {
		t.Fatalf("first list: %+v", rows)
	}
	// Rename and change content on the owner's row.
	res = a.do(first, http.MethodPatch, "/me/saved-reports/"+itoa(firstRow.Data.ID), `{"name":"Food","query":"tab=spending&period=1y"}`)
	var patched savedReportBody
	if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &patched) != nil ||
		patched.Data.Name != "Food" || patched.Data.Query != "tab=spending&period=1y" {
		t.Fatalf("patch: %d %s", res.Code, res.Body)
	}
	// Another member cannot change or delete it, and it stays as it was.
	if res = a.do(second, http.MethodPatch, "/me/saved-reports/"+itoa(firstRow.Data.ID), `{"name":"Stolen"}`); res.Code != http.StatusNotFound || !strings.Contains(res.Body.String(), "SAVED_REPORT_NOT_FOUND") {
		t.Fatalf("other patch: %d %s", res.Code, res.Body)
	}
	if res = a.do(second, http.MethodDelete, "/me/saved-reports/"+itoa(firstRow.Data.ID), ""); res.Code != http.StatusNotFound || !strings.Contains(res.Body.String(), "SAVED_REPORT_NOT_FOUND") {
		t.Fatalf("other delete: %d %s", res.Code, res.Body)
	}
	if rows := a.list(first); len(rows) != 3 || !strings.Contains(rows[2].Data.Name, "Food") {
		t.Fatalf("after refused changes: %+v", rows)
	}
	// The owner deletes their own row.
	if res = a.do(first, http.MethodDelete, "/me/saved-reports/"+itoa(firstRow.Data.ID), ""); res.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", res.Code, res.Body)
	}
	if rows := a.list(first); len(rows) != 2 {
		t.Fatalf("after delete: %+v", rows)
	}
	// Unusable input is refused.
	for _, body := range []string{
		`{"scope":"shared","name":"Bad","query":"tab=spending"}`,
		`{"scope":"personal","name":"   ","query":"tab=spending"}`,
	} {
		if res = a.do(first, http.MethodPost, "/me/saved-reports", body); res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "INVALID_REQUEST") {
			t.Fatalf("create %s: %d %s", body, res.Code, res.Body)
		}
	}
	if res = a.do(first, http.MethodPatch, "/me/saved-reports/"+itoa(household.Data.ID), `{}`); res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "INVALID_REQUEST") {
		t.Fatalf("empty patch: %d %s", res.Code, res.Body)
	}
	if res = a.do(first, http.MethodPatch, "/me/saved-reports/"+itoa(household.Data.ID), `{"name":"  "}`); res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), "INVALID_REQUEST") {
		t.Fatalf("blank rename: %d %s", res.Code, res.Body)
	}
	if res = a.do(first, http.MethodPatch, "/me/saved-reports/"+itoa(household.Data.ID), `{"query":""}`); res.Code != http.StatusOK {
		t.Fatalf("empty query: %d %s", res.Code, res.Body)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
