package plaid_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

// flippableSyncServer alternates between success and failure on /transactions/sync:
//
//	call 1 → 500 (forces sync into the error path)
//	call 2 → 200 with one txn, has_more=false (success path)
//
// The forced failure uses a generic ITEM_ERROR code (not one of the #364
// reauth codes) so this fixture stays a test of the *generic* error
// lifecycle; TestPlaidSync_ReauthRequiredOnItemLoginRequired below covers
// the reauth_required branch specifically. All other paths 500 with an
// error in the body so we can verify the safeSyncErrorMessage redaction
// path handles raw error strings (no PlaidError extraction available since
// httptest doesn't echo their canonical shape).
func flippableSyncServer(t *testing.T, plaidAcctID string) (*httptest.Server, *int32) {
	t.Helper()
	return flippableSyncServerWithCode(t, plaidAcctID, "INTERNAL_SERVER_ERROR")
}

func flippableSyncServerWithCode(t *testing.T, plaidAcctID, errorCode string) (*httptest.Server, *int32) {
	t.Helper()
	var calls int32
	mux := http.NewServeMux()
	mux.HandleFunc("/transactions/sync", func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&calls, 1)
		if n == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			// Body shaped like a Plaid error so safeSyncErrorMessage can
			// pluck error_code + display_message via the PlaidError path.
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error_type":      "ITEM_ERROR",
				"error_code":      errorCode,
				"error_message":   "the login details of this item have changed",
				"display_message": "Please reconnect your account.",
				"request_id":      "req-secret-123",
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"added": []map[string]any{
				{
					"transaction_id":    "ptx-status-ok-1",
					"account_id":        plaidAcctID,
					"amount":            7.50,
					"iso_currency_code": "USD",
					"name":              "Stable after error",
					"date":              "2026-05-12",
					"pending":           false,
				},
			},
			"modified":    []any{},
			"removed":     []any{},
			"next_cursor": "cursor-recovered",
			"has_more":    false,
			"request_id":  "req-ok",
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected Plaid call: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", 500)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &calls
}

// TestPlaidSync_StatusFlipsOnErrorThenClearsOnSuccess proves the #65
// lifecycle wiring end-to-end:
//   - a sync that errors leaves last_sync_status='error' with a populated
//     last_sync_error and DOES NOT advance cursor / last_synced_at
//   - a subsequent successful sync flips status to 'ok', clears the error,
//     and advances last_synced_at
func TestPlaidSync_StatusFlipsOnErrorThenClearsOnSuccess(t *testing.T) {
	g := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, g)
	const plaidAcctID = "pacct-status-1"

	acct := &model.Account{
		UserID: userID, Name: "Status Acct", InstitutionSlug: "ins_test",
		AccountType: "checking", Currency: "USD",
		PlaidAccountID: ptr(plaidAcctID), IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})

	srv, calls := flippableSyncServer(t, plaidAcctID)
	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	itemRepo := repository.NewPlaidItemRepository(g)
	acctRepo := repository.NewAccountRepository(g)
	txRepo := repository.NewTransactionRepository(g)
	piiSvc := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, acctRepo, repository.NewAssetRepository(g), repository.NewPositionRepository(g)))

	enc, _ := box.Encrypt([]byte("access-sandbox-fake"))
	item := &model.PlaidItem{
		UserID: userID, PlaidItemID: "item-status", AccessTokenEnc: enc,
		Status: "active", LastSyncStatus: "never",
	}
	if err := itemRepo.Create(context.Background(), item); err != nil {
		t.Fatalf("seed item: %v", err)
	}

	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, nil, g)

	// Phase 1: forced error.
	if _, err := svc.SyncTransactions(context.Background(), userID, "item-status"); err == nil {
		t.Fatal("sync #1: expected error from upstream 500")
	}
	if got := atomic.LoadInt32(calls); got != 1 {
		t.Fatalf("calls after sync #1 = %d, want 1", got)
	}

	var afterErr model.PlaidItem
	if err := g.First(&afterErr, item.ID).Error; err != nil {
		t.Fatalf("reload after error: %v", err)
	}
	if afterErr.LastSyncStatus != "error" {
		t.Errorf("last_sync_status = %q, want error", afterErr.LastSyncStatus)
	}
	if afterErr.LastSyncError == nil || *afterErr.LastSyncError == "" {
		t.Fatalf("last_sync_error empty after failed sync")
	}
	// Redaction: request_id must not leak into the user-facing message.
	if got := *afterErr.LastSyncError; containsSubstring(got, "req-secret-123") {
		t.Errorf("last_sync_error leaked request_id: %q", got)
	}
	if afterErr.LastSyncedAt != nil {
		t.Errorf("last_synced_at advanced on failure: %v", afterErr.LastSyncedAt)
	}
	if afterErr.Cursor != nil {
		t.Errorf("cursor advanced on failure: %v", afterErr.Cursor)
	}

	// Phase 2: success on retry.
	r, err := svc.SyncTransactions(context.Background(), userID, "item-status")
	if err != nil {
		t.Fatalf("sync #2: %v", err)
	}
	if r.Inserted != 1 {
		t.Errorf("sync #2: inserted=%d, want 1", r.Inserted)
	}

	var afterOK model.PlaidItem
	if err := g.First(&afterOK, item.ID).Error; err != nil {
		t.Fatalf("reload after success: %v", err)
	}
	if afterOK.LastSyncStatus != "ok" {
		t.Errorf("last_sync_status = %q, want ok", afterOK.LastSyncStatus)
	}
	if afterOK.LastSyncError != nil {
		t.Errorf("last_sync_error not cleared on success: %v", *afterOK.LastSyncError)
	}
	if afterOK.LastSyncedAt == nil {
		t.Errorf("last_synced_at not set on success")
	}
	if afterOK.Cursor == nil || *afterOK.Cursor != "cursor-recovered" {
		t.Errorf("cursor = %v, want cursor-recovered", afterOK.Cursor)
	}
}

// recordingNotifier is a test double satisfying plaidsvc.Notifier, recording
// every call for assertion.
type recordingNotifier struct {
	mu    sync.Mutex
	calls []recordedNotification
}

type recordedNotification struct {
	subject string
	detail  string
}

func (n *recordingNotifier) Notify(_ context.Context, subject, detail string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.calls = append(n.calls, recordedNotification{subject: subject, detail: detail})
}

func (n *recordingNotifier) snapshot() []recordedNotification {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]recordedNotification, len(n.calls))
	copy(out, n.calls)
	return out
}

// TestPlaidSync_NotifiesOnErrorStatus proves the #360 wiring: when
// SyncTransactions ends in the error path (and UpdateSyncStatus flips the
// item to "error"), a WithNotifier-installed Notifier receives exactly one
// Notify call whose subject contains the plaid item ID.
func TestPlaidSync_NotifiesOnErrorStatus(t *testing.T) {
	g := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, g)
	const plaidAcctID = "pacct-notify-1"
	const plaidItemID = "item-notify"

	acct := &model.Account{
		UserID: userID, Name: "Notify Acct", InstitutionSlug: "ins_test",
		AccountType: "checking", Currency: "USD",
		PlaidAccountID: ptr(plaidAcctID), IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})

	srv, _ := flippableSyncServer(t, plaidAcctID)
	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	itemRepo := repository.NewPlaidItemRepository(g)
	acctRepo := repository.NewAccountRepository(g)
	txRepo := repository.NewTransactionRepository(g)
	piiSvc := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, acctRepo, repository.NewAssetRepository(g), repository.NewPositionRepository(g)))

	enc, _ := box.Encrypt([]byte("access-sandbox-fake"))
	item := &model.PlaidItem{
		UserID: userID, PlaidItemID: plaidItemID, AccessTokenEnc: enc,
		Status: "active", LastSyncStatus: "never",
	}
	if err := itemRepo.Create(context.Background(), item); err != nil {
		t.Fatalf("seed item: %v", err)
	}

	fake := &recordingNotifier{}
	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, nil, g).
		WithNotifier(fake)

	// First sync call hits the forced 500 → error path → notifier fires.
	if _, err := svc.SyncTransactions(context.Background(), userID, plaidItemID); err == nil {
		t.Fatal("sync #1: expected error from upstream 500")
	}

	calls := fake.snapshot()
	if len(calls) != 1 {
		t.Fatalf("notifier calls = %d, want 1 (calls: %+v)", len(calls), calls)
	}
	if !containsSubstring(calls[0].subject, plaidItemID) {
		t.Errorf("notify subject = %q, want it to contain plaid item id %q", calls[0].subject, plaidItemID)
	}
	if calls[0].detail == "" {
		t.Error("notify detail is empty")
	}

	// Second sync call succeeds → no additional notification.
	if _, err := svc.SyncTransactions(context.Background(), userID, plaidItemID); err != nil {
		t.Fatalf("sync #2: %v", err)
	}
	if got := len(fake.snapshot()); got != 1 {
		t.Errorf("notifier calls after successful retry = %d, want still 1", got)
	}
}

// repeatedFailureSyncServer always returns an ITEM_ERROR 500 on
// /transactions/sync, until toggled to succeed via the returned setter. Used
// to prove the notifier fires once on entering "error" and stays silent
// across retries that land on the same status (#365), then fires again on
// error -> ok -> error (a genuinely new transition).
func repeatedFailureSyncServer(t *testing.T, plaidAcctID string) (srv *httptest.Server, succeed *atomic.Bool) {
	t.Helper()
	succeed = &atomic.Bool{}
	mux := http.NewServeMux()
	mux.HandleFunc("/transactions/sync", func(w http.ResponseWriter, r *http.Request) {
		if succeed.Load() {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"added":       []any{},
				"modified":    []any{},
				"removed":     []any{},
				"next_cursor": "cursor-ok",
				"has_more":    false,
				"request_id":  "req-ok",
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error_type":    "ITEM_ERROR",
			"error_code":    "INTERNAL_SERVER_ERROR",
			"error_message": "temporary upstream failure",
			"request_id":    "req-secret",
		})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected Plaid call: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", 500)
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	_ = plaidAcctID // kept for symmetry with the other server helpers
	return srv, succeed
}

// TestPlaidSync_NotifiesOnceAcrossRepeatedErrorRetries proves the #365
// requirement that a notifier fires once per *transition*, not once per
// retry: a scheduler that keeps retrying a still-broken item every day must
// not re-page for every failed attempt, only when the status actually
// changes (a fresh entry into "error", or a later re-entry after recovering).
func TestPlaidSync_NotifiesOnceAcrossRepeatedErrorRetries(t *testing.T) {
	g := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, g)
	const plaidAcctID = "pacct-notify-repeat-1"
	const plaidItemID = "item-notify-repeat"

	acct := &model.Account{
		UserID: userID, Name: "Notify Repeat Acct", InstitutionSlug: "ins_test",
		AccountType: "checking", Currency: "USD",
		PlaidAccountID: ptr(plaidAcctID), IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})

	srv, succeed := repeatedFailureSyncServer(t, plaidAcctID)
	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	itemRepo := repository.NewPlaidItemRepository(g)
	acctRepo := repository.NewAccountRepository(g)
	txRepo := repository.NewTransactionRepository(g)
	piiSvc := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, acctRepo, repository.NewAssetRepository(g), repository.NewPositionRepository(g)))

	enc, _ := box.Encrypt([]byte("access-sandbox-fake"))
	item := &model.PlaidItem{
		UserID: userID, PlaidItemID: plaidItemID, AccessTokenEnc: enc,
		Status: "active", LastSyncStatus: "never",
	}
	if err := itemRepo.Create(context.Background(), item); err != nil {
		t.Fatalf("seed item: %v", err)
	}

	fake := &recordingNotifier{}
	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, nil, g).
		WithNotifier(fake)

	// Attempts 1-3 all fail (never -> error, then error -> error twice more).
	// Only the first should notify.
	for i := 0; i < 3; i++ {
		if _, err := svc.SyncTransactions(context.Background(), userID, plaidItemID); err == nil {
			t.Fatalf("attempt %d: expected error from upstream 500", i+1)
		}
	}
	if got := len(fake.snapshot()); got != 1 {
		t.Fatalf("notifier calls after 3 consecutive failures = %d, want 1", got)
	}

	// Recover (error -> ok): no notification for a recovery.
	succeed.Store(true)
	if _, err := svc.SyncTransactions(context.Background(), userID, plaidItemID); err != nil {
		t.Fatalf("recovery sync: %v", err)
	}
	if got := len(fake.snapshot()); got != 1 {
		t.Fatalf("notifier calls after recovery = %d, want still 1", got)
	}

	// Fail again (ok -> error): a genuinely new transition, must notify again.
	succeed.Store(false)
	if _, err := svc.SyncTransactions(context.Background(), userID, plaidItemID); err == nil {
		t.Fatal("expected error from upstream 500 after re-breaking")
	}
	if got := len(fake.snapshot()); got != 2 {
		t.Fatalf("notifier calls after re-entering error = %d, want 2", got)
	}
}

// TestPlaidSync_ReauthRequiredOnItemLoginRequired proves the #364
// classification: an ITEM_LOGIN_REQUIRED sync failure flips the item to the
// distinct 'reauth_required' status (not generic 'error'), and a
// subsequent TryStartSync call skips it — retrying a stale access_token
// blind would just retry-storm forever until the user completes Link
// update mode.
func TestPlaidSync_ReauthRequiredOnItemLoginRequired(t *testing.T) {
	g := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, g)
	const plaidAcctID = "pacct-reauth-1"
	const plaidItemID = "item-reauth"

	acct := &model.Account{
		UserID: userID, Name: "Reauth Acct", InstitutionSlug: "ins_test",
		AccountType: "checking", Currency: "USD",
		PlaidAccountID: ptr(plaidAcctID), IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})

	srv, _ := flippableSyncServerWithCode(t, plaidAcctID, "ITEM_LOGIN_REQUIRED")
	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	itemRepo := repository.NewPlaidItemRepository(g)
	acctRepo := repository.NewAccountRepository(g)
	txRepo := repository.NewTransactionRepository(g)
	piiSvc := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, acctRepo, repository.NewAssetRepository(g), repository.NewPositionRepository(g)))

	enc, _ := box.Encrypt([]byte("access-sandbox-fake"))
	item := &model.PlaidItem{
		UserID: userID, PlaidItemID: plaidItemID, AccessTokenEnc: enc,
		Status: "active", LastSyncStatus: "never",
	}
	if err := itemRepo.Create(context.Background(), item); err != nil {
		t.Fatalf("seed item: %v", err)
	}

	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, nil, g)

	if _, err := svc.SyncTransactions(context.Background(), userID, plaidItemID); err == nil {
		t.Fatal("expected error from forced ITEM_LOGIN_REQUIRED response")
	}

	var after model.PlaidItem
	if err := g.First(&after, item.ID).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if after.LastSyncStatus != "reauth_required" {
		t.Errorf("last_sync_status = %q, want reauth_required", after.LastSyncStatus)
	}
	if after.LastSyncError == nil || *after.LastSyncError == "" {
		t.Fatal("last_sync_error empty")
	}

	previous, err := itemRepo.TryStartSync(context.Background(), userID, item.ID)
	if err != nil {
		t.Fatalf("TryStartSync: %v", err)
	}
	if previous != "" {
		t.Error("TryStartSync should skip an item stuck in reauth_required")
	}
}

// TestPlaidSync_NotifiesOnReauthRequired proves the #364 notifier wiring:
// entering reauth_required fires the distinct "needs reconnect" subject
// (not the generic error subject) so an operator alert reads as
// actionable.
func TestPlaidSync_NotifiesOnReauthRequired(t *testing.T) {
	g := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, g)
	const plaidAcctID = "pacct-reauth-notify-1"
	const plaidItemID = "item-reauth-notify"

	acct := &model.Account{
		UserID: userID, Name: "Reauth Notify Acct", InstitutionSlug: "ins_test",
		AccountType: "checking", Currency: "USD",
		PlaidAccountID: ptr(plaidAcctID), IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})

	srv, _ := flippableSyncServerWithCode(t, plaidAcctID, "ITEM_LOGIN_REQUIRED")
	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	itemRepo := repository.NewPlaidItemRepository(g)
	acctRepo := repository.NewAccountRepository(g)
	txRepo := repository.NewTransactionRepository(g)
	piiSvc := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, acctRepo, repository.NewAssetRepository(g), repository.NewPositionRepository(g)))

	enc, _ := box.Encrypt([]byte("access-sandbox-fake"))
	item := &model.PlaidItem{
		UserID: userID, PlaidItemID: plaidItemID, AccessTokenEnc: enc,
		Status: "active", LastSyncStatus: "never",
	}
	if err := itemRepo.Create(context.Background(), item); err != nil {
		t.Fatalf("seed item: %v", err)
	}

	fake := &recordingNotifier{}
	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, nil, g).
		WithNotifier(fake)

	if _, err := svc.SyncTransactions(context.Background(), userID, plaidItemID); err == nil {
		t.Fatal("expected error from forced ITEM_LOGIN_REQUIRED response")
	}

	calls := fake.snapshot()
	if len(calls) != 1 {
		t.Fatalf("notifier calls = %d, want 1 (calls: %+v)", len(calls), calls)
	}
	if !containsSubstring(calls[0].subject, "reconnect") {
		t.Errorf("notify subject = %q, want it to signal reconnect (distinct from generic error)", calls[0].subject)
	}
	if !containsSubstring(calls[0].subject, plaidItemID) {
		t.Errorf("notify subject = %q, want it to contain plaid item id %q", calls[0].subject, plaidItemID)
	}
}

func containsSubstring(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
