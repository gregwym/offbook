package plaid_test

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/notify"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// prefsServer is a small synthetic Plaid endpoint that counts every request
// by access token and can answer /transactions/sync with ITEM_LOGIN_REQUIRED.
type prefsServer struct {
	mu       sync.Mutex
	calls    map[string]int
	reauth   map[string]bool
	block    map[string]chan struct{} // /transactions/sync waits for release
	started  map[string]chan struct{}
	released map[string]chan struct{}
}

func newPrefsServer(t *testing.T, reauthTokens ...string) (*httptest.Server, *prefsServer) {
	t.Helper()
	p := &prefsServer{calls: map[string]int{}, reauth: map[string]bool{}, block: map[string]chan struct{}{},
		started: map[string]chan struct{}{}, released: map[string]chan struct{}{}}
	for _, token := range reauthTokens {
		p.reauth[token] = true
	}
	note := func(r *http.Request) string {
		var body struct {
			AccessToken string `json:"access_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		p.mu.Lock()
		p.calls[body.AccessToken]++
		p.mu.Unlock()
		return body.AccessToken
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/accounts/get", func(w http.ResponseWriter, r *http.Request) {
		token := note(r)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accounts": []map[string]any{{
				"account_id": keyedAccountID(token), "name": "Preferences Checking", "type": "depository",
				"subtype": "checking", "mask": "0000", "balances": map[string]any{"current": 100, "iso_currency_code": "USD"},
			}},
			"item":       map[string]any{"item_id": "item-" + token},
			"request_id": "req-accounts-" + token,
		})
	})
	mux.HandleFunc("/identity/get", func(w http.ResponseWriter, r *http.Request) {
		note(r)
		http.Error(w, "identity not supported", http.StatusBadRequest)
	})
	mux.HandleFunc("/institutions/get_by_id", func(w http.ResponseWriter, r *http.Request) {
		note(r)
		http.Error(w, "institution lookup not supported", http.StatusBadRequest)
	})
	mux.HandleFunc("/transactions/sync", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			AccessToken string `json:"access_token"`
			Cursor      string `json:"cursor"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		p.mu.Lock()
		p.calls[body.AccessToken]++
		reauth := p.reauth[body.AccessToken]
		started, block, released := p.started[body.AccessToken], p.block[body.AccessToken], p.released[body.AccessToken]
		p.mu.Unlock()
		if started != nil {
			select {
			case started <- struct{}{}:
			default:
			}
		}
		if block != nil {
			<-block
		}
		w.Header().Set("Content-Type", "application/json")
		if reauth {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error_type": "ITEM_ERROR", "error_code": "ITEM_LOGIN_REQUIRED",
				"error_message":   "the login details of this item have changed",
				"display_message": "Please reconnect your account.", "request_id": "req-reauth",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"added": []any{}, "modified": []any{}, "removed": []any{},
			"next_cursor": "cursor-" + body.AccessToken, "has_more": false,
			"request_id": "req-sync-" + body.AccessToken,
		})
		if released != nil {
			select {
			case released <- struct{}{}:
			default:
			}
		}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected Plaid call: %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", http.StatusInternalServerError)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, p
}

func (p *prefsServer) count(token string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[token]
}

func (p *prefsServer) total() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, c := range p.calls {
		n += c
	}
	return n
}

func (p *prefsServer) setReauth(token string, on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.reauth[token] = on
}

type prefsEnv struct {
	g        *gorm.DB
	userID   int64
	box      *crypto.SecretBox
	client   plaidsvc.Client
	items    repository.PlaidItemRepository
	accounts repository.AccountRepository
	svc      *plaidsvc.Service
}

func newPrefsEnv(t *testing.T, srv *httptest.Server) *prefsEnv {
	t.Helper()
	g := openPlaidTestDB(t)
	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	if err != nil {
		t.Fatalf("client: %v", err)
	}
	box, err := crypto.NewSecretBox(newTestKey())
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	items := repository.NewPlaidItemRepository(g)
	accounts := repository.NewAccountRepository(g)
	svc := plaidsvc.NewService(client, box, items, accounts, repository.NewTransactionRepository(g),
		repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), g)
	return &prefsEnv{g: g, box: box, client: client, items: items, accounts: accounts, svc: svc}
}

func (e *prefsEnv) seedConnection(t *testing.T, plaidItemID, token string, update map[string]any) *model.PlaidItem {
	t.Helper()
	if e.userID == 0 {
		e.userID = seedPlaidTestUser(t, e.g)
	}
	name := "Fixture Bank"
	plaidItemIDCopy := plaidItemID
	acct := &model.Account{
		UserID: e.userID, Name: plaidItemID + " Checking", InstitutionSlug: "ins_test", AccountType: "checking",
		Currency: "USD", PlaidAccountID: strp(keyedAccountID(token)), PlaidItemID: &plaidItemIDCopy, IsActive: true,
	}
	if err := e.g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	enc, err := e.box.Encrypt([]byte(token))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	item := &model.PlaidItem{UserID: e.userID, PlaidItemID: plaidItemID, AccessTokenEnc: enc, InstitutionName: &name, Status: "active", LastSyncStatus: "never"}
	if err := e.items.Create(context.Background(), item); err != nil {
		t.Fatalf("seed item: %v", err)
	}
	if len(update) > 0 {
		if err := e.g.Model(&model.PlaidItem{}).Where("id = ?", item.ID).UpdateColumns(update).Error; err != nil {
			t.Fatalf("seed preferences: %v", err)
		}
		if err := e.g.First(item, item.ID).Error; err != nil {
			t.Fatalf("reload item: %v", err)
		}
	}
	return item
}

func (e *prefsEnv) reload(t *testing.T, id int64) model.PlaidItem {
	t.Helper()
	var item model.PlaidItem
	if err := e.g.Unscoped().First(&item, id).Error; err != nil {
		t.Fatalf("reload item %d: %v", id, err)
	}
	return item
}

func (e *prefsEnv) updateColumns(t *testing.T, id int64, values map[string]any) {
	t.Helper()
	if err := e.g.Model(&model.PlaidItem{}).Where("id = ?", id).UpdateColumns(values).Error; err != nil {
		t.Fatalf("update item %d: %v", id, err)
	}
}

// Pausing a connection removes it from the scheduled pass without touching
// its accounts or the other connection. Resuming puts it back on the next pass.
func TestSyncScheduler_PausedSkipsPlaidRequestsAndResumes(t *testing.T) {
	srv, bank := newPrefsServer(t)
	env := newPrefsEnv(t, srv)
	paused := env.seedConnection(t, "item-paused", "token-paused", map[string]any{"sync_paused": true, "reauth_reminder_days": 7})
	active := env.seedConnection(t, "item-active", "token-active", nil)
	scheduler := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0)

	res := scheduler.RunOnce(context.Background())
	if res.Synced != 1 || res.Skipped != 1 || res.Failed != 0 {
		t.Fatalf("RunOnce = %+v, want one synced and one skipped", res)
	}
	if bank.count("token-paused") != 0 {
		t.Errorf("paused connection made %d Plaid requests, want 0", bank.count("token-paused"))
	}
	if bank.count("token-active") == 0 {
		t.Error("active connection was not synced")
	}
	gotPaused := env.reload(t, paused.ID)
	if gotPaused.LastSyncStatus != "never" || gotPaused.LastSyncedAt != nil {
		t.Errorf("paused connection changed sync state: status=%q last_synced=%v", gotPaused.LastSyncStatus, gotPaused.LastSyncedAt)
	}
	if !gotPaused.SyncPaused || gotPaused.ReauthReminderDays != 7 {
		t.Errorf("paused preferences changed: paused=%v days=%d", gotPaused.SyncPaused, gotPaused.ReauthReminderDays)
	}
	gotActive := env.reload(t, active.ID)
	if gotActive.LastSyncStatus != "ok" || gotActive.LastSyncedAt == nil {
		t.Errorf("active connection: status=%q last_synced=%v", gotActive.LastSyncStatus, gotActive.LastSyncedAt)
	}

	// Resume: the original delay stays and the next scheduled pass syncs it.
	env.updateColumns(t, paused.ID, map[string]any{"sync_paused": false})
	beforeActive := bank.count("token-active")
	res = scheduler.RunOnce(context.Background())
	if res.Synced != 2 || res.Skipped != 0 || res.Failed != 0 {
		t.Fatalf("after resume RunOnce = %+v, want both synced", res)
	}
	if bank.count("token-paused") == 0 {
		t.Error("resumed connection was not synced")
	}
	if bank.count("token-active") == beforeActive {
		t.Error("resuming one connection skipped the other")
	}
	gotPaused = env.reload(t, paused.ID)
	if gotPaused.LastSyncStatus != "ok" || gotPaused.LastSyncedAt == nil || gotPaused.SyncPaused || gotPaused.ReauthReminderDays != 7 {
		t.Errorf("after resume: %+v", gotPaused)
	}
}

// A sync already running when the owner pauses the connection may finish, but
// its writes cannot switch automatic sync back on or lose the delay.
func TestSyncScheduler_PauseDuringRunningSyncKeepsPreferences(t *testing.T) {
	srv, bank := newPrefsServer(t)
	env := newPrefsEnv(t, srv)
	item := env.seedConnection(t, "item-running", "token-running", nil)
	started, release := make(chan struct{}, 1), make(chan struct{})
	bank.mu.Lock()
	bank.started["token-running"], bank.block["token-running"] = started, release
	bank.mu.Unlock()
	scheduler := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0)

	done := make(chan plaidsvc.SyncScheduleResult, 1)
	go func() { done <- scheduler.RunOnce(context.Background()) }()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("scheduled sync did not reach /transactions/sync")
	}
	env.updateColumns(t, item.ID, map[string]any{"sync_paused": true, "reauth_reminder_days": 9})
	close(release)
	select {
	case res := <-done:
		if res.Synced != 1 || res.Failed != 0 {
			t.Fatalf("in-flight sync = %+v, want it to finish", res)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("scheduled sync did not finish")
	}

	got := env.reload(t, item.ID)
	if !got.SyncPaused || got.ReauthReminderDays != 9 {
		t.Errorf("finished sync overwrote preferences: paused=%v days=%d", got.SyncPaused, got.ReauthReminderDays)
	}
	if got.LastSyncStatus != "ok" || got.LastSyncedAt == nil {
		t.Errorf("in-flight sync did not record its result: status=%q last_synced=%v", got.LastSyncStatus, got.LastSyncedAt)
	}
	calls := bank.count("token-running")
	if res := scheduler.RunOnce(context.Background()); res.Skipped != 1 || bank.count("token-running") != calls {
		t.Errorf("next pass after pausing: %+v, calls %d -> %d", res, calls, bank.count("token-running"))
	}
}

// The reminder waits until the delay has passed strictly, measured from the
// last successful sync, and sends only once across passes, restarts and
// preference changes.
func TestReauthReminder_DelayBoundaryRestartAndSettingsChanges(t *testing.T) {
	srv, bank := newPrefsServer(t)
	env := newPrefsEnv(t, srv)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	lastSynced := now.Add(-7 * 24 * time.Hour)
	env.svc.SetClock(func() time.Time { return now })
	item := env.seedConnection(t, "item-delay", "token-delay", map[string]any{
		"last_sync_status": "reauth_required", "last_synced_at": lastSynced,
		"last_complete_sync_at": lastSynced,
		"last_sync_error":       "ITEM_LOGIN_REQUIRED: Please reconnect your account.",
		"reauth_reminder_days":  7,
	})
	var alerts recordingNotifier
	env.svc.WithNotifier(&alerts)
	scheduler := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0)

	// Exactly seven days is not past the deadline.
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 0 {
		t.Fatalf("at exactly 7 days sent %d reminders, want 0", got)
	}
	if bank.total() != 0 {
		t.Fatalf("waiting for a reminder contacted Plaid %d times", bank.total())
	}

	now = now.Add(time.Second)
	scheduler.RunOnce(context.Background())
	sent := alerts.snapshot()
	if len(sent) != 1 {
		t.Fatalf("just past 7 days sent %d reminders, want 1", len(sent))
	}
	wantSubject := "Bank connection needs a new sign-in: Fixture Bank (connection " + strconv.FormatInt(item.ID, 10) + ")"
	if sent[0].subject != wantSubject {
		t.Errorf("subject = %q, want %q", sent[0].subject, wantSubject)
	}
	if !strings.Contains(sent[0].detail, "ITEM_LOGIN_REQUIRED") {
		t.Errorf("detail = %q, want the stored Plaid message", sent[0].detail)
	}
	if bank.total() != 0 {
		t.Fatalf("reminder contacted Plaid %d times", bank.total())
	}

	// Later cycles and a fresh process do not send it again.
	scheduler.RunOnce(context.Background())
	restarted := plaidsvc.NewService(env.client, env.box, env.items, env.accounts, repository.NewTransactionRepository(env.g),
		repository.NewPlaidSyncErrorRepository(env.g), repository.NewAssetRepository(env.g), repository.NewPositionRepository(env.g), env.g).
		WithNotifier(&alerts).SetClock(func() time.Time { return now })
	plaidsvc.NewSyncScheduler(restarted, env.items, env.accounts).WithPause(0).RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("after later cycles and restart sent %d reminders, want 1", got)
	}

	// Changing the delay or pausing and resuming after the reminder does not
	// send another one for the same disconnection.
	for _, values := range []map[string]any{
		{"reauth_reminder_days": 60}, {"reauth_reminder_days": 0},
		{"sync_paused": true}, {"sync_paused": false}, {"reauth_reminder_days": 1},
	} {
		env.updateColumns(t, item.ID, values)
		scheduler.RunOnce(context.Background())
	}
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("after settings changes sent %d reminders, want 1", got)
	}
	got := env.reload(t, item.ID)
	if got.LastSyncStatus != "reauth_required" || got.LastSyncedAt == nil || !got.LastSyncedAt.Equal(lastSynced) {
		t.Errorf("reminder changed connection state: %+v", got)
	}
	if got.ReauthNotifiedAt == nil {
		t.Error("sent reminder was not recorded")
	}
}

// Zero days and a connection that never synced successfully remind at once;
// a paused connection waits without contacting Plaid; a huge delay never
// overflows.
func TestReauthReminder_ZeroNeverSyncedPausedAndHugeDelay(t *testing.T) {
	srv, bank := newPrefsServer(t)
	env := newPrefsEnv(t, srv)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	env.svc.SetClock(func() time.Time { return now })
	zero := env.seedConnection(t, "item-zero", "token-zero", map[string]any{"last_sync_status": "reauth_required", "last_synced_at": now, "last_complete_sync_at": now})
	never := env.seedConnection(t, "item-never", "token-never", map[string]any{"last_sync_status": "reauth_required", "reauth_reminder_days": 30})
	paused := env.seedConnection(t, "item-paused-reauth", "token-paused-reauth", map[string]any{"last_sync_status": "reauth_required", "sync_paused": true})
	huge := env.seedConnection(t, "item-huge", "token-huge", map[string]any{
		"last_sync_status": "reauth_required", "last_synced_at": now.Add(-365 * 24 * time.Hour),
		"last_complete_sync_at": now.Add(-365 * 24 * time.Hour), "reauth_reminder_days": int64(math.MaxInt64),
	})
	var alerts recordingNotifier
	env.svc.WithNotifier(&alerts)
	scheduler := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0)

	scheduler.RunOnce(context.Background())
	sent := alerts.snapshot()
	if len(sent) != 2 {
		t.Fatalf("sent %d reminders, want 2 (zero and never synced): %+v", len(sent), sent)
	}
	for _, subject := range []string{sent[0].subject, sent[1].subject} {
		if strings.Contains(subject, strconv.FormatInt(paused.ID, 10)) || strings.Contains(subject, strconv.FormatInt(huge.ID, 10)) {
			t.Errorf("unexpected reminder: %q", subject)
		}
	}
	both := sent[0].subject + " | " + sent[1].subject
	if !strings.Contains(both, strconv.FormatInt(zero.ID, 10)) || !strings.Contains(both, strconv.FormatInt(never.ID, 10)) {
		t.Errorf("reminders did not cover zero and never synced: %+v", sent)
	}
	if bank.total() != 0 {
		t.Fatalf("reminder pass contacted Plaid %d times", bank.total())
	}

	// Resuming restores the original immediate setting.
	env.updateColumns(t, paused.ID, map[string]any{"sync_paused": false})
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 3 {
		t.Fatalf("after resuming paused connection sent %d reminders, want 3", got)
	}
	if bank.total() != 0 {
		t.Fatalf("resume or reminder contacted Plaid %d times", bank.total())
	}
}

// Changing the delay while waiting takes effect on the next scheduled pass;
// once reminded, later changes do not repeat it.
func TestReauthReminder_ShortenBeforeDueAndLengthenAfter(t *testing.T) {
	srv, _ := newPrefsServer(t)
	env := newPrefsEnv(t, srv)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	env.svc.SetClock(func() time.Time { return now })
	item := env.seedConnection(t, "item-change", "token-change", map[string]any{
		"last_sync_status": "reauth_required", "last_synced_at": now.Add(-2 * 24 * time.Hour),
		"last_complete_sync_at": now.Add(-2 * 24 * time.Hour), "reauth_reminder_days": 7,
	})
	var alerts recordingNotifier
	env.svc.WithNotifier(&alerts)
	scheduler := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0)

	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 0 {
		t.Fatalf("before shortening sent %d reminders, want 0", got)
	}
	env.updateColumns(t, item.ID, map[string]any{"reauth_reminder_days": 1})
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("after shortening sent %d reminders, want 1", got)
	}
	for _, days := range []int64{30, 0} {
		env.updateColumns(t, item.ID, map[string]any{"reauth_reminder_days": days})
		scheduler.RunOnce(context.Background())
	}
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("after lengthening or resetting sent %d reminders, want 1", got)
	}
}

// A scheduled sync that first learns a new sign-in is needed follows the same
// settings: immediate only for 0 or never synced, otherwise it waits for a
// later pass. Success clears the old reminder so the next disconnection is
// calculated from the new success time.
func TestReauthReminder_FirstFailureHonorsSettingsAndClearsOnRecovery(t *testing.T) {
	srv, bank := newPrefsServer(t, "token-fail")
	env := newPrefsEnv(t, srv)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	env.svc.SetClock(func() time.Time { return now })
	item := env.seedConnection(t, "item-fail", "token-fail", nil)
	var alerts recordingNotifier
	env.svc.WithNotifier(&alerts)

	// Never synced: the first failure reminds immediately, in the same call.
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err == nil {
		t.Fatal("expected ITEM_LOGIN_REQUIRED to fail the sync")
	}
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("first failure on a never-synced connection sent %d alerts, want 1", got)
	}
	scheduler := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0)
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("scheduler repeated the immediate alert: %d", got)
	}

	// The owner signs in again and the sync succeeds: the old reminder clears.
	bank.setReauth("token-fail", false)
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err != nil {
		t.Fatalf("sync after reauthorization: %v", err)
	}
	recovered := env.reload(t, item.ID)
	if recovered.LastSyncStatus != "ok" || recovered.ReauthNotifiedAt != nil {
		t.Fatalf("after recovery: status=%q notified=%v", recovered.LastSyncStatus, recovered.ReauthNotifiedAt)
	}

	// Next disconnection with a 7-day delay: not immediate, and counted from
	// the latest successful sync.
	now = now.Add(24 * time.Hour)
	env.updateColumns(t, item.ID, map[string]any{"reauth_reminder_days": 7, "last_synced_at": now, "last_complete_sync_at": now})
	bank.setReauth("token-fail", true)
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err == nil {
		t.Fatal("expected the next sync to need reauthorization")
	}
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("first failure with a 7-day delay sent an immediate alert: %d", got)
	}
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("reminder sent before the new delay passed: %d", got)
	}
	now = now.Add(7 * 24 * time.Hour)
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("reminder sent at exactly 7 days: %d", got)
	}
	now = now.Add(time.Second)
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 2 {
		t.Fatalf("after the new deadline passed got %d alerts, want 2 total", got)
	}
}

// A manual sync on a paused connection still follows the pause: it does not
// send an authorization reminder when it fails, and resuming keeps the delay.
func TestReauthReminder_PausedManualFailureDoesNotNotify(t *testing.T) {
	srv, bank := newPrefsServer(t, "token-paused-fail")
	env := newPrefsEnv(t, srv)
	env.svc.SetClock(func() time.Time { return time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC) })
	item := env.seedConnection(t, "item-paused-fail", "token-paused-fail", map[string]any{"sync_paused": true, "reauth_reminder_days": 5})
	var alerts recordingNotifier
	env.svc.WithNotifier(&alerts)

	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err == nil {
		t.Fatal("expected the manual sync to fail with ITEM_LOGIN_REQUIRED")
	}
	got := env.reload(t, item.ID)
	if got.LastSyncStatus != "reauth_required" || !got.SyncPaused || got.ReauthReminderDays != 5 {
		t.Fatalf("after paused manual failure: status=%q paused=%v days=%d", got.LastSyncStatus, got.SyncPaused, got.ReauthReminderDays)
	}
	if len(alerts.snapshot()) != 0 || got.ReauthNotifiedAt != nil {
		t.Fatalf("paused failure notified: alerts=%d notified=%v", len(alerts.snapshot()), got.ReauthNotifiedAt)
	}
	scheduler := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0)
	calls := bank.total()
	scheduler.RunOnce(context.Background())
	if len(alerts.snapshot()) != 0 || bank.total() != calls {
		t.Fatalf("paused pass alerted or contacted Plaid: alerts=%d calls %d -> %d", len(alerts.snapshot()), calls, bank.total())
	}
}

// A connection that starts working again before its delayed reminder is due
// gets no late reminder later. Its next disconnection starts a fresh delay.
func TestReauthReminder_RecoveredBeforeDueIsNotSentLater(t *testing.T) {
	srv, bank := newPrefsServer(t, "token-rec")
	env := newPrefsEnv(t, srv)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	env.svc.SetClock(func() time.Time { return now })
	item := env.seedConnection(t, "item-rec", "token-rec", map[string]any{
		"last_synced_at": now.Add(-time.Hour), "last_complete_sync_at": now.Add(-time.Hour), "reauth_reminder_days": 7,
	})
	var alerts recordingNotifier
	env.svc.WithNotifier(&alerts)
	scheduler := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0)

	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err == nil {
		t.Fatal("expected the first sync to need reauthorization")
	}
	got := env.reload(t, item.ID)
	if got.LastSyncStatus != "reauth_required" || got.ReauthNotifiedAt != nil || len(alerts.snapshot()) != 0 {
		t.Fatalf("delayed failure: status=%q notified=%v alerts=%d", got.LastSyncStatus, got.ReauthNotifiedAt, len(alerts.snapshot()))
	}

	bank.setReauth("token-rec", false)
	now = now.Add(time.Hour)
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err != nil {
		t.Fatalf("sync after reauthorization: %v", err)
	}
	env.updateColumns(t, item.ID, map[string]any{"last_synced_at": now, "last_complete_sync_at": now, "reauth_reminder_days": 7})

	// Well after that deadline the connection is fine, so nothing is sent.
	now = now.Add(10 * 24 * time.Hour)
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 0 {
		t.Fatalf("recovered connection got %d late reminders", got)
	}
	got = env.reload(t, item.ID)
	if got.LastSyncStatus != "ok" || got.ReauthNotifiedAt != nil {
		t.Fatalf("after recovery and sync: status=%q notified=%v", got.LastSyncStatus, got.ReauthNotifiedAt)
	}

	// The next disconnection is timed from its own latest success.
	env.updateColumns(t, item.ID, map[string]any{"last_synced_at": now, "last_complete_sync_at": now})
	bank.setReauth("token-rec", true)
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err == nil {
		t.Fatal("expected the next sync to need reauthorization again")
	}
	scheduler.RunOnce(context.Background())
	now = now.Add(7 * 24 * time.Hour)
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 0 {
		t.Fatalf("next disconnection reminded early: %d", got)
	}
	now = now.Add(time.Second)
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("next disconnection after deadline sent %d reminders, want 1", got)
	}
}

// A mixed bank+investment connection whose bank part succeeds with zero new
// entries but whose holdings part needs reauthorization did not complete its
// sync. The old complete sync stays the reminder baseline, so a due reminder
// is sent now, and manual retries do not repeat it.
func TestReauthReminder_PartialMixedSyncDoesNotDelayOrRepeat(t *testing.T) {
	var holdingsReauth atomic.Bool
	var historyPending atomic.Bool
	historyPending.Store(true)
	var requests atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fail := func(code string) {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error_type": "ITEM_ERROR", "error_code": code, "error_message": "synthetic failure",
				"display_message": "Please reconnect your account.", "request_id": "fixture",
			})
		}
		broker := map[string]any{"account_id": "mixed-broker", "name": "Mixed Brokerage", "type": "investment", "subtype": "brokerage",
			"balances": map[string]any{"current": 0, "iso_currency_code": "USD"}}
		checking := map[string]any{"account_id": "mixed-checking", "name": "Mixed Checking", "type": "depository", "subtype": "checking",
			"balances": map[string]any{"current": 100, "iso_currency_code": "USD"}}
		switch r.URL.Path {
		case "/accounts/get":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accounts": []any{checking, broker},
				"item": map[string]any{"item_id": "item-mixed", "institution_name": "Fixture Bank",
					"products": []string{"transactions", "investments"}, "consented_products": []string{"transactions", "investments"}},
				"request_id": "fixture",
			})
		case "/identity/get", "/institutions/get_by_id":
			http.Error(w, "not supported", http.StatusBadRequest)
		case "/transactions/sync":
			_ = json.NewEncoder(w).Encode(map[string]any{"added": []any{}, "modified": []any{}, "removed": []any{},
				"next_cursor": "mixed-cursor", "has_more": false, "request_id": "fixture"})
		case "/investments/holdings/get":
			if holdingsReauth.Load() {
				fail("ITEM_LOGIN_REQUIRED")
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accounts": []any{broker}, "holdings": []any{}, "securities": []any{},
				"item": map[string]any{"item_id": "item-mixed"}, "request_id": "fixture"})
		case "/investments/transactions/get":
			if historyPending.Load() {
				fail("PRODUCT_NOT_READY")
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accounts": []any{broker}, "investment_transactions": []any{}, "securities": []any{},
				"total_investment_transactions": 0, "request_id": "fixture"})
		default:
			t.Errorf("unexpected Plaid call: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	env := newPrefsEnv(t, srv)
	user := seedPlaidTestUser(t, env.g)
	env.userID = user
	usd := testutil.LookupUSDAssetID(t, env.g)
	itemID := "item-mixed"
	for _, a := range []struct{ id, name, kind string }{
		{"mixed-checking", "Mixed Checking", "checking"},
		{"mixed-broker", "Mixed Brokerage", "investment"},
	} {
		acct := &model.Account{UserID: user, Name: a.name, InstitutionSlug: "ins_test", AccountType: a.kind, Currency: "USD",
			PrimaryQuoteAssetID: usd, PlaidItemID: &itemID, PlaidAccountID: strp(a.id), IsActive: true}
		if err := env.g.Create(acct).Error; err != nil {
			t.Fatalf("seed %s: %v", a.name, err)
		}
	}
	enc, err := env.box.Encrypt([]byte("token-mixed"))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	name := "Fixture Bank"
	item := &model.PlaidItem{UserID: user, PlaidItemID: itemID, AccessTokenEnc: enc, InstitutionName: &name,
		Status: "active", LastSyncStatus: "ok", Cursor: strp("mixed-cursor")}
	if err := env.items.Create(context.Background(), item); err != nil {
		t.Fatalf("seed item: %v", err)
	}
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	oldComplete := now.Add(-8 * 24 * time.Hour)
	env.g.Model(&model.PlaidItem{}).Where("id = ?", item.ID).UpdateColumns(map[string]any{
		"last_complete_sync_at": oldComplete, "last_synced_at": oldComplete, "reauth_reminder_days": 7,
	})
	env.svc.SetClock(func() time.Time { return now })
	var alerts recordingNotifier
	env.svc.WithNotifier(&alerts)

	// Pending history is silent, but the other successful steps must not restart the delay.
	if err := env.svc.SyncItem(context.Background(), user, itemID); err != nil {
		t.Fatalf("pending investment history surfaced an error: %v", err)
	}
	pending := env.reload(t, item.ID)
	if pending.LastSyncStatus != "ok" || len(alerts.snapshot()) != 0 {
		t.Fatalf("pending history: status=%q alerts=%v", pending.LastSyncStatus, alerts.snapshot())
	}
	if pending.LastCompleteSyncAt == nil || !pending.LastCompleteSyncAt.Equal(oldComplete) {
		t.Errorf("pending history changed the last complete sync to %v", pending.LastCompleteSyncAt)
	}
	historyPending.Store(false)
	holdingsReauth.Store(true)
	now = now.Add(time.Hour)
	if err := env.svc.SyncItem(context.Background(), user, itemID); err == nil {
		t.Fatal("expected the holdings part to fail with ITEM_LOGIN_REQUIRED")
	}
	got := env.reload(t, item.ID)
	if got.LastSyncStatus != "reauth_required" {
		t.Fatalf("status = %q, want reauth_required", got.LastSyncStatus)
	}
	if got.LastSyncedAt == nil || !got.LastSyncedAt.After(oldComplete) {
		t.Errorf("last_synced_at = %v, want the existing bank-part advance after %v", got.LastSyncedAt, oldComplete)
	}
	if got.LastCompleteSyncAt == nil || !got.LastCompleteSyncAt.Equal(oldComplete) {
		t.Errorf("last_complete_sync_at = %v, want the old complete sync %v", got.LastCompleteSyncAt, oldComplete)
	}
	sent := alerts.snapshot()
	if len(sent) != 1 || !strings.Contains(sent[0].subject, "Bank connection needs a new sign-in: ") {
		t.Fatalf("alerts = %+v, want the due sign-in reminder once", sent)
	}
	if got.ReauthNotifiedAt == nil {
		t.Error("sent reminder was not recorded")
	}

	// A manual retry that fails again is the same disconnection: no second alert.
	if err := env.svc.SyncItem(context.Background(), user, itemID); err == nil {
		t.Fatal("expected the manual retry to fail again")
	}
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("after manual retry got %d alerts, want 1", got)
	}
	// A scheduled pass only evaluates the already-sent reminder and asks Plaid nothing.
	before := requests.Load()
	res := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0).RunOnce(context.Background())
	if res.Skipped != 1 || requests.Load() != before {
		t.Errorf("scheduler pass = %+v, Plaid requests %d -> %d; want skipped and no requests", res, before, requests.Load())
	}
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("after scheduled pass got %d alerts, want 1", got)
	}

	// Once the holdings part works, the round is a complete success at the
	// current clock and clears the old reminder.
	holdingsReauth.Store(false)
	now = now.Add(time.Hour)
	if err := env.svc.SyncItem(context.Background(), user, itemID); err != nil {
		t.Fatalf("complete sync after fixing holdings: %v", err)
	}
	got = env.reload(t, item.ID)
	if got.LastCompleteSyncAt == nil || !got.LastCompleteSyncAt.Equal(now) {
		t.Errorf("last_complete_sync_at = %v, want %v", got.LastCompleteSyncAt, now)
	}
	if got.ReauthNotifiedAt != nil || got.LastSyncStatus != "ok" {
		t.Errorf("after complete sync: status=%q notified=%v", got.LastSyncStatus, got.ReauthNotifiedAt)
	}
}

// A normal full sync with zero new entries records a complete sync, which
// starts the reminder delay for a later disconnection.
func TestReauthReminder_ZeroNewFullSyncCountsAsComplete(t *testing.T) {
	srv, bank := newPrefsServer(t)
	env := newPrefsEnv(t, srv)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	env.svc.SetClock(func() time.Time { return now })
	item := env.seedConnection(t, "item-zero-new", "token-zero-new", nil)
	var alerts recordingNotifier
	env.svc.WithNotifier(&alerts)

	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err != nil {
		t.Fatalf("first full sync: %v", err)
	}
	got := env.reload(t, item.ID)
	if got.LastCompleteSyncAt == nil || !got.LastCompleteSyncAt.Equal(now) {
		t.Fatalf("last_complete_sync_at = %v, want %v after a successful zero-new sync", got.LastCompleteSyncAt, now)
	}

	// The next round needs reauthorization: its seven-day delay starts at now.
	env.updateColumns(t, item.ID, map[string]any{"reauth_reminder_days": 7})
	bank.setReauth("token-zero-new", true)
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err == nil {
		t.Fatal("expected the next sync to need reauthorization")
	}
	if got := len(alerts.snapshot()); got != 0 {
		t.Fatalf("reminder sent early: %d", got)
	}
	scheduler := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0)
	now = now.Add(7 * 24 * time.Hour)
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 0 {
		t.Fatalf("reminder sent at exactly 7 days: %d", got)
	}
	now = now.Add(time.Second)
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("reminder after deadline: got %d alerts, want 1", got)
	}
}

// A holdings-only connection whose holdings sync completes counts as a
// complete sync even with no positions reported; a later holdings failure
// keeps that time and follows the delay.
func TestReauthReminder_HoldingsOnlySyncCountsAsComplete(t *testing.T) {
	var holdingsReauth atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		broker := map[string]any{"account_id": "holdings-only-broker", "name": "Holdings Only", "type": "investment", "subtype": "brokerage",
			"balances": map[string]any{"current": 0, "iso_currency_code": "USD"}}
		switch r.URL.Path {
		case "/accounts/get":
			_ = json.NewEncoder(w).Encode(map[string]any{"accounts": []any{broker},
				"item":       map[string]any{"item_id": "item-holdings-only", "institution_name": "Fixture Bank", "products": []string{"investments"}, "consented_products": []string{"investments"}},
				"request_id": "fixture"})
		case "/identity/get", "/institutions/get_by_id":
			http.Error(w, "not supported", http.StatusBadRequest)
		case "/investments/holdings/get":
			if holdingsReauth.Load() {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"error_type": "ITEM_ERROR", "error_code": "ITEM_LOGIN_REQUIRED",
					"error_message": "synthetic failure", "display_message": "Please reconnect your account.", "request_id": "fixture"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"accounts": []any{broker}, "holdings": []any{}, "securities": []any{},
				"item": map[string]any{"item_id": "item-holdings-only"}, "request_id": "fixture"})
		case "/investments/transactions/get":
			_ = json.NewEncoder(w).Encode(map[string]any{"accounts": []any{broker}, "investment_transactions": []any{}, "securities": []any{},
				"total_investment_transactions": 0, "request_id": "fixture"})
		default:
			t.Errorf("unexpected Plaid call: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	env := newPrefsEnv(t, srv)
	user := seedPlaidTestUser(t, env.g)
	env.userID = user
	usd := testutil.LookupUSDAssetID(t, env.g)
	itemID := "item-holdings-only"
	acct := &model.Account{UserID: user, Name: "Holdings Only", InstitutionSlug: "ins_test", AccountType: "investment", Currency: "USD",
		PrimaryQuoteAssetID: usd, PlaidItemID: &itemID, PlaidAccountID: strp("holdings-only-broker"), IsActive: true}
	if err := env.g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	enc, _ := env.box.Encrypt([]byte("token-holdings-only"))
	name := "Fixture Bank"
	item := &model.PlaidItem{UserID: user, PlaidItemID: itemID, AccessTokenEnc: enc, InstitutionName: &name, Status: "active", LastSyncStatus: "never"}
	if err := env.items.Create(context.Background(), item); err != nil {
		t.Fatalf("seed item: %v", err)
	}
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	env.svc.SetClock(func() time.Time { return now })
	var alerts recordingNotifier
	env.svc.WithNotifier(&alerts)

	if err := env.svc.SyncItem(context.Background(), user, itemID); err != nil {
		t.Fatalf("holdings-only sync: %v", err)
	}
	got := env.reload(t, item.ID)
	if got.LastCompleteSyncAt == nil || !got.LastCompleteSyncAt.Equal(now) {
		t.Fatalf("last_complete_sync_at = %v, want %v after holdings-only success", got.LastCompleteSyncAt, now)
	}

	env.updateColumns(t, item.ID, map[string]any{"reauth_reminder_days": 7})
	holdingsReauth.Store(true)
	if err := env.svc.SyncItem(context.Background(), user, itemID); err == nil {
		t.Fatal("expected holdings sync to need reauthorization")
	}
	got = env.reload(t, item.ID)
	if got.LastSyncStatus != "reauth_required" || got.LastCompleteSyncAt == nil || !got.LastCompleteSyncAt.Equal(now) {
		t.Fatalf("after holdings reauth: status=%q complete=%v, want reauth_required and %v", got.LastSyncStatus, got.LastCompleteSyncAt, now)
	}
	if len(alerts.snapshot()) != 0 {
		t.Fatal("reminder sent before the holdings delay passed")
	}
	scheduler := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0)
	now = now.Add(7*24*time.Hour + time.Second)
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("after holdings delay passed got %d alerts, want 1", got)
	}
}

// A scheduled pass that finds no applicable product to sync is a no-op: it
// does not record a complete sync, so it cannot delay a later reminder.
func TestReauthReminder_NoOpPassDoesNotCountAsComplete(t *testing.T) {
	var syncRequests atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/accounts/get":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accounts": []any{map[string]any{"account_id": "noop-other", "name": "No-Op Other", "type": "other", "subtype": "other",
					"balances": map[string]any{"current": 0, "iso_currency_code": "USD"}}},
				"item":       map[string]any{"item_id": "item-noop", "institution_name": "Fixture Bank"},
				"request_id": "fixture",
			})
		case "/identity/get", "/institutions/get_by_id":
			http.Error(w, "not supported", http.StatusBadRequest)
		default:
			syncRequests.Add(1)
			t.Errorf("no-op connection made a data request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	env := newPrefsEnv(t, srv)
	user := seedPlaidTestUser(t, env.g)
	env.userID = user
	usd := testutil.LookupUSDAssetID(t, env.g)
	itemID := "item-noop"
	acct := &model.Account{UserID: user, Name: "No-Op Other", InstitutionSlug: "ins_test", AccountType: "other", Currency: "USD",
		PrimaryQuoteAssetID: usd, PlaidItemID: &itemID, PlaidAccountID: strp("noop-other"), IsActive: true}
	if err := env.g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	enc, _ := env.box.Encrypt([]byte("token-noop"))
	name := "Fixture Bank"
	item := &model.PlaidItem{UserID: user, PlaidItemID: itemID, AccessTokenEnc: enc, InstitutionName: &name, Status: "active", LastSyncStatus: "never"}
	if err := env.items.Create(context.Background(), item); err != nil {
		t.Fatalf("seed item: %v", err)
	}
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	env.svc.SetClock(func() time.Time { return now })
	var alerts recordingNotifier
	env.svc.WithNotifier(&alerts)
	scheduler := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0)

	res := scheduler.RunOnce(context.Background())
	if res.Skipped != 1 || res.Synced != 0 || syncRequests.Load() != 0 {
		t.Fatalf("no-op pass = %+v, data requests=%d; want skipped and none", res, syncRequests.Load())
	}
	got := env.reload(t, item.ID)
	if got.LastCompleteSyncAt != nil || got.LastSyncedAt != nil || got.LastSyncStatus != "never" {
		t.Fatalf("no-op pass changed sync times: complete=%v synced=%v status=%q", got.LastCompleteSyncAt, got.LastSyncedAt, got.LastSyncStatus)
	}

	// When it later needs reauthorization it has never completed a sync, so a
	// 7-day setting alerts at once rather than waiting from the old no-op pass.
	env.updateColumns(t, item.ID, map[string]any{"last_sync_status": "reauth_required", "reauth_reminder_days": 7})
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("never-completed connection sent %d reminders, want 1 immediate", got)
	}
}

// A round whose bank transactions partially imported (one row failed, one
// booked) finished status ok_with_errors with a nil error, but it was not a
// complete success. When the next round asks for a new sign-in, the reminder
// still counts from the old full success and is due now.
func TestReauthReminder_PartialBankImportDoesNotDelayReminder(t *testing.T) {
	var phase atomic.Int32 // 0 = partial import, 1 = needs re-login
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/accounts/get":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accounts": []map[string]any{{
					"account_id": keyedAccountID("token-partial"), "name": "Partial Checking", "type": "depository",
					"subtype": "checking", "mask": "0000", "balances": map[string]any{"current": 100, "iso_currency_code": "USD"},
				}},
				"item":       map[string]any{"item_id": "item-partial", "institution_name": "Fixture Bank"},
				"request_id": "req-accounts-partial",
			})
		case "/identity/get", "/institutions/get_by_id":
			http.Error(w, "not supported", http.StatusBadRequest)
		case "/transactions/sync":
			if phase.Load() == 0 {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"added": []map[string]any{
						{"transaction_id": "partial-good", "account_id": keyedAccountID("token-partial"), "amount": 7.5,
							"iso_currency_code": "USD", "name": "Good Row", "date": "2026-12-20", "pending": false},
						{"transaction_id": "partial-bad", "account_id": "pacct-missing-account", "amount": 3,
							"iso_currency_code": "USD", "name": "Bad Row", "date": "2026-12-20", "pending": false},
					},
					"modified": []any{}, "removed": []any{}, "next_cursor": "partial-cursor", "has_more": false,
					"transactions_update_status": "HISTORICAL_UPDATE_COMPLETE", "request_id": "req-partial",
				})
				return
			}
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error_type": "ITEM_ERROR", "error_code": "ITEM_LOGIN_REQUIRED",
				"error_message":   "the login details of this item have changed",
				"display_message": "Please reconnect your account.", "request_id": "req-partial-reauth",
			})
		default:
			t.Errorf("unexpected Plaid call: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	env := newPrefsEnv(t, srv)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	oldComplete := now.Add(-8 * 24 * time.Hour)
	item := env.seedConnection(t, "item-partial", "token-partial", nil)
	t.Cleanup(func() {
		env.g.Unscoped().Where("user_id = ?", env.userID).Delete(&model.PlaidSyncError{})
		env.g.Unscoped().Where("user_id = ?", env.userID).Delete(&model.SourceRecord{})
	})
	env.updateColumns(t, item.ID, map[string]any{
		"last_sync_status": "ok", "last_synced_at": oldComplete, "last_complete_sync_at": oldComplete,
		"reauth_reminder_days": 7,
	})
	env.svc.SetClock(func() time.Time { return now })
	var alerts recordingNotifier
	env.svc.WithNotifier(&alerts)

	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err != nil {
		t.Fatalf("partial bank import returned error %v, want nil with ok_with_errors", err)
	}
	got := env.reload(t, item.ID)
	if got.LastSyncStatus != "ok_with_errors" {
		t.Fatalf("after partial import status = %q, want ok_with_errors", got.LastSyncStatus)
	}
	if got.LastSyncedAt == nil || !got.LastSyncedAt.After(oldComplete) {
		t.Errorf("last_synced_at = %v, want existing cursor advance after %v", got.LastSyncedAt, oldComplete)
	}
	if got.LastCompleteSyncAt == nil || !got.LastCompleteSyncAt.Equal(oldComplete) {
		t.Fatalf("partial import moved last_complete_sync_at to %v, want unchanged %v", got.LastCompleteSyncAt, oldComplete)
	}
	if len(alerts.snapshot()) != 0 || got.ReauthNotifiedAt != nil {
		t.Fatalf("partial import alerted: alerts=%d notified=%v", len(alerts.snapshot()), got.ReauthNotifiedAt)
	}

	// Next round the bank asks for a new sign-in. The old complete success is
	// 8 days ago, past the 7-day delay, so the reminder is due at once.
	phase.Store(1)
	now = now.Add(time.Hour)
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err == nil {
		t.Fatal("expected the next round to need reauthorization")
	}
	got = env.reload(t, item.ID)
	if got.LastSyncStatus != "reauth_required" {
		t.Fatalf("after reauth failure status = %q, want reauth_required", got.LastSyncStatus)
	}
	sent := alerts.snapshot()
	if len(sent) != 1 || !strings.HasPrefix(sent[0].subject, "Bank connection needs a new sign-in: ") {
		t.Fatalf("alerts = %+v, want the due sign-in reminder once (old complete %v)", sent, oldComplete)
	}
	if got.ReauthNotifiedAt == nil {
		t.Error("due reminder after partial import was not recorded")
	}

	// A manual retry on the same disconnection stays silent.
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err == nil {
		t.Fatal("expected the manual retry to need reauthorization again")
	}
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("manual retry repeated the reminder: %d alerts", got)
	}

	// The login works again, but a local row still fails. A new outage
	// starts a fresh reminder even before the next fully successful sync.
	env.updateColumns(t, item.ID, map[string]any{"reauth_reminder_days": 0})
	phase.Store(0)
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err != nil {
		t.Fatalf("partial import after reconnect: %v", err)
	}
	got = env.reload(t, item.ID)
	if got.LastSyncStatus != "ok_with_errors" || got.ReauthNotifiedAt != nil ||
		got.LastCompleteSyncAt == nil || !got.LastCompleteSyncAt.Equal(oldComplete) {
		t.Errorf("after reconnect: status=%q notified=%v complete=%v", got.LastSyncStatus, got.ReauthNotifiedAt, got.LastCompleteSyncAt)
	}
	phase.Store(1)
	for range 2 {
		if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err == nil {
			t.Fatal("expected a new login failure")
		}
		if n := len(alerts.snapshot()); n != 2 {
			t.Fatalf("got %d reminders, want one per disconnection", n)
		}
	}
}

// With the real throttled notifier, a new disconnection inside the default
// 6-hour window still delivers its own reminder under the same subject.
func TestReauthReminder_ThrottledNotifierAlertsEachDisconnection(t *testing.T) {
	var mu sync.Mutex
	var subjects []string
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Subject string `json:"subject"`
		}
		_ = json.NewDecoder(r.Body).Decode(&payload)
		mu.Lock()
		subjects = append(subjects, payload.Subject)
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(receiver.Close)
	throttled := notify.Build(config.Config{NotifyWebhookURL: receiver.URL, NotifyThrottleMinutes: 360}, func(string, ...any) {})
	count := func() int {
		mu.Lock()
		defer mu.Unlock()
		return len(subjects)
	}

	srv, bank := newPrefsServer(t, "token-throttled")
	env := newPrefsEnv(t, srv)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	env.svc.SetClock(func() time.Time { return now })
	item := env.seedConnection(t, "item-throttled", "token-throttled", nil)
	env.svc.WithNotifier(throttled)

	// First disconnection with default delay 0 sends immediately.
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err == nil {
		t.Fatal("expected the first sync to need reauthorization")
	}
	if got := count(); got != 1 {
		t.Fatalf("first disconnection delivered %d webhook alerts, want 1", got)
	}

	// Reconnect successfully and clear the old reminder.
	bank.setReauth("token-throttled", false)
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err != nil {
		t.Fatalf("sync after reauthorization: %v", err)
	}
	recovered := env.reload(t, item.ID)
	if recovered.LastSyncStatus != "ok" || recovered.ReauthNotifiedAt != nil {
		t.Fatalf("after recovery: status=%q notified=%v", recovered.LastSyncStatus, recovered.ReauthNotifiedAt)
	}

	// A new disconnection moments later (well inside the 6-hour window) is a
	// new episode and must be delivered with the original subject shape.
	now = now.Add(time.Minute)
	bank.setReauth("token-throttled", true)
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err == nil {
		t.Fatal("expected the next sync to need reauthorization again")
	}
	if got := count(); got != 2 {
		t.Fatalf("second disconnection inside throttle window delivered %d alerts total, want 2", got)
	}
	wantSubject := "Bank connection needs a new sign-in: Fixture Bank (connection " + strconv.FormatInt(item.ID, 10) + ")"
	mu.Lock()
	gotSubjects := append([]string(nil), subjects...)
	mu.Unlock()
	for i, subject := range gotSubjects {
		if subject != wantSubject {
			t.Errorf("alert %d subject = %q, want %q", i+1, subject, wantSubject)
		}
	}

	// A retry on the same second disconnection still does not repeat it.
	if err := env.svc.SyncItem(context.Background(), env.userID, item.PlaidItemID); err == nil {
		t.Fatal("expected the retry to need reauthorization")
	}
	if got := count(); got != 2 {
		t.Fatalf("retry on the same disconnection delivered %d alerts total, want 2", got)
	}
}

// Days set before a pause stay. A manual sync during the pause moves the start
// of the delay, so after resume it counts from that sync, and the other
// connection keeps its own.
func TestReauthReminder_ResumeCountsFromManualSyncWhilePaused(t *testing.T) {
	srv, bank := newPrefsServer(t)
	env := newPrefsEnv(t, srv)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	env.svc.SetClock(func() time.Time { return now })
	old := now.Add(-30 * 24 * time.Hour)
	paused := env.seedConnection(t, "item-resume", "token-resume", map[string]any{
		"sync_paused": true, "reauth_reminder_days": 7, "last_synced_at": old, "last_complete_sync_at": old,
	})
	other := env.seedConnection(t, "item-resume-other", "token-resume-other", map[string]any{
		"sync_paused": true, "reauth_reminder_days": 3, "last_synced_at": old, "last_complete_sync_at": old,
	})
	var alerts recordingNotifier
	env.svc.WithNotifier(&alerts)

	if err := env.svc.SyncItem(context.Background(), env.userID, paused.PlaidItemID); err != nil {
		t.Fatalf("manual sync while paused: %v", err)
	}
	synced := env.reload(t, paused.ID)
	if !synced.SyncPaused || synced.LastCompleteSyncAt == nil || !synced.LastCompleteSyncAt.Equal(now) {
		t.Fatalf("after manual sync: paused=%v complete=%v", synced.SyncPaused, synced.LastCompleteSyncAt)
	}
	if kept := env.reload(t, other.ID); !kept.LastCompleteSyncAt.Equal(old) || kept.ReauthReminderDays != 3 || !kept.SyncPaused {
		t.Fatalf("the other connection changed: %+v", kept)
	}

	resume := false
	if _, err := env.svc.UpdateItemPreferences(context.Background(), env.userID, paused.PlaidItemID, plaidsvc.ItemPreferences{SyncPaused: &resume}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	bank.setReauth("token-resume", true)
	scheduler := plaidsvc.NewSyncScheduler(env.svc, env.items, env.accounts).WithPause(0)
	now = now.Add(6 * 24 * time.Hour)
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 0 {
		t.Fatalf("reminded %d times within 7 days of the manual sync", got)
	}
	now = now.Add(24*time.Hour + time.Second)
	scheduler.RunOnce(context.Background())
	if got := len(alerts.snapshot()); got != 1 {
		t.Fatalf("after 7 days got %d alerts, want 1", got)
	}
}
