package plaid_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
)

// TestService_SyncTransactions_ConcurrentTwoUsersIsolated runs two users'
// Plaid transaction syncs at the same time against one shared database. The
// fake provider holds each /transactions/sync request at a barrier until both
// users' requests have arrived (with a timeout, not a sleep), proving the
// syncs overlap, then returns distinct accounts, transactions and cursors.
func TestService_SyncTransactions_ConcurrentTwoUsersIsolated(t *testing.T) {
	g := openPlaidTestDB(t)
	userA := seedPlaidTestUser(t, g)
	userB := seedPlaidTestUser(t, g)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	tokenA := "access-conc-a-" + suffix
	tokenB := "access-conc-b-" + suffix
	plaidAcctA := "pacct-conc-a-" + suffix
	plaidAcctB := "pacct-conc-b-" + suffix
	itemIDA := "item-conc-a-" + suffix
	itemIDB := "item-conc-b-" + suffix
	priorID := "ptx-conc-prior-" + suffix
	newID := "ptx-conc-new-" + suffix
	cursorABefore := "cursor-conc-a-before-" + suffix
	cursorBBefore := "cursor-conc-b-before-" + suffix
	cursorAAfter := "cursor-conc-a-after-" + suffix
	cursorBAfter := "cursor-conc-b-after-" + suffix
	priorIDA := priorID + "-a"
	priorIDB := priorID + "-b"
	newIDA := newID + "-a"
	newIDB := newID + "-b"

	acctA := &model.Account{
		UserID: userA, Name: "A Checking", InstitutionSlug: "ins_test",
		AccountType: "checking", Currency: "USD",
		PlaidAccountID: ptr(plaidAcctA), IsActive: true,
	}
	acctB := &model.Account{
		UserID: userB, Name: "B Checking", InstitutionSlug: "ins_test",
		AccountType: "checking", Currency: "USD",
		PlaidAccountID: ptr(plaidAcctB), IsActive: true,
	}
	if err := g.Create(acctA).Error; err != nil {
		t.Fatalf("seed account A: %v", err)
	}
	if err := g.Create(acctB).Error; err != nil {
		t.Fatalf("seed account B: %v", err)
	}

	for _, seed := range []struct {
		userID int64
		acctID int64
		extID  string
		desc   string
	}{
		{userA, acctA.ID, priorIDA, "A prior charge"},
		{userB, acctB.ID, priorIDB, "B prior charge"},
	} {
		row := &model.Transaction{
			UserID: seed.userID, AccountID: seed.acctID,
			Amount: decimal.NewFromFloat(-5.00), Description: ptr(seed.desc),
			TransactionDate: mustDate("2026-05-01"), Source: "plaid",
			PlaidTransactionID: ptr(seed.extID), ExternalID: ptr(seed.extID),
		}
		if err := g.Create(row).Error; err != nil {
			t.Fatalf("seed prior transaction %s: %v", seed.extID, err)
		}
	}

	var (
		mu         sync.Mutex
		seenTokens = map[string]bool{}
		seenCursor = map[string][]string{}
		tokenOrder []string
	)
	bothArrived := make(chan struct{})
	var closeBoth sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/transactions/sync" {
			t.Errorf("unexpected Plaid call: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusInternalServerError)
			return
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		token, _ := body["access_token"].(string)
		cursor, _ := body["cursor"].(string)

		mu.Lock()
		seenCursor[token] = append(seenCursor[token], cursor)
		if !seenTokens[token] {
			seenTokens[token] = true
			tokenOrder = append(tokenOrder, token)
		}
		count := len(seenTokens)
		mu.Unlock()
		if count == 2 {
			closeBoth.Do(func() { close(bothArrived) })
		}

		select {
		case <-bothArrived:
		case <-time.After(10 * time.Second):
			t.Errorf("provider requests did not overlap before timeout: saw tokens %v", tokenOrder)
			http.Error(w, "requests did not overlap", http.StatusGatewayTimeout)
			return
		}

		var (
			txnID   string
			acctID  string
			name    string
			next    string
			request string
		)
		switch token {
		case tokenA:
			txnID, acctID, name = newIDA, plaidAcctA, "A concurrent charge"
			next, request = cursorAAfter, "req-conc-a"
		case tokenB:
			txnID, acctID, name = newIDB, plaidAcctB, "B concurrent charge"
			next, request = cursorBAfter, "req-conc-b"
		default:
			t.Errorf("unexpected access_token %q", token)
			http.Error(w, "unexpected token", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"added": []map[string]any{{
				"transaction_id":    txnID,
				"account_id":        acctID,
				"amount":            12.34,
				"iso_currency_code": "USD",
				"name":              name,
				"date":              "2026-05-15",
				"pending":           false,
			}},
			"modified":    []any{},
			"removed":     []any{},
			"next_cursor": next,
			"has_more":    false,
			"request_id":  request,
		})
	}))
	t.Cleanup(srv.Close)

	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	encA, _ := box.Encrypt([]byte(tokenA))
	encB, _ := box.Encrypt([]byte(tokenB))
	itemRepo := repository.NewPlaidItemRepository(g)
	itemA := &model.PlaidItem{
		UserID: userA, PlaidItemID: itemIDA, AccessTokenEnc: encA,
		Status: "active", Cursor: ptr(cursorABefore),
	}
	itemB := &model.PlaidItem{
		UserID: userB, PlaidItemID: itemIDB, AccessTokenEnc: encB,
		Status: "active", Cursor: ptr(cursorBBefore),
	}
	if err := itemRepo.Create(context.Background(), itemA); err != nil {
		t.Fatalf("seed item A: %v", err)
	}
	if err := itemRepo.Create(context.Background(), itemB); err != nil {
		t.Fatalf("seed item B: %v", err)
	}
	acctRepo := repository.NewAccountRepository(g)
	txRepo := repository.NewTransactionRepository(g)
	piiSvc := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, acctRepo, repository.NewAssetRepository(g), repository.NewPositionRepository(g)))
	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, nil, g)

	type outcome struct {
		res plaidsvc.SyncTransactionsResult
		err error
	}
	outA := make(chan outcome, 1)
	outB := make(chan outcome, 1)
	start := make(chan struct{})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	go func() {
		<-start
		res, err := svc.SyncTransactions(ctx, userA, itemIDA)
		outA <- outcome{res, err}
	}()
	go func() {
		<-start
		res, err := svc.SyncTransactions(ctx, userB, itemIDB)
		outB <- outcome{res, err}
	}()
	close(start)
	gotA, gotB := <-outA, <-outB

	for _, tc := range []struct {
		label string
		got   outcome
	}{
		{"A", gotA},
		{"B", gotB},
	} {
		if tc.got.err != nil {
			t.Fatalf("SyncTransactions %s: %v", tc.label, tc.got.err)
		}
		if tc.got.res.Inserted != 1 || tc.got.res.Modified != 0 || tc.got.res.Removed != 0 {
			t.Errorf("SyncTransactions %s = %+v, want inserted=1 modified=0 removed=0", tc.label, tc.got.res)
		}
	}

	// Both requests reached the provider while the first was still waiting,
	// and each carried its own user's stored cursor.
	if len(tokenOrder) != 2 || !seenTokens[tokenA] || !seenTokens[tokenB] {
		t.Errorf("provider token order = %v, want both %q and %q to overlap", tokenOrder, tokenA, tokenB)
	}
	for token, want := range map[string]string{tokenA: cursorABefore, tokenB: cursorBBefore} {
		if got := seenCursor[token]; len(got) != 1 || got[0] != want {
			t.Errorf("cursor sent for token %q = %v, want [%q]", token, got, want)
		}
	}

	for _, w := range []struct {
		label      string
		userID     int64
		acctID     int64
		itemID     string
		priorID    string
		newID      string
		nextCursor string
		otherNewID string
		otherAcct  int64
	}{
		{"A", userA, acctA.ID, itemIDA, priorIDA, newIDA, cursorAAfter, newIDB, acctB.ID},
		{"B", userB, acctB.ID, itemIDB, priorIDB, newIDB, cursorBAfter, newIDA, acctA.ID},
	} {
		var rows []model.Transaction
		if err := g.Where("user_id = ?", w.userID).Find(&rows).Error; err != nil {
			t.Fatalf("list %s transactions: %v", w.label, err)
		}
		if len(rows) != 2 {
			t.Fatalf("user %s transaction count = %d, want 2 (one prior + one synced)", w.label, len(rows))
		}
		byID := map[string]model.Transaction{}
		for _, row := range rows {
			if row.UserID != w.userID {
				t.Errorf("user %s row %d has user_id %d, want %d", w.label, row.ID, row.UserID, w.userID)
			}
			if row.AccountID != w.acctID {
				t.Errorf("user %s row %d has account_id %d, want %d (own account)", w.label, row.ID, row.AccountID, w.acctID)
			}
			if row.AccountID == w.otherAcct {
				t.Errorf("user %s row %d leaked into other user's account %d", w.label, row.ID, row.AccountID)
			}
			if row.PlaidTransactionID == nil || row.ExternalID == nil {
				t.Fatalf("user %s row %d missing Plaid source id", w.label, row.ID)
			}
			if *row.ExternalID != *row.PlaidTransactionID {
				t.Errorf("user %s row %d external_id %q != plaid_transaction_id %q", w.label, row.ID, *row.ExternalID, *row.PlaidTransactionID)
			}
			if *row.PlaidTransactionID == w.otherNewID {
				t.Errorf("user %s received other user's transaction %q", w.label, w.otherNewID)
			}
			byID[*row.PlaidTransactionID] = row
		}
		if _, ok := byID[w.priorID]; !ok {
			t.Errorf("user %s prior transaction %q missing", w.label, w.priorID)
		}
		synced, ok := byID[w.newID]
		if !ok {
			t.Fatalf("user %s synced transaction %q missing; rows=%v", w.label, w.newID, byID)
		}
		if !synced.Amount.Equal(decimal.NewFromFloat(-12.34)) {
			t.Errorf("user %s synced amount = %s, want -12.34", w.label, synced.Amount)
		}
		if len(byID) != 2 {
			t.Errorf("user %s distinct plaid transaction ids = %d, want 2", w.label, len(byID))
		}

		var cross int64
		if err := g.Model(&model.Transaction{}).
			Where("plaid_transaction_id = ? AND user_id <> ?", w.newID, w.userID).
			Count(&cross).Error; err != nil {
			t.Fatalf("cross-check %s transaction: %v", w.label, err)
		}
		if cross != 0 {
			t.Errorf("user %s synced transaction appears under another user (%d rows)", w.label, cross)
		}

		item, err := itemRepo.GetByPlaidItemID(context.Background(), w.userID, w.itemID)
		if err != nil {
			t.Fatalf("fetch %s item: %v", w.label, err)
		}
		if item.Cursor == nil || *item.Cursor != w.nextCursor {
			t.Errorf("user %s cursor = %v, want %q", w.label, item.Cursor, w.nextCursor)
		}
		if item.LastSyncStatus != "ok" {
			t.Errorf("user %s item last_sync_status = %q, want ok", w.label, item.LastSyncStatus)
		}
	}
}

// TestSyncScheduler_RunOnce_ConcurrentExistingErrorAndReauthWithNormalUser
// extends the skip/failure isolation coverage: an item already in "error"
// (still retried by policy) and one in "reauth_required" (skipped) come
// before a normal user's item in scheduler order. In the same pass the
// normal item must still sync exactly once and write only its owner's row;
// the failed item is retried normally on the next pass and the reauth item
// stays skipped without any provider call.
func TestSyncScheduler_RunOnce_ConcurrentExistingErrorAndReauthWithNormalUser(t *testing.T) {
	g := openPlaidTestDB(t)
	userErr := seedPlaidTestUser(t, g)
	userReauth := seedPlaidTestUser(t, g)
	userNormal := seedPlaidTestUser(t, g)

	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	tokenErr := "access-conc-err-" + suffix
	tokenReauth := "access-conc-reauth-" + suffix
	tokenNormal := "access-conc-ok-" + suffix

	for _, tc := range []struct {
		userID int64
		token  string
	}{
		{userErr, tokenErr},
		{userReauth, tokenReauth},
		{userNormal, tokenNormal},
	} {
		acct := &model.Account{
			UserID: tc.userID, Name: "Checking", InstitutionSlug: "ins_test",
			AccountType: "checking", Currency: "USD",
			PlaidAccountID: strp(keyedAccountID(tc.token)), IsActive: true,
		}
		if err := g.Create(acct).Error; err != nil {
			t.Fatalf("seed account for user %d: %v", tc.userID, err)
		}
	}

	var (
		mu          sync.Mutex
		txCalls     = map[string]int{}
		accountCall = map[string]int{}
		txOrder     []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		token, _ := body["access_token"].(string)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/accounts/get":
			mu.Lock()
			accountCall[token]++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"accounts": []map[string]any{{
					"account_id": keyedAccountID(token),
					"name":       "Scheduler Test Checking",
					"type":       "depository",
					"subtype":    "checking",
					"mask":       "0000",
					"balances":   map[string]any{"current": 0, "iso_currency_code": "USD"},
				}},
				"item":       map[string]any{"item_id": "item-" + token, "products": []any{"transactions"}},
				"request_id": "req-accts-" + token,
			})
		case "/identity/get":
			http.Error(w, "identity not supported", http.StatusBadRequest)
		case "/transactions/sync":
			mu.Lock()
			txCalls[token]++
			txOrder = append(txOrder, token)
			mu.Unlock()
			if token == tokenErr {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error_type": "API_ERROR",
					"error_code": "INTERNAL_SERVER_ERROR",
					"request_id": "req-conc-fail",
				})
				return
			}
			if token != tokenNormal {
				t.Errorf("unexpected transactions/sync token %q", token)
				http.Error(w, "unexpected token", http.StatusBadRequest)
				return
			}
			cursor, _ := body["cursor"].(string)
			if cursor != "" && cursor != "cursor-"+token {
				t.Errorf("normal item cursor = %q, want empty or cursor-%s", cursor, token)
			}
			if cursor == "cursor-"+token {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"added": []any{}, "modified": []any{}, "removed": []any{},
					"next_cursor": "cursor-" + token, "has_more": false,
					"request_id": "req-conc-empty",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"added": []map[string]any{{
					"transaction_id":    "ptx-" + token,
					"account_id":        keyedAccountID(token),
					"amount":            9.99,
					"iso_currency_code": "USD",
					"name":              "Scheduler Concurrent Txn",
					"date":              "2026-06-01",
					"pending":           false,
				}},
				"modified": []any{}, "removed": []any{},
				"next_cursor": "cursor-" + token, "has_more": false,
				"request_id": "req-conc-ok",
			})
		default:
			t.Errorf("unexpected Plaid call: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}
	}))
	t.Cleanup(srv.Close)

	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	itemRepo := repository.NewPlaidItemRepository(g)
	acctRepo := repository.NewAccountRepository(g)
	txRepo := repository.NewTransactionRepository(g)
	piiSvc := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, acctRepo, repository.NewAssetRepository(g), repository.NewPositionRepository(g)))
	encErr, _ := box.Encrypt([]byte(tokenErr))
	encReauth, _ := box.Encrypt([]byte(tokenReauth))
	encNormal, _ := box.Encrypt([]byte(tokenNormal))
	itemErr := &model.PlaidItem{UserID: userErr, PlaidItemID: "item-conc-err-" + suffix, AccessTokenEnc: encErr, Status: "active", LastSyncStatus: "error", LastSyncError: strp("previous outage")}
	itemReauth := &model.PlaidItem{UserID: userReauth, PlaidItemID: "item-conc-reauth-" + suffix, AccessTokenEnc: encReauth, Status: "active", LastSyncStatus: "reauth_required", LastSyncError: strp("reconnect")}
	itemNormal := &model.PlaidItem{UserID: userNormal, PlaidItemID: "item-conc-ok-" + suffix, AccessTokenEnc: encNormal, Status: "active"}
	// Creation order sets item id order: error, reauth, normal.
	for _, it := range []*model.PlaidItem{itemErr, itemReauth, itemNormal} {
		if err := itemRepo.Create(context.Background(), it); err != nil {
			t.Fatalf("seed item %s: %v", it.PlaidItemID, err)
		}
	}
	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo, repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g), piiSvc, nil, g)
	scheduler := plaidsvc.NewSyncScheduler(svc, itemRepo, acctRepo).WithPause(0)

	res := scheduler.RunOnce(context.Background())
	if res.Synced != 1 || res.Failed != 1 || res.Skipped != 1 {
		t.Fatalf("first RunOnce = %+v, want {Synced:1 Failed:1 Skipped:1}", res)
	}
	mu.Lock()
	firstOrder := append([]string(nil), txOrder...)
	firstTX := map[string]int{tokenErr: txCalls[tokenErr], tokenNormal: txCalls[tokenNormal], tokenReauth: txCalls[tokenReauth]}
	firstAccounts := map[string]int{tokenErr: accountCall[tokenErr], tokenNormal: accountCall[tokenNormal], tokenReauth: accountCall[tokenReauth]}
	mu.Unlock()
	if len(firstOrder) != 2 || firstOrder[0] != tokenErr || firstOrder[1] != tokenNormal {
		t.Fatalf("first-pass provider call order = %v, want [failed-normal %q, normal %q]", firstOrder, tokenErr, tokenNormal)
	}
	if firstTX[tokenErr] != 1 || firstTX[tokenNormal] != 1 || firstTX[tokenReauth] != 0 {
		t.Errorf("first-pass transaction calls = %v, want error=1 normal=1 reauth=0", firstTX)
	}
	if firstAccounts[tokenErr] != 1 || firstAccounts[tokenNormal] != 1 || firstAccounts[tokenReauth] != 0 {
		t.Errorf("first-pass account calls = %v, want error=1 normal=1 reauth=0", firstAccounts)
	}

	checkItem := func(wantStatus string, item *model.PlaidItem, wantCursor *string) model.PlaidItem {
		t.Helper()
		got, err := itemRepo.GetByPlaidItemID(context.Background(), item.UserID, item.PlaidItemID)
		if err != nil {
			t.Fatalf("re-fetch %s: %v", item.PlaidItemID, err)
		}
		if got.LastSyncStatus != wantStatus {
			t.Errorf("%s last_sync_status = %q, want %q", item.PlaidItemID, got.LastSyncStatus, wantStatus)
		}
		if wantCursor == nil && got.Cursor != nil {
			t.Errorf("%s cursor = %q, want nil", item.PlaidItemID, *got.Cursor)
		}
		if wantCursor != nil && (got.Cursor == nil || *got.Cursor != *wantCursor) {
			t.Errorf("%s cursor = %v, want %q", item.PlaidItemID, got.Cursor, *wantCursor)
		}
		return *got
	}
	checkItem("error", itemErr, nil)
	checkItem("reauth_required", itemReauth, nil)
	normalItem := checkItem("ok", itemNormal, strp("cursor-"+tokenNormal))
	if normalItem.LastSyncedAt == nil {
		t.Errorf("normal item last_synced_at = nil, want set")
	}

	flowCount := func(userID int64) int64 {
		t.Helper()
		var count int64
		if err := g.Model(&model.Transaction{}).Where("user_id = ? AND kind = ?", userID, model.KindFlow).Count(&count).Error; err != nil {
			t.Fatalf("count flow rows for user %d: %v", userID, err)
		}
		return count
	}
	if got := flowCount(userErr); got != 0 {
		t.Errorf("failed user flow rows = %d, want 0", got)
	}
	if got := flowCount(userReauth); got != 0 {
		t.Errorf("reauth user flow rows = %d, want 0", got)
	}
	if got := flowCount(userNormal); got != 1 {
		t.Fatalf("normal user flow rows = %d, want 1", got)
	}
	var normalRows []model.Transaction
	if err := g.Where("user_id = ? AND kind = ?", userNormal, model.KindFlow).Find(&normalRows).Error; err != nil {
		t.Fatalf("fetch normal flow rows: %v", err)
	}
	normalRow := normalRows[0]
	if normalRow.PlaidTransactionID == nil || *normalRow.PlaidTransactionID != "ptx-"+tokenNormal {
		t.Errorf("normal row plaid_transaction_id = %v, want ptx-%s", normalRow.PlaidTransactionID, tokenNormal)
	}
	if !normalRow.Amount.Equal(decimal.NewFromFloat(-9.99)) {
		t.Errorf("normal row amount = %s, want -9.99", normalRow.Amount)
	}
	var normalAcct model.Account
	if err := g.First(&normalAcct, normalRow.AccountID).Error; err != nil {
		t.Fatalf("load normal row account: %v", err)
	}
	if normalAcct.UserID != userNormal {
		t.Errorf("normal row account owner = %d, want %d", normalAcct.UserID, userNormal)
	}

	// Next pass keeps the normal retry policy: the existing-error item is
	// tried once more, reauth stays skipped, and the normal item still has
	// exactly its one row.
	res = scheduler.RunOnce(context.Background())
	if res.Synced != 1 || res.Failed != 1 || res.Skipped != 1 {
		t.Fatalf("second RunOnce = %+v, want {Synced:1 Failed:1 Skipped:1}", res)
	}
	mu.Lock()
	secondOrder := append([]string(nil), txOrder...)
	secondTX := map[string]int{tokenErr: txCalls[tokenErr], tokenNormal: txCalls[tokenNormal], tokenReauth: txCalls[tokenReauth]}
	mu.Unlock()
	if len(secondOrder) != 4 || secondOrder[2] != tokenErr || secondOrder[3] != tokenNormal {
		t.Errorf("two-pass provider call order = %v, want [err, normal, err, normal]", secondOrder)
	}
	if secondTX[tokenErr] != 2 || secondTX[tokenNormal] != 2 || secondTX[tokenReauth] != 0 {
		t.Errorf("two-pass transaction calls = %v, want error=2 normal=2 reauth=0", secondTX)
	}
	if got := flowCount(userNormal); got != 1 {
		t.Errorf("normal user flow rows after retry pass = %d, want 1", got)
	}
	checkItem("error", itemErr, nil)
	checkItem("reauth_required", itemReauth, nil)
	checkItem("ok", itemNormal, strp("cursor-"+tokenNormal))
}
