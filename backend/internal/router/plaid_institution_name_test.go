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

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

func TestLinkedInstitutions_ShowSyncedName(t *testing.T) {
	db := openTestDB(t)
	gin.SetMode(gin.TestMode)

	const institutionID = "ins_12345"
	const institutionName = "Example Credit Union"
	const itemID = "example-institution-connection"
	const accountID = "example-institution-account"
	for _, tc := range []struct {
		name             string
		nameFromAccounts string
		oldConnection    bool
	}{
		{name: "new connection with name on item", nameFromAccounts: institutionName},
		{name: "new connection gets directory name"},
		{name: "old connection recovers after directory error", oldConnection: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const password = "synthetic-login-password"
			hash, err := auth.HashPassword(password)
			if err != nil {
				t.Fatal(err)
			}
			user := model.User{
				Email: fmt.Sprintf("institution-%d@example.test", time.Now().UnixNano()), PasswordHash: hash,
				LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
			}
			if err := db.Create(&user).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				for _, row := range []any{&model.Session{}, &model.Transaction{}, &model.AccountBalanceObservation{}, &model.Position{}, &model.Account{}, &model.PlaidItem{}} {
					if err := db.Unscoped().Where("user_id = ?", user.ID).Delete(row).Error; err != nil {
						t.Error(err)
					}
				}
				if err := db.Unscoped().Delete(&user).Error; err != nil {
					t.Error(err)
				}
			})

			var directoryCalls atomic.Int32
			var nameAvailable atomic.Bool
			nameAvailable.Store(!tc.oldConnection)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				response := map[string]any{"request_id": "synthetic"}
				account := map[string]any{
					"account_id": accountID, "name": "Example Checking", "type": "depository", "subtype": "checking",
					"balances": map[string]any{"current": 25, "iso_currency_code": "USD"},
				}
				switch r.URL.Path {
				case "/item/public_token/exchange":
					response["item_id"], response["access_token"] = itemID, "synthetic-access"
				case "/accounts/get":
					item := map[string]any{"item_id": itemID, "institution_id": institutionID, "products": []string{"transactions"}}
					if tc.nameFromAccounts != "" {
						item["institution_name"] = tc.nameFromAccounts
					}
					response["accounts"], response["item"] = []any{account}, item
				case "/item/get":
					response["item"] = map[string]any{"item_id": itemID, "products": []string{"transactions"}}
				case "/institutions/get_by_id":
					directoryCalls.Add(1)
					var request struct {
						InstitutionID string `json:"institution_id"`
						AccessToken   string `json:"access_token"`
					}
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.InstitutionID != institutionID || request.AccessToken != "" {
						t.Errorf("unexpected institution directory request: %+v, %v", request, err)
					}
					if !nameAvailable.Load() {
						w.WriteHeader(http.StatusServiceUnavailable)
						response["error_type"], response["error_code"] = "API_ERROR", "INTERNAL_SERVER_ERROR"
					} else {
						response["institution"] = map[string]any{"institution_id": institutionID, "name": institutionName}
					}
				case "/transactions/sync":
					response["accounts"] = []any{account}
					response["added"] = []any{map[string]any{
						"account_id": accountID, "transaction_id": "example-transaction", "name": "Example Purchase",
						"date": "2026-08-01", "amount": 5, "iso_currency_code": "USD",
					}}
					response["modified"], response["removed"] = []any{}, []any{}
					response["next_cursor"], response["has_more"] = "synthetic-cursor", false
					response["transactions_update_status"] = "HISTORICAL_UPDATE_COMPLETE"
				default:
					t.Errorf("unexpected Plaid route: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
				if err := json.NewEncoder(w).Encode(response); err != nil {
					t.Error(err)
				}
			}))
			t.Cleanup(upstream.Close)
			engine := router.New(config.Config{
				SessionSecret: "test-session-secret", PlaidClientID: "test-client",
				PlaidSecret: "test-secret", PlaidEnv: upstream.URL, PlaidTokenKey: make([]byte, 32),
			}, db)
			var session *http.Cookie
			request := func(method, path, body string, want int) *httptest.ResponseRecorder {
				t.Helper()
				req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				if session != nil {
					req.AddCookie(session)
				}
				res := httptest.NewRecorder()
				engine.ServeHTTP(res, req)
				if res.Code != want {
					t.Fatalf("%s %s = %d, want %d: %s", method, path, res.Code, want, res.Body)
				}
				return res
			}
			signin := request(http.MethodPost, "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, user.Email, password), http.StatusOK)
			session = signin.Result().Cookies()[0]
			request(http.MethodPost, "/plaid/link/exchange", `{"public_token":"synthetic-public"}`, http.StatusCreated)

			if tc.oldConnection {
				asset, err := repository.NewAssetRepository(db).EnsureBySymbolKind(t.Context(), "USD", model.AssetKindFiat, "USD")
				if err != nil {
					t.Fatal(err)
				}
				linkedItem, linkedAccount := itemID, accountID
				if err := db.Create(&model.Account{
					UserID: user.ID, Name: "Example Checking", AccountType: "checking", InstitutionSlug: institutionID,
					PlaidItemID: &linkedItem, PlaidAccountID: &linkedAccount, PrimaryQuoteAssetID: asset.ID,
				}).Error; err != nil {
					t.Fatal(err)
				}
			}

			assertListed := func(wantID, wantName string) {
				t.Helper()
				res := request(http.MethodGet, "/plaid/items", "", http.StatusOK)
				var list struct {
					Data []struct {
						ItemID string `json:"plaid_item_id"`
						ID     string `json:"institution_id"`
						Name   string `json:"institution_name"`
					} `json:"data"`
				}
				if err := json.Unmarshal(res.Body.Bytes(), &list); err != nil || len(list.Data) != 1 ||
					list.Data[0].ItemID != itemID || list.Data[0].ID != wantID || list.Data[0].Name != wantName {
					t.Fatalf("Linked Institutions = %s, want ID %q and name %q (%v)", res.Body, wantID, wantName, err)
				}
			}
			sync := func() {
				t.Helper()
				request(http.MethodPost, "/plaid/items/"+itemID+"/sync", "", http.StatusNoContent)
			}

			assertListed("", "")
			sync()
			var wantCalls int32
			if tc.nameFromAccounts == "" {
				wantCalls = 1
			}
			if tc.oldConnection {
				transactions := request(http.MethodGet, "/transactions?search=Example%20Purchase", "", http.StatusOK)
				if !strings.Contains(transactions.Body.String(), `"total":1`) {
					t.Fatalf("directory failure interrupted transaction sync: %s", transactions.Body)
				}
				assertListed(institutionID, "")
				nameAvailable.Store(true)
				sync()
				wantCalls++
			}
			assertListed(institutionID, institutionName)
			sync()
			assertListed(institutionID, institutionName)
			if got := directoryCalls.Load(); got != wantCalls {
				t.Fatalf("directory calls = %d, want %d", got, wantCalls)
			}
		})
	}
}
