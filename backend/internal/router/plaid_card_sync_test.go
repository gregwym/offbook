package router_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/notify"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

func TestCardSyncFromSettingsAndSchedule(t *testing.T) {
	var sqlLogs bytes.Buffer
	g := func() *gorm.DB {
		oldLogger := gormlogger.Default
		defer func() { gormlogger.Default = oldLogger }()
		gormlogger.Default = gormlogger.New(log.New(&sqlLogs, "", 0), gormlogger.Config{LogLevel: gormlogger.Error})
		return openTestDB(t)
	}()
	const private = "PRIVATE_CARD_FIXTURE"
	var logs bytes.Buffer
	oldGinWriter, oldLogWriter := gin.DefaultWriter, log.Writer()
	gin.SetMode(gin.TestMode)
	gin.DefaultWriter = &logs
	log.SetOutput(&logs)
	t.Cleanup(func() {
		gin.DefaultWriter = oldGinWriter
		log.SetOutput(oldLogWriter)
	})
	const password = "synthetic-login-password"
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	user := model.User{
		Email: fmt.Sprintf("card-sync-%d@example.test", time.Now().UnixNano()), PasswordHash: hash,
		LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal,
	}
	if err := g.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, row := range []any{
			&model.Session{}, &model.PlaidSyncError{}, &model.Transaction{},
			&model.AccountBalanceObservation{}, &model.Position{}, &model.Account{}, &model.PlaidItem{},
		} {
			if err := g.Unscoped().Where("user_id = ?", user.ID).Delete(row).Error; err != nil {
				t.Error(err)
			}
		}
		if err := g.Unscoped().Delete(&user).Error; err != nil {
			t.Error(err)
		}
	})

	for _, tc := range []struct {
		name, product, status, cursor, row, wantStatus string
		wantLog                                        []string
		wantCalls, wantRows, wantHTTP                  int
		scheduled                                      bool
	}{
		{
			name: "transactions skipped after discovering card", product: "investments", wantStatus: "ok",
			wantLog: []string{"source=manual", "credit_accounts=1", "transactions=skipped", "credit_present=no", "holdings_attempted=true holdings_error=none"}, wantHTTP: 204,
		},
		{
			name: "Plaid not ready", product: "transactions", status: "NOT_READY", wantStatus: "ok",
			wantLog: []string{"provider_status=not_ready", "had_cursor=false has_cursor=false", "received=0", "holdings_attempted=false holdings_error=none"}, wantCalls: 1, wantHTTP: 204,
		},
		{
			name: "Plaid ready without rows", product: "transactions", status: "INITIAL_UPDATE_COMPLETE",
			cursor: private + "_cursor", wantStatus: "ok", wantCalls: 1, scheduled: true,
			wantLog: []string{"source=scheduled", "provider_status=initial_update_complete", "had_cursor=false has_cursor=true", "received=0"},
		},
		{
			name: "card row does not map to a local account", product: "transactions", status: "HISTORICAL_UPDATE_COMPLETE",
			cursor: private + "_cursor", row: "unmapped", wantStatus: "ok_with_errors", wantCalls: 1, wantHTTP: 204,
			wantLog: []string{"credit_accounts=1", "received=1 credit_received=1 credit_imported=0", "credit_present=no unresolved=1 mapping_failed=1"},
		},
		{
			name: "card amount cannot be rounded on retry", product: "transactions", status: "HISTORICAL_UPDATE_COMPLETE",
			cursor: private + "_cursor", row: "excess_scale", wantStatus: "ok_with_errors", wantCalls: 1, wantHTTP: 204, wantRows: 1,
			wantLog: []string{"received=2 credit_received=2 credit_imported=1", "credit_present=yes unresolved=1", "storage_failed=1"},
		},
		{
			name: "card row fails to write", product: "transactions", status: "HISTORICAL_UPDATE_COMPLETE",
			cursor: private + "_cursor", row: "overflow", wantStatus: "ok_with_errors", wantCalls: 1, wantHTTP: 204,
			wantLog: []string{"received=1 credit_received=1 credit_imported=0", "credit_present=no unresolved=1", "storage_failed=1"},
		},
		{
			name: "manual pending to posted conflict", product: "transactions", status: "HISTORICAL_UPDATE_COMPLETE",
			cursor: private + "_cursor", row: "posted_conflict", wantStatus: "ok_with_errors", wantCalls: 2, wantRows: 2, wantHTTP: 204,
			wantLog: []string{"source=manual", "credit_received=1 credit_imported=0", "credit_present=yes unresolved=1", "storage_failed=1"},
		},
		{
			name: "scheduled pending to posted conflict", product: "transactions", status: "HISTORICAL_UPDATE_COMPLETE",
			cursor: private + "_cursor", row: "posted_conflict", wantStatus: "ok_with_errors", wantCalls: 2, wantRows: 2, scheduled: true,
			wantLog: []string{"source=scheduled", "credit_received=1 credit_imported=0", "credit_present=yes unresolved=1", "storage_failed=1"},
		},
		{
			name: "row imported", product: "transactions", status: "HISTORICAL_UPDATE_COMPLETE",
			cursor: private + "_cursor", row: "valid", wantStatus: "ok", wantCalls: 1, wantRows: 1, wantHTTP: 204,
			wantLog: []string{"provider_status=historical_update_complete", "credit_received=1 credit_imported=1", "credit_present=yes unresolved=0"},
		},
		{
			name: "successful retry links the original", product: "transactions", status: "HISTORICAL_UPDATE_COMPLETE",
			cursor: private + "_cursor", row: "source_retry", wantStatus: "ok_with_errors", wantCalls: 1, wantHTTP: 204,
		},
		{
			name: "replaced pending removal keeps its original", product: "transactions", status: "HISTORICAL_UPDATE_COMPLETE",
			cursor: private + "_cursor", row: "source_pending", wantStatus: "ok", wantCalls: 2, wantRows: 1, wantHTTP: 204,
		},
		{
			name: "scheduled Plaid failure", product: "transactions", status: private + "_upstream_error",
			row: "provider_error", wantStatus: "error", wantCalls: 1, scheduled: true,
			wantLog: []string{"source=scheduled", "transactions=provider_failed", "transactions_error=provider_error"},
		},
		{
			name: "unrecognized provider status", product: "transactions", status: private + "_unrecognized_status",
			wantStatus: "ok", wantCalls: 1, wantHTTP: 204, wantLog: []string{"provider_status=unknown"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			itemID := private + "_item"
			accountID := private + "_account"
			postedID := private + "_transaction"
			pendingID := private + "_pending_transaction"
			var calls atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				item := map[string]any{"item_id": itemID, "products": []string{tc.product}}
				card := map[string]any{
					"account_id": accountID, "name": private + "_card_name", "mask": "4321",
					"type": "credit", "subtype": "credit card",
					"balances": map[string]any{"current": 0, "iso_currency_code": "USD"},
				}
				out := map[string]any{"request_id": private + "_request"}
				switch r.URL.Path {
				case "/item/public_token/exchange":
					out["item_id"], out["access_token"] = itemID, private+"_access"
				case "/accounts/get":
					out["accounts"], out["item"] = []any{card}, item
				case "/item/get":
					out["item"] = item
				case "/investments/holdings/get":
					out["accounts"], out["item"] = []any{card}, item
					out["holdings"], out["securities"] = []any{}, []any{}
				case "/transactions/sync":
					call := calls.Add(1)
					if tc.row == "provider_error" {
						w.WriteHeader(http.StatusBadRequest)
						out["error_type"], out["error_code"], out["error_message"] = "ITEM_ERROR", tc.status, private+"_raw_body"
					} else {
						reportedAccount := accountID
						if tc.row == "unmapped" {
							reportedAccount = private + "_missing_account"
						}
						added, removed := []any{}, []any{}
						if tc.row != "" {
							card["account_id"] = reportedAccount
							out["accounts"] = []any{card}
							amount := 2918.37
							if tc.row == "overflow" {
								amount = 2918372918372.91
							}
							row := map[string]any{
								"account_id": reportedAccount, "transaction_id": postedID,
								"name": private + "_description", "merchant_name": private + "_merchant",
								"date": "2026-08-01", "amount": amount, "iso_currency_code": "USD",
							}
							added = append(added, row)
							if tc.row == "excess_scale" {
								bad := maps.Clone(row)
								bad["transaction_id"], bad["amount"] = postedID+"-too-small", json.Number("0.0000000000000000001")
								added = append(added, bad)
							}
							if tc.row == "posted_conflict" {
								if call == 1 {
									pending := maps.Clone(row)
									pending["transaction_id"], pending["pending"] = pendingID, true
									added = append(added, pending)
								} else {
									row["pending_transaction_id"] = pendingID
								}
							}
							if tc.row == "source_pending" {
								switch call {
								case 1:
									row["transaction_id"], row["pending"] = pendingID, true
								case 2:
									row["pending_transaction_id"] = pendingID
									removed = []any{map[string]any{"account_id": accountID, "transaction_id": pendingID}}
								default:
									added = []any{}
									removed = []any{map[string]any{"account_id": accountID, "transaction_id": postedID}}
								}
							}
						}
						out["added"], out["modified"], out["removed"] = added, []any{}, removed
						out["next_cursor"], out["has_more"], out["transactions_update_status"] = tc.cursor, false, tc.status
					}
				default:
					t.Errorf("unexpected provider route: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
				if err := json.NewEncoder(w).Encode(out); err != nil {
					t.Error(err)
				}
			}))
			defer upstream.Close()

			cfg := config.Config{
				SessionSecret: "test-session-secret", PlaidClientID: private + "_client",
				PlaidSecret: private + "_secret", PlaidEnv: upstream.URL, PlaidTokenKey: make([]byte, 32),
			}
			engine := router.New(cfg, g)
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
			signin := request(http.MethodPost, "/auth/signin", fmt.Sprintf(`{"email":%q,"password":%q}`, user.Email, password), 200)
			session = signin.Result().Cookies()[0]
			request(http.MethodPost, "/plaid/link/exchange", fmt.Sprintf(`{"public_token":%q}`, private+"_public"), 201)
			defer func() {
				for _, row := range []any{
					&model.PlaidSyncError{}, &model.Transaction{}, &model.AccountBalanceObservation{},
					&model.Position{}, &model.Account{}, &model.PlaidItem{},
				} {
					if err := g.Unscoped().Where("user_id = ?", user.ID).Delete(row).Error; err != nil {
						t.Error(err)
					}
				}
			}()

			if tc.row == "posted_conflict" || tc.row == "source_pending" {
				request(http.MethodPost, "/plaid/items/"+itemID+"/sync", "", 204)
			}
			if tc.row == "source_retry" {
				if err := g.Exec(`ALTER TABLE transactions ADD CONSTRAINT card_source_retry_fixture
					CHECK (plaid_transaction_id <> 'PRIVATE_CARD_FIXTURE_transaction') NOT VALID`).Error; err != nil {
					t.Fatal(err)
				}
				defer g.Exec("ALTER TABLE transactions DROP CONSTRAINT IF EXISTS card_source_retry_fixture")
			}
			logs.Reset()
			if tc.scheduled {
				client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: cfg.PlaidClientID, Secret: cfg.PlaidSecret, Env: cfg.PlaidEnv})
				if err != nil {
					t.Fatal(err)
				}
				box, err := crypto.NewSecretBox(cfg.PlaidTokenKey)
				if err != nil {
					t.Fatal(err)
				}
				items, accounts := repository.NewPlaidItemRepository(g), repository.NewAccountRepository(g)
				assets, positions := repository.NewAssetRepository(g), repository.NewPositionRepository(g)
				pii := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, accounts, assets, positions))
				svc := plaidsvc.NewService(client, box, items, accounts, repository.NewTransactionRepository(g),
					repository.NewPlaidSyncErrorRepository(g), assets, positions, pii, nil, g).WithNotifier(notify.Build(cfg, log.Printf))
				plaidsvc.NewSyncScheduler(svc, items, accounts).WithPause(0).RunOnce(t.Context())
			} else {
				request(http.MethodPost, "/plaid/items/"+itemID+"/sync?q="+private+"_query", "", tc.wantHTTP)
			}
			syncLogs := logs.String()

			itemList := request(http.MethodGet, "/plaid/items", "", 200)
			if !strings.Contains(itemList.Body.String(), `"last_sync_status":"`+tc.wantStatus+`"`) {
				t.Fatalf("Linked Institutions status did not show %s: %s", tc.wantStatus, itemList.Body)
			}
			if tc.row == "posted_conflict" {
				failures := request(http.MethodGet, "/plaid/items/"+itemID+"/errors", "", 200)
				if !strings.Contains(failures.Body.String(), `"error_message":"posted Plaid transaction already exists"`) {
					t.Fatal("Linked Institutions did not return the fixed conflict message")
				}
			}
			rows := request(http.MethodGet, "/transactions?search="+private+"_description", "", 200)
			if !strings.Contains(rows.Body.String(), fmt.Sprintf(`"total":%d`, tc.wantRows)) || calls.Load() != int32(tc.wantCalls) {
				t.Fatalf("transactions API=%s, provider calls=%d", rows.Body, calls.Load())
			}
			if tc.wantRows > 0 {
				filtered := request(http.MethodGet, "/transactions?search="+private+"_description&from=2026-09-01", "", 200)
				if !strings.Contains(filtered.Body.String(), `"total":0`) {
					t.Fatalf("date filter failed: %s", filtered.Body)
				}
			}
			t.Logf("Linked Institutions status=%s, personal Plaid rows=%d, provider calls=%d", tc.wantStatus, tc.wantRows, calls.Load())
			for _, part := range tc.wantLog {
				if !strings.Contains(syncLogs, part) {
					t.Errorf("missing safe sync outcome %q", part)
				}
			}
			for _, secret := range []string{private, "2918.37", "2918372918372", "4321"} {
				if strings.Contains(syncLogs, secret) {
					t.Errorf("sync logs contain synthetic private data (%q)", secret)
				}
			}
			if tc.row == "excess_scale" {
				var failure model.PlaidSyncError
				if err := g.Where("user_id = ? AND resolved_at IS NULL", user.ID).Take(&failure).Error; err != nil {
					t.Fatal(err)
				}
				request(http.MethodPost, fmt.Sprintf("/plaid/errors/%d/retry", failure.ID), "", 422)
				var count int64
				if err := g.Model(&model.Transaction{}).Where("user_id = ? AND plaid_transaction_id = ?", user.ID, postedID+"-too-small").Count(&count).Error; err != nil || count != 0 {
					t.Fatal("an invalid amount reached the ledger on retry", err)
				}
			}
			if tc.row == "unmapped" {
				sqlLogs.Reset()
				cancelRetryWhilePlaidLedgerIsLocked(t, g, engine, session, user.ID)
				if strings.Contains(sqlLogs.String(), "plaid-ledger:") {
					t.Error("canceled retry logged the private lock query")
				}
			}
			if tc.row != "source_retry" && tc.row != "source_pending" {
				return
			}
			var account model.Account
			if err := g.Where("user_id = ? AND plaid_account_id = ?", user.ID, accountID).Take(&account).Error; err != nil {
				t.Fatal(err)
			}
			sourcePath := fmt.Sprintf("/accounts/%d/plaid-sources", account.ID)
			listSources := func(filter string) []plaidsource.Row {
				t.Helper()
				var list struct{ Data []plaidsource.Row }
				if err := json.Unmarshal(request(http.MethodGet, sourcePath+filter, "", 200).Body.Bytes(), &list); err != nil {
					t.Fatal(err)
				}
				return list.Data
			}
			if tc.row == "source_retry" {
				before := listSources("?unbooked=true")
				if len(before) != 1 || before[0].Outcome != "failed" || before[0].TransactionID != nil {
					t.Fatalf("missing the failed original: %+v", before)
				}
				var failure model.PlaidSyncError
				if err := g.Where("user_id = ? AND resolved_at IS NULL", user.ID).Take(&failure).Error; err != nil {
					t.Fatal(err)
				}
				if err := g.Exec("ALTER TABLE transactions DROP CONSTRAINT card_source_retry_fixture").Error; err != nil {
					t.Fatal(err)
				}
				retryPath := fmt.Sprintf("/plaid/errors/%d/retry", failure.ID)
				if err := g.Exec(`ALTER TABLE plaid_source_rows ADD CONSTRAINT card_source_link_fixture
					CHECK (provider_id <> 'PRIVATE_CARD_FIXTURE_transaction' OR reason <> 'retried') NOT VALID`).Error; err != nil {
					t.Fatal(err)
				}
				defer g.Exec("ALTER TABLE plaid_source_rows DROP CONSTRAINT IF EXISTS card_source_link_fixture")
				request(http.MethodPost, retryPath, "", 502)
				if rows := request(http.MethodGet, "/transactions?search="+private+"_description", "", 200); !strings.Contains(rows.Body.String(), `"total":0`) {
					t.Fatal("the ledger write survived a failed archive link")
				}
				if err := g.Exec("ALTER TABLE plaid_source_rows DROP CONSTRAINT card_source_link_fixture").Error; err != nil {
					t.Fatal(err)
				}
				request(http.MethodPost, retryPath, "", 204)
				var entry model.Transaction
				if err := g.Where("user_id = ? AND plaid_transaction_id = ?", user.ID, postedID).Take(&entry).Error; err != nil {
					t.Fatal(err)
				}
				after := listSources(fmt.Sprintf("?transaction_id=%d", entry.ID))
				if len(after) != 1 || after[0].Outcome != "booked" || before[0].ID != after[0].ID ||
					!before[0].LastSeenAt.Equal(after[0].LastSeenAt) || len(listSources("?unbooked=true")) != 0 || calls.Load() != 1 {
					t.Fatalf("retry did not link the same original without a new Plaid request: %+v", after)
				}
				return
			}
			var entry model.Transaction
			if err := g.Where("user_id = ? AND plaid_transaction_id = ?", user.ID, postedID).Take(&entry).Error; err != nil {
				t.Fatal(err)
			}
			filter := fmt.Sprintf("?transaction_id=%d", entry.ID)
			assertPendingRemoval := func(want int) {
				t.Helper()
				linked := listSources(filter)
				found := false
				for _, row := range linked {
					found = found || (row.Event == "removed" && row.ProviderID == pendingID && row.Outcome == "removed")
				}
				if len(linked) != want || !found || len(listSources("")) != want {
					t.Fatalf("missing the pending removal from the account or posted entry: %+v", linked)
				}
			}
			assertPendingRemoval(3)
			request(http.MethodPost, "/plaid/items/"+itemID+"/sync", "", 204)
			assertPendingRemoval(4)
		})
	}
}

func cancelRetryWhilePlaidLedgerIsLocked(t *testing.T, g *gorm.DB, handler http.Handler, session *http.Cookie, userID int64) {
	t.Helper()
	var failure model.PlaidSyncError
	if err := g.Where("user_id = ? AND resolved_at IS NULL", userID).First(&failure).Error; err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	holder := g.WithContext(t.Context()).Begin()
	defer holder.Rollback()
	var pid int
	if err := holder.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
		t.Fatal(err)
	}
	if err := holder.Exec(`SELECT pg_advisory_xact_lock(hashtextextended(format('plaid-ledger:%s', ?::bigint), 0))`, userID).Error; err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/api/v1/plaid/errors/%d/retry", failure.ID)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, path, nil)
	req.AddCookie(session)
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		defer close(done)
		handler.ServeHTTP(response, req)
	}()
	defer func() { cancel(); <-done }()
	for {
		var waiting bool
		err := g.WithContext(ctx).Raw(`SELECT EXISTS (
			SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted AND ? = ANY(pg_blocking_pids(pid))
		)`, pid).Scan(&waiting).Error
		if err != nil {
			t.Fatalf("retry did not wait for the Plaid ledger lock: %v", err)
		}
		if waiting {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if response.Code != http.StatusBadGateway {
		t.Errorf("canceled retry status = %d, want %d", response.Code, http.StatusBadGateway)
	}
	var unresolved int64
	err := g.Model(&model.PlaidSyncError{}).Where("id = ? AND resolved_at IS NULL", failure.ID).Count(&unresolved).Error
	if err != nil || unresolved != 1 {
		t.Fatalf("canceled retry left %d unresolved failures, err=%v", unresolved, err)
	}
}
