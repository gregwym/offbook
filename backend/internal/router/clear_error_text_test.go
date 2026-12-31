package router_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

type errorBody struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

func (s *spendingSession) clearSend(method, path, body string, want int) (*httptest.ResponseRecorder, errorBody) {
	s.t.Helper()
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.AddCookie(s.cookie)
	res := httptest.NewRecorder()
	s.api.ServeHTTP(res, req)
	if res.Code != want {
		s.t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, want, res.Body)
	}
	var out errorBody
	_ = json.Unmarshal(res.Body.Bytes(), &out)
	return res, out
}

func clearErrorSession(t *testing.T, name string) (*spendingSession, int64, int64) {
	t.Helper()
	db := openTestDB(t)
	token := fmt.Sprintf("%s-%d", name, time.Now().UnixNano())
	usd := testutil.LookupUSDAssetID(t, db)
	user := model.User{Email: token + "@example.test", LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal, PrimaryCurrencyAssetID: usd}
	s := newSpendingSession(t, db, &user)
	t.Cleanup(func() {
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Budget{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Account{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Session{})
		db.Unscoped().Delete(&model.User{}, user.ID)
	})
	account := &model.Account{UserID: user.ID, Name: "Synthetic " + token, InstitutionSlug: "synthetic", AccountType: "checking", PrimaryQuoteAssetID: usd, IsActive: true}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	return s, user.ID, account.ID
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(previous) })
	return &buf
}

// Saving an account that violates a database constraint must show the one
// fixed sentence and log the constraint name without the owner's value.
func TestAccountSaveConstraintFailure_HidesDatabaseDetailsFromResponse(t *testing.T) {
	s, _, accountID := clearErrorSession(t, "clear-save")
	private := "PRIVATE-SAVE-9184"
	constraint := fmt.Sprintf("accounts_clear_save_%d", time.Now().UnixNano())
	if err := s.db.Exec(fmt.Sprintf("ALTER TABLE accounts ADD CONSTRAINT %s CHECK (name <> '%s')", constraint, private)).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.db.Exec("ALTER TABLE accounts DROP CONSTRAINT IF EXISTS " + constraint) })
	logs := captureLog(t)

	res, body := s.clearSend(http.MethodPatch, fmt.Sprintf("/accounts/%d", accountID), fmt.Sprintf(`{"name":%q}`, private), http.StatusInternalServerError)
	for _, secret := range []string{"SQLSTATE", constraint, private, "pgconn", "accounts"} {
		if strings.Contains(res.Body.String(), secret) {
			t.Errorf("response leaked %q: %s", secret, res.Body)
		}
	}
	if body.Code != "INTERNAL" || !strings.Contains(body.Error, "did not finish") || !strings.Contains(body.Error, "try again") {
		t.Errorf("response = %+v, want the fixed internal message", body)
	}
	logged := logs.String()
	if !strings.Contains(logged, constraint) {
		t.Errorf("log does not name the failed constraint %q: %q", constraint, logged)
	}
	if strings.Contains(logged, private) {
		t.Errorf("log contains the refused value: %q", logged)
	}
}

// Deleting an account that violates a database constraint follows the same rule.
func TestAccountDeleteConstraintFailure_HidesDatabaseDetailsFromResponse(t *testing.T) {
	s, ownerID, _ := clearErrorSession(t, "clear-delete")
	private := "PRIVATE-DELETE-9184"
	constraint := fmt.Sprintf("accounts_clear_delete_%d", time.Now().UnixNano())
	usd := testutil.LookupUSDAssetID(t, s.db)
	account := &model.Account{UserID: ownerID, Name: private, InstitutionSlug: "synthetic", AccountType: "checking", PrimaryQuoteAssetID: usd, IsActive: true}
	if err := s.db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Exec(fmt.Sprintf("ALTER TABLE accounts ADD CONSTRAINT %s CHECK (deleted_at IS NULL OR name <> '%s')", constraint, private)).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.db.Exec("ALTER TABLE accounts DROP CONSTRAINT IF EXISTS " + constraint) })
	logs := captureLog(t)

	res, body := s.clearSend(http.MethodDelete, fmt.Sprintf("/accounts/%d", account.ID), "", http.StatusInternalServerError)
	for _, secret := range []string{"SQLSTATE", constraint, private, "pgconn", "accounts"} {
		if strings.Contains(res.Body.String(), secret) {
			t.Errorf("response leaked %q: %s", secret, res.Body)
		}
	}
	if body.Code != "INTERNAL" || !strings.Contains(body.Error, "did not finish") || !strings.Contains(body.Error, "try again") {
		t.Errorf("response = %+v, want the fixed internal message", body)
	}
	logged := logs.String()
	if !strings.Contains(logged, constraint) {
		t.Errorf("log does not name the failed constraint %q: %q", constraint, logged)
	}
	if strings.Contains(logged, private) {
		t.Errorf("log contains the refused value: %q", logged)
	}
}

// Existing 400, 404 and 409 business messages stay as they were.
func TestBusinessErrorsKeepTheirMessages(t *testing.T) {
	s, _, accountID := clearErrorSession(t, "clear-business")
	_, notFound := s.clearSend(http.MethodGet, "/accounts/999999999", "", http.StatusNotFound)
	if notFound.Code != "ACCOUNT_NOT_FOUND" || notFound.Error != "account not found" {
		t.Errorf("404 = %+v", notFound)
	}
	_, invalid := s.clearSend(http.MethodPatch, fmt.Sprintf("/accounts/%d", accountID), `{"name":""}`, http.StatusBadRequest)
	if invalid.Code != "INVALID_ACCOUNT" || invalid.Error != "name must not be empty" {
		t.Errorf("400 = %+v", invalid)
	}
	var categoryID int64
	if err := s.db.Raw("SELECT id FROM categories WHERE slug = 'groceries' AND deleted_at IS NULL LIMIT 1").Scan(&categoryID).Error; err != nil || categoryID == 0 {
		t.Fatalf("category: %d, %v", categoryID, err)
	}
	budget := fmt.Sprintf(`{"category_id":%d,"period":"monthly","amount":"10"}`, categoryID)
	s.clearSend(http.MethodPost, "/budgets", budget, http.StatusCreated)
	_, conflict := s.clearSend(http.MethodPost, "/budgets", budget, http.StatusConflict)
	if conflict.Code != "DUPLICATE_ACTIVE_BUDGET" || conflict.Error != "an active budget already exists for this category and period" {
		t.Errorf("409 = %+v", conflict)
	}
}
