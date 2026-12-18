package plaid_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestService_SyncTransactions_ReconcilesCashPosition(t *testing.T) {
	g := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, g)
	usdID := testutil.LookupUSDAssetID(t, g)
	ctx := context.Background()

	const plaidAcctID = "pacct-recon-cash-1"
	const plaidItemID = "item-recon-cash-1"
	acct := &model.Account{
		UserID:              userID,
		Name:                "Recon Checking",
		InstitutionSlug:     "ins_test",
		AccountType:         "checking",
		PrimaryQuoteAssetID: usdID,
		PlaidAccountID:      &[]string{plaidAcctID}[0],
		PlaidItemID:         &[]string{plaidItemID}[0],
		IsActive:            true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&model.AccountBalanceObservation{})
	})

	// SyncAccounts would have pinned the cash position to Plaid's balance.
	posRepo := repository.NewPositionRepository(g)
	if err := posRepo.Upsert(ctx, &model.Position{
		UserID:    userID,
		AccountID: acct.ID,
		AssetID:   usdID,
		Quantity:  decimal.NewFromInt(5000),
	}); err != nil {
		t.Fatalf("seed cash position: %v", err)
	}

	srv, _ := fakeTxnsSyncServer(t, plaidAcctID)
	client, _ := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: srv.URL})
	box, _ := crypto.NewSecretBox(newTestKey())
	itemRepo := repository.NewPlaidItemRepository(g)
	acctRepo := repository.NewAccountRepository(g)
	txRepo := repository.NewTransactionRepository(g)
	piiSvc := service.NewPIIService(repository.NewPIIRepository(g), nil)

	enc, _ := box.Encrypt([]byte("access-sandbox-fake"))
	item := &model.PlaidItem{
		UserID:         userID,
		PlaidItemID:    plaidItemID,
		AccessTokenEnc: enc,
		Status:         "active",
	}
	if err := itemRepo.Create(ctx, item); err != nil {
		t.Fatalf("seed item: %v", err)
	}

	svc := plaidsvc.NewService(client, box, itemRepo, acctRepo, txRepo,
		repository.NewPlaidSyncErrorRepository(g), repository.NewAssetRepository(g),
		posRepo, piiSvc, nil, g)

	// First drain: flows net to -5.43 + 2000 - 12.50 = 1982.07.
	// opening_balance = 5000 − 1982.07 = 3017.93; fold must equal the
	// position quantity (5000).
	if _, err := svc.SyncTransactions(ctx, userID, plaidItemID); err != nil {
		t.Fatalf("SyncTransactions: %v", err)
	}

	if rec, err := service.ReconcilePosition(ctx, txRepo, repository.NewBalanceObservationRepository(g), userID, acct.ID, usdID, decimal.NewFromInt(5000), time.Now().UTC(), "plaid"); err != nil || rec == nil {
		t.Fatalf("first real report: %+v %v", rec, err)
	}
	fold, err := txRepo.FoldQuantity(ctx, userID, acct.ID, usdID)
	if err != nil {
		t.Fatalf("fold: %v", err)
	}
	if !fold.Equal(decimal.NewFromInt(5000)) {
		t.Errorf("fold = %s, want 5000 (== cash position)", fold)
	}

	var opening model.Transaction
	if err := g.Where("user_id = ? AND account_id = ? AND kind = ?",
		userID, acct.ID, model.KindOpeningBalance).First(&opening).Error; err != nil {
		t.Fatalf("expected an opening_balance row: %v", err)
	}
	if !opening.Amount.Equal(decimal.RequireFromString("3017.93")) {
		t.Errorf("opening_balance amount = %s, want 3017.93 (balance − Σflows)", opening.Amount)
	}
	if got := opening.TransactionDate.Format("2006-01-02"); got != "2026-04-30" {
		t.Errorf("opening balance date = %s, want earliest posted Plaid transaction (2026-04-30)", got)
	}
	if opening.Source != "system" {
		t.Errorf("opening_balance source = %q, want system", opening.Source)
	}

	// One observation recorded for the reported balance.
	obsRepo := repository.NewBalanceObservationRepository(g)
	obs, err := obsRepo.ListByAccountAsset(ctx, userID, acct.ID, usdID)
	if err != nil {
		t.Fatalf("list observations: %v", err)
	}
	if len(obs) != 1 || opening.CausedByObservationID == nil || *opening.CausedByObservationID != obs[0].ID {
		t.Fatalf("first opening is not linked to its balance observation: opening=%+v observations=%+v", opening, obs)
	}
	if !obs[0].AsOf.After(opening.TransactionDate) {
		t.Errorf("opening date %s should not move the balance observation at %s", opening.TransactionDate, obs[0].AsOf)
	}
	// Simulate an opening written by the old sync code at observation time.
	oldDay := obs[0].AsOf.UTC()
	if err := g.Model(&opening).Update("transaction_date", time.Date(oldDay.Year(), oldDay.Month(), oldDay.Day(), 0, 0, 0, 0, time.UTC)).Error; err != nil {
		t.Fatal(err)
	}

	// A stale position must not turn into a fresh report on a transactions-only drain.
	if err := posRepo.Upsert(ctx, &model.Position{
		UserID:    userID,
		AccountID: acct.ID,
		AssetID:   usdID,
		Quantity:  decimal.NewFromInt(5500),
	}); err != nil {
		t.Fatalf("re-pin cash position: %v", err)
	}
	if _, err := svc.SyncTransactions(ctx, userID, plaidItemID); err != nil {
		t.Fatalf("SyncTransactions #2: %v", err)
	}

	var repaired model.Transaction
	if err := g.First(&repaired, opening.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got := repaired.TransactionDate.Format("2006-01-02"); got != obs[0].AsOf.UTC().Format(time.DateOnly) {
		t.Errorf("empty drain moved old opening to %s", got)
	}
	if repaired.CausedByObservationID == nil || *repaired.CausedByObservationID != obs[0].ID ||
		!repaired.Amount.Equal(opening.Amount) {
		t.Error("aligning a legacy opening should preserve its amount and linked observation")
	}

	fold, err = txRepo.FoldQuantity(ctx, userID, acct.ID, usdID)
	if err != nil {
		t.Fatalf("fold #2: %v", err)
	}
	if !fold.Equal(decimal.NewFromInt(5000)) {
		t.Errorf("fold after drift = %s, want 5000", fold)
	}

	var adjustments []model.Transaction
	if err := g.Where("user_id = ? AND account_id = ? AND kind = ?",
		userID, acct.ID, model.KindAdjustment).Find(&adjustments).Error; err != nil {
		t.Fatalf("load adjustments: %v", err)
	}
	if len(adjustments) != 0 {
		t.Fatalf("adjustments = %+v, want no adjustment", adjustments)
	}

	// Idempotent: a third drain with the position unchanged adds no new
	// reconciling rows.
	if _, err := svc.SyncTransactions(ctx, userID, plaidItemID); err != nil {
		t.Fatalf("SyncTransactions #3: %v", err)
	}
	var reconCount int64
	if err := g.Model(&model.Transaction{}).
		Where("user_id = ? AND source = 'system'", userID).
		Count(&reconCount).Error; err != nil {
		t.Fatalf("count reconciling rows: %v", err)
	}
	if reconCount != 1 {
		t.Errorf("system reconciling rows = %d, want one opening", reconCount)
	}
}

func newOpeningService(t *testing.T, db *gorm.DB, userID int64, itemID, url string) *plaidsvc.Service {
	t.Helper()
	ctx := t.Context()
	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "test", Secret: "test", Env: url})
	if err != nil {
		t.Fatal(err)
	}
	box, err := crypto.NewSecretBox(newTestKey())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := box.Encrypt([]byte("synthetic-item"))
	if err != nil {
		t.Fatal(err)
	}
	items := repository.NewPlaidItemRepository(db)
	if err := items.Create(ctx, &model.PlaidItem{UserID: userID, PlaidItemID: itemID, AccessTokenEnc: encoded, Status: "active"}); err != nil {
		t.Fatal(err)
	}
	accounts := repository.NewAccountRepository(db)
	transactions := repository.NewTransactionRepository(db)
	positions := repository.NewPositionRepository(db)
	svc := plaidsvc.NewService(client, box, items, accounts, transactions, repository.NewPlaidSyncErrorRepository(db),
		repository.NewAssetRepository(db), positions, service.NewPIIService(repository.NewPIIRepository(db), nil), nil, db)
	return svc
}

func TestService_SyncItem_OpeningFollowsImportedHistory(t *testing.T) {
	db := openPlaidTestDB(t)
	ctx := t.Context()
	userID := seedPlaidTestUser(t, db)
	usdID := testutil.LookupUSDAssetID(t, db)
	const itemID, bankID, cardID = "date-history-item", "date-history-bank", "date-history-card"
	now := time.Now().UTC()
	recentDate := now.AddDate(0, 0, -7).Format(time.DateOnly)
	olderDate := now.AddDate(0, 0, -45).Format(time.DateOnly)

	account := func(id, kind, subtype string, balance int64) map[string]any {
		return map[string]any{"account_id": id, "type": kind, "subtype": subtype, "name": id,
			"balances": map[string]any{"iso_currency_code": "USD", "current": balance}}
	}
	activity := func(accountID, id, date string, amount int64) map[string]any {
		return map[string]any{"transaction_id": id, "account_id": accountID, "date": date,
			"name": "Synthetic transaction", "amount": amount, "iso_currency_code": "USD"}
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload any
		switch r.URL.Path {
		case "/accounts/get":
			payload = map[string]any{
				"accounts": []any{account(bankID, "depository", "checking", 100), account(cardID, "credit", "credit card", 50)},
				"item":     map[string]any{"item_id": itemID, "products": []string{"transactions"}},
			}
		case "/transactions/sync":
			var request struct{ Cursor string }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			added := []map[string]any{}
			cursor := "historical"
			switch request.Cursor {
			case "":
				pending := activity(cardID, "card-pending", recentDate, 8)
				pending["pending"] = true
				added = append(added, activity(bankID, "bank-recent", recentDate, 10), activity(cardID, "card-recent", recentDate, 10), pending)
				cursor = "recent-only"
			case "historical":
				cursor = "replayed"
			case "replayed":
				cursor = "after-edit"
				added = append(added, activity(cardID, "late-entry", olderDate, 4))
			case "recent-only":
				added = append(added, activity(bankID, "bank-earliest", olderDate, 25), activity(cardID, "card-earliest", olderDate, 5))
			}
			payload = map[string]any{"added": added, "modified": []any{}, "removed": []any{}, "next_cursor": cursor, "has_more": false}
		default:
			t.Errorf("unexpected Plaid request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(payload); err != nil {
			t.Error(err)
		}
	}))
	defer upstream.Close()

	svc := newOpeningService(t, db, userID, itemID, upstream.URL)
	accounts := repository.NewAccountRepository(db)
	transactions := repository.NewTransactionRepository(db)
	observations := repository.NewBalanceObservationRepository(db)

	assertOpening := func(externalID, date string, amount, current int64) model.Transaction {
		t.Helper()
		account, err := accounts.FindByPlaidAccountID(ctx, userID, externalID)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := transactions.ListReconciling(ctx, userID, account.ID)
		if err != nil || len(rows) != 1 || rows[0].Kind != model.KindOpeningBalance || rows[0].CausedByObservationID == nil {
			t.Fatalf("%s: want only an opening balance, got %+v: %v", externalID, rows, err)
		}
		opening := rows[0]
		if got := opening.TransactionDate.Format(time.DateOnly); got != date || !opening.Amount.Equal(decimal.NewFromInt(amount)) {
			t.Errorf("%s: opening = %s on %s, want %d on %s", externalID, opening.Amount, got, amount, date)
		}
		fold, err := transactions.FoldQuantity(ctx, userID, account.ID, usdID)
		if err != nil || !fold.Equal(decimal.NewFromInt(current)) {
			t.Errorf("%s: ledger balance = %s, want %d: %v", externalID, fold, current, err)
		}
		reported, err := service.NewReconciliationService(transactions, observations, accounts, 0.3).Report(ctx, userID, account.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, checkpoint := range reported.Checkpoints {
			if checkpoint.TransactionID != nil && *checkpoint.TransactionID == opening.ID {
				if checkpoint.AsOf.Format(time.DateOnly) != now.Format(time.DateOnly) ||
					!checkpoint.Ledger.Equal(decimal.NewFromInt(current)) || !checkpoint.Delta.Equal(opening.Amount) {
					t.Errorf("%s: opening's reconciliation checkpoint changed: %+v", externalID, checkpoint)
				}
				return opening
			}
		}
		t.Fatalf("%s: opening is missing its original observation", externalID)
		return model.Transaction{}
	}

	if err := svc.SyncItem(ctx, userID, itemID); err != nil {
		t.Fatal(err)
	}
	bankOpening := assertOpening(bankID, recentDate, 110, 100)
	cardOpening := assertOpening(cardID, recentDate, -40, -58)
	for _, stage := range []string{"older history", "empty replay"} {
		if err := svc.SyncItem(ctx, userID, itemID); err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
		// The earlier posted debit was included in the initial report. Moving it
		// out of the opening must leave that report and today’s total intact.
		if got := assertOpening(bankID, olderDate, 135, 100); got.ID != bankOpening.ID || *got.CausedByObservationID != *bankOpening.CausedByObservationID {
			t.Errorf("%s: bank opening was replaced instead of reusing its original observation", stage)
		}
		if got := assertOpening(cardID, olderDate, -35, -58); got.ID != cardOpening.ID || *got.CausedByObservationID != *cardOpening.CausedByObservationID {
			t.Errorf("%s: card opening was replaced instead of reusing its original observation", stage)
		}
	}

	// A later manual correction protects the opening even when the bank
	// delivers a different historical entry with the next cursor.
	if err := db.Exec(`INSERT INTO correction_receipts (user_id,operation_hash,request_digest,changes)
		VALUES (?,repeat('a',32)::bytea,repeat('b',32)::bytea,?::jsonb)`,
		userID, fmt.Sprintf(`[{"action":"opening","transaction_id":%d}]`, cardOpening.ID)).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&cardOpening).Update("amount", "-34").Error; err != nil {
		t.Fatal(err)
	}
	if err := svc.SyncItem(ctx, userID, itemID); err != nil {
		t.Fatal(err)
	}
	assertOpening(cardID, olderDate, -34, -61)

	// A backdated statement must not generate an offset.
	if err := db.Transaction(func(tx *gorm.DB) error {
		_, err := service.ReconcilePosition(ctx, repository.NewTransactionRepository(tx),
			repository.NewBalanceObservationRepository(tx), userID, bankOpening.AccountID, usdID,
			decimal.NewFromInt(130), now.AddDate(0, 0, -50).Truncate(24*time.Hour), "statement")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	between, err := transactions.FoldQuantityThrough(ctx, userID, bankOpening.AccountID, usdID, now.AddDate(0, 0, -40))
	if err != nil || !between.Equal(decimal.NewFromInt(110)) {
		t.Errorf("balance between first flow and first observation = %s, want 110: %v", between, err)
	}
	fold, err := transactions.FoldQuantity(ctx, userID, bankOpening.AccountID, usdID)
	if err != nil || !fold.Equal(decimal.NewFromInt(100)) {
		t.Errorf("current balance after backdated statement = %s, want 100: %v", fold, err)
	}
}

func TestCardOpening_CorrectedSettlement(t *testing.T) {
	for _, tc := range []struct {
		name       string
		removeHold bool
	}{
		{"hold removed before correction", true},
		{"hold still present", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := openPlaidTestDB(t)
			user := seedPlaidTestUser(t, db)
			t.Cleanup(func() {
				if err := db.Unscoped().Where("user_id = ?", user).Delete(&model.PlaidSyncError{}).Error; err != nil {
					t.Error(err)
				}
			})
			date := time.Now().UTC().AddDate(0, 0, -3).Format(time.DateOnly)
			var round atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				n := round.Load()
				switch r.URL.Path {
				case "/accounts/get":
					balance := 50
					if n > 0 {
						balance = 55
					}
					fmt.Fprintf(w, `{"accounts":[{"account_id":"card","name":"Card","type":"credit","subtype":"credit card","balances":{"current":%d,"iso_currency_code":"USD"}}],"item":{"item_id":"settle","products":["transactions"]}}`, balance)
				case "/transactions/sync":
					added, modified, removed := []any{}, []any{}, []any{}
					charge := map[string]any{"transaction_id": "posted", "pending_transaction_id": "hold", "account_id": "card", "date": date, "name": "Charge", "amount": 5, "iso_currency_code": "USD"}
					switch n {
					case 0:
						added = append(added, map[string]any{"transaction_id": "recent", "account_id": "card", "date": date, "name": "Recent", "amount": 10, "iso_currency_code": "USD"})
						delete(charge, "pending_transaction_id")
						charge["transaction_id"], charge["pending"] = "hold", true
						added = append(added, charge)
					case 1:
						charge["amount"] = 1_000_000_000_000 // exceeds ledger precision
						added = append(added, charge)
						if tc.removeHold {
							removed = append(removed, map[string]string{"transaction_id": "hold", "account_id": "card"})
						}
					default:
						modified = append(modified, charge)
					}
					if err := json.NewEncoder(w).Encode(map[string]any{"added": added, "modified": modified, "removed": removed, "next_cursor": fmt.Sprint(n + 1), "has_more": false}); err != nil {
						t.Error(err)
					}
				default:
					t.Errorf("unexpected path %s", r.URL.Path)
				}
			}))
			defer upstream.Close()
			svc := newOpeningService(t, db, user, "settle", upstream.URL)
			rows := repository.NewTransactionRepository(db)
			var hold model.Transaction
			for i := int32(0); i < 4; i++ {
				round.Store(i)
				if err := svc.SyncItem(ctx, user, "settle"); err != nil {
					t.Fatal(err)
				}
				switch i {
				case 0:
					if err := db.Where("user_id = ? AND plaid_transaction_id = ?", user, "hold").First(&hold).Error; err != nil || !hold.Pending {
						t.Fatalf("missing initial hold: %v", err)
					}
				case 1:
					item, err := repository.NewPlaidItemRepository(db).GetByPlaidItemID(ctx, user, "settle")
					if err != nil || item.LastSyncStatus != "ok_with_errors" {
						t.Fatalf("expected failed settlement, got %+v: %v", item, err)
					}
					continue
				default:
					reports, err := repository.NewBalanceObservationRepository(db).ListByAccountAsset(ctx, user, hold.AccountID, hold.AssetID)
					if err != nil || len(reports) == 0 || reports[0].ObservedQuantity.String() != "-55" {
						t.Fatalf("round %d: missing bank report of -55: %v", i, err)
					}
					var posted model.Transaction
					err = db.Where("user_id = ? AND plaid_transaction_id = ?", user, "posted").First(&posted).Error
					if err != nil || posted.ID != hold.ID || posted.Pending {
						t.Errorf("round %d: expected hold %d to settle, got %d pending=%v: %v", i, hold.ID, posted.ID, posted.Pending, err)
					}
				}
				total, err := rows.FoldQuantity(ctx, user, hold.AccountID, hold.AssetID)
				if err != nil || total.String() != "-55" {
					t.Errorf("round %d: ledger %s, want -55: %v", i, total, err)
				}
				entries, err := rows.ListReconciling(ctx, user, hold.AccountID)
				if err != nil || len(entries) != 1 || entries[0].Kind != model.KindOpeningBalance || entries[0].Amount.String() != "-40" {
					t.Errorf("round %d: expected one unchanged -40 opening, got %+v: %v", i, entries, err)
				}
			}
		})
	}
}

func TestCardOpening_LateHistory(t *testing.T) {
	for _, tc := range []struct {
		name, action, wantOpening, wantTotal string
		legacy, unseenPending                bool
		chargeDaysAgo                        int
	}{
		{"unknown pending predecessor", "", "-35", "-50", false, true, 30},
		{"confirmed match", "match", "-35", "-50", false, false, 30},
		{"after matched close", "match", "-40", "-55", false, false, 1},
		{"legacy implicit zero", "", "5", "-50", true, false, 30},
		{"confirmed adjustment", "adjustment", "-40", "-57", false, false, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openPlaidTestDB(t)
			ctx := t.Context()
			user := seedPlaidTestUser(t, db)
			now := time.Now().UTC()
			day := func(days int) string { return now.AddDate(0, 0, -days).Format(time.DateOnly) }
			var round atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				n := round.Load()
				switch r.URL.Path {
				case "/accounts/get":
					report := "50"
					if tc.legacy && n == 0 {
						report = "null"
					}
					fmt.Fprintf(w, `{"accounts":[{"account_id":"card","name":"Card","type":"credit","subtype":"credit card","balances":{"current":%s,"iso_currency_code":"USD"}}],"item":{"item_id":"late","products":["transactions"]}}`, report)
				case "/transactions/sync":
					entry := map[string]any{"account_id": "card", "name": "Charge", "iso_currency_code": "USD", "transaction_id": "recent", "date": day(7), "amount": 10}
					if tc.legacy {
						entry["amount"] = 50
					}
					if n > 0 {
						entry["transaction_id"], entry["date"], entry["amount"] = "old", day(tc.chargeDaysAgo), 5
						if tc.unseenPending {
							entry["pending_transaction_id"] = "never-imported"
						}
					}
					if err := json.NewEncoder(w).Encode(map[string]any{"added": []any{entry}, "modified": []any{}, "removed": []any{}, "next_cursor": fmt.Sprint(n + 1), "has_more": false}); err != nil {
						t.Error(err)
					}
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
			}))
			defer upstream.Close()
			svc := newOpeningService(t, db, user, "late", upstream.URL)
			if err := svc.SyncItem(ctx, user, "late"); err != nil {
				t.Fatal(err)
			}
			accounts := repository.NewAccountRepository(db)
			rows := repository.NewTransactionRepository(db)
			obs := repository.NewBalanceObservationRepository(db)
			a, err := accounts.FindByPlaidAccountID(ctx, user, "card")
			if err != nil {
				t.Fatal(err)
			}
			asset := a.PrimaryQuoteAssetID
			if tc.legacy {
				opening, err := service.ReconcilePosition(ctx, rows, obs, user, a.ID, asset, decimal.NewFromInt(-50), now, "plaid")
				if err != nil || opening != nil {
					t.Fatalf("legacy opening %+v: %v", opening, err)
				}
			}
			first, err := obs.ListByAccountAsset(ctx, user, a.ID, asset)
			if err != nil || len(first) != 1 {
				t.Fatalf("first report %+v: %v", first, err)
			}
			if tc.action != "" {
				details := service.NewAccountService(db, accounts, repository.NewAssetRepository(db), repository.NewPositionRepository(db))
				in := service.CardStatementInput{Day: day(3), Balance: "-50"}
				if tc.action == "adjustment" {
					in.Balance = "-52"
				}
				preview, err := details.CardStatement(ctx, user, a.ID, in)
				if err != nil {
					t.Fatal(err)
				}
				in.Action, in.Version, in.Confirmed = tc.action, preview.Version, true
				if _, err := details.CardStatement(ctx, user, a.ID, in); err != nil {
					t.Fatal(err)
				}
			}
			for i := int32(1); i <= 2; i++ {
				round.Store(i)
				if err := svc.SyncItem(ctx, user, "late"); err != nil {
					t.Fatal(err)
				}
				total, err := rows.FoldQuantity(ctx, user, a.ID, asset)
				if err != nil || total.String() != tc.wantTotal {
					t.Errorf("round %d: ledger %s, want %s: %v", i, total, tc.wantTotal, err)
				}
				entries, err := rows.ListReconciling(ctx, user, a.ID)
				wantEntries := 1
				if tc.action == "adjustment" {
					wantEntries++
				}
				if err != nil || len(entries) != wantEntries || entries[0].Kind != model.KindOpeningBalance ||
					entries[0].Amount.String() != tc.wantOpening || entries[0].CausedByObservationID == nil || *entries[0].CausedByObservationID != first[0].ID {
					t.Fatalf("round %d: opening should be %s against first report, got %+v: %v", i, tc.wantOpening, entries, err)
				}
				if tc.action != "" {
					report, err := service.NewReconciliationService(rows, obs, accounts, 0.3).Report(ctx, user, a.ID)
					if err != nil {
						t.Fatal(err)
					}
					found := false
					for _, cp := range report.Checkpoints {
						if cp.Resolution != nil && cp.Resolution.Action == tc.action {
							found = true
							if tc.action == "match" && !cp.Difference.IsZero() {
								t.Errorf("matched statement changed: %+v", cp)
							}
						}
					}
					if !found {
						t.Fatal("missing owner decision")
					}
				}
			}
		})
	}
}

func TestCardOpening_ExistingMissingReportAndDecision(t *testing.T) {
	db := openPlaidTestDB(t)
	ctx := t.Context()
	user := seedPlaidTestUser(t, db)
	day := time.Now().UTC().AddDate(0, 0, -4).Format(time.DateOnly)
	older := time.Now().UTC().AddDate(0, 0, -30).Format(time.DateOnly)
	const item = "existing-card"
	var round atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		n := round.Load()
		switch r.URL.Path {
		case "/accounts/get":
			balance := "null"
			if n > 0 {
				balance = "0"
			}
			fmt.Fprintf(w, `{"accounts":[{"account_id":"existing","name":"Card","type":"credit","subtype":"credit card","balances":{"current":%s,"iso_currency_code":"USD"}}],"item":{"item_id":"existing-card","products":["transactions"]}}`, balance)
		case "/transactions/sync":
			added, removed := []any{}, []any{}
			add := func(id, date string, amount int, pending bool) {
				added = append(added, map[string]any{"transaction_id": id, "account_id": "existing", "date": date, "amount": amount, "pending": pending, "name": "Sample", "iso_currency_code": "USD"})
			}
			switch n {
			case 0:
				add("posted", day, 40, false)
				add("pending", day, 8, true)
				add("refund", day, -3, true)
			case 2:
				add("history", older, 10, false)
			case 3:
				for _, id := range []string{"pending", "refund"} {
					removed = append(removed, map[string]string{"transaction_id": id, "account_id": "existing"})
				}
			case 4:
				add("later", older, 6, false)
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"added": added, "modified": []any{}, "removed": removed, "next_cursor": fmt.Sprint(n + 1), "has_more": false, "transactions_update_status": "INITIAL_UPDATE_COMPLETE"}); err != nil {
				t.Error(err)
			}
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	svc := newOpeningService(t, db, user, item, upstream.URL)
	accounts := repository.NewAccountRepository(db)
	rows := repository.NewTransactionRepository(db)
	obs := repository.NewBalanceObservationRepository(db)
	positions := repository.NewPositionRepository(db)
	assets := repository.NewAssetRepository(db)
	details := service.NewAccountService(db, accounts, assets, positions).WithValuation(
		valuation.NewService(positions, repository.NewPriceRepository(db), assets, accounts)).WithBalanceObservationRepo(obs).WithReconciliation(service.NewReconciliationService(rows, obs, accounts, 0.3))
	for i, want := range []string{"-45", "-5", "-5", "0", "-10"} {
		round.Store(int32(i))
		if err := svc.SyncItem(ctx, user, item); err != nil {
			t.Fatal(err)
		}
		a, err := accounts.FindByPlaidAccountID(ctx, user, "existing")
		if err != nil {
			t.Fatal(err)
		}
		summary, err := details.GetResponse(ctx, user, a.ID)
		if err != nil || summary.Balance.String() != want {
			t.Fatalf("round %d: %+v %v", i, summary, err)
		}
		entries, err := rows.ListReconciling(ctx, user, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if !summary.Unconfirmed || summary.Card == nil || summary.Card.Posted != nil || summary.LastObservedBalance != nil || len(entries) != 0 {
				t.Fatal("missing report established an opening")
			}
			continue
		}
		if summary.Card == nil || summary.Card.Posted == nil || summary.Card.Posted.String() != []string{"", "0", "0", "0", "-10"}[i] || summary.Card.Pending.String() != []string{"", "-5", "-5", "0", "0"}[i] || (i == 4 && summary.Card.StatementDay != day) {
			t.Fatalf("round %d card summary: %+v", i, summary.Card)
		}
		if len(entries) != 1 || entries[0].Amount.String() != []string{"", "40", "50", "50", "46"}[i] || summary.LastObservedBalance == nil || !summary.LastObservedBalance.IsZero() {
			t.Fatalf("round %d: %+v %+v", i, entries, summary)
		}
		if i == 3 {
			in := service.CardStatementInput{Day: day, Balance: "-4"}
			p, err := details.CardStatement(ctx, user, a.ID, in)
			if err != nil || !p.Ledger.IsZero() || len(p.ClosingDay) != 1 {
				t.Fatalf("preview %+v %v", p, err)
			}
			in.Excluded = []int64{p.ClosingDay[0].ID}
			excluded, err := details.CardStatement(ctx, user, a.ID, in)
			if err != nil || excluded.Ledger.String() != "40" {
				t.Fatalf("closing cutoff %+v %v", excluded, err)
			}
			in.Version, in.Action, in.Confirmed = p.Version, "opening", true
			if _, err := details.CardStatement(ctx, user, a.ID, in); err != service.ErrDifferenceChanged {
				t.Fatalf("stale cutoff %v", err)
			}
			in.Excluded = nil
			if _, err := details.CardStatement(ctx, user, a.ID, in); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestService_SyncItem_FirstBankReport(t *testing.T) {
	t.Run("reported before posting", func(t *testing.T) { testFirstBankReport(t, true, false) })
	t.Run("reported after posting", func(t *testing.T) { testFirstBankReport(t, false, false) })
	t.Run("same ID posting before report", func(t *testing.T) { testFirstBankReport(t, false, true) })
}

func testFirstBankReport(t *testing.T, includesPending, sameID bool) {
	db := openPlaidTestDB(t)
	ctx := t.Context()
	userID := seedPlaidTestUser(t, db)
	usdID := testutil.LookupUSDAssetID(t, db)
	const itemID = "first-report"
	day := time.Now().UTC().AddDate(0, 0, -2).Format(time.DateOnly)
	activity := func(acct, id string, amount int) map[string]any {
		return map[string]any{"transaction_id": id, "account_id": acct, "date": day, "name": "Test", "amount": amount, "iso_currency_code": "USD"}
	}
	var round atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		n := round.Load()
		switch r.URL.Path {
		case "/accounts/get":
			bank, card := 100, 50
			// In one convention the report catches up only after the posting drain.
			if n >= 4 || (n >= 2 && includesPending) {
				bank, card = 120, 58
			}
			fmt.Fprintf(w, `{"accounts":[
            {"account_id":"bank","name":"Bank","type":"depository","subtype":"checking","balances":{"current":%d,"iso_currency_code":"USD"}},
            {"account_id":"card","name":"Card","type":"credit","subtype":"credit card","balances":{"current":%d,"iso_currency_code":"USD"}}],
            "item":{"item_id":"first-report","products":["transactions"]}}`, bank, card)
		case "/transactions/sync":
			var request struct{ Cursor string }
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			if n > 0 && request.Cursor != fmt.Sprint(n) {
				t.Errorf("round %d: previous cursor = %q", n, request.Cursor)
			}
			status := "HISTORICAL_UPDATE_COMPLETE"
			added := []map[string]any{}
			modified := []map[string]any{}
			removed := []map[string]any{}
			switch n {
			case 0:
				status = "NOT_READY"
			case 1:
				status = "INITIAL_UPDATE_COMPLETE"
				added = append(added, activity("bank", "recent-bank", 10), activity("card", "recent-card", 30))
			case 2:
				deposit, charge := activity("bank", "deposit", -20), activity("card", "charge", 8)
				deposit["pending"], charge["pending"] = true, true
				added = append(added, activity("bank", "older-bank", 15), activity("card", "older-card", 20), deposit, charge)
			case 3:
				if sameID {
					modified = append(modified, activity("bank", "deposit", -20), activity("card", "charge", 8))
					break
				}
				deposit, charge := activity("bank", "posted-deposit", -20), activity("card", "posted-charge", 8)
				deposit["pending_transaction_id"], charge["pending_transaction_id"] = "deposit", "charge"
				added = append(added, deposit, charge)
				removed = append(removed, map[string]any{"account_id": "bank", "transaction_id": "deposit"}, map[string]any{"account_id": "card", "transaction_id": "charge"})
			case 5:
				// Established accounts must keep new reports even with pending activity.
				later := activity("card", "later", 2)
				later["pending"] = true
				added = append(added, later)
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"added": added, "modified": modified, "removed": removed, "next_cursor": fmt.Sprint(n + 1), "has_more": false, "transactions_update_status": status}); err != nil {
				t.Error(err)
			}
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer upstream.Close()
	svc := newOpeningService(t, db, userID, itemID, upstream.URL)
	accounts := repository.NewAccountRepository(db)
	transactions := repository.NewTransactionRepository(db)
	observations := repository.NewBalanceObservationRepository(db)
	positions := repository.NewPositionRepository(db)
	assets := repository.NewAssetRepository(db)
	details := service.NewAccountService(db, accounts, assets, positions).WithValuation(
		valuation.NewService(positions, repository.NewPriceRepository(db), assets, accounts))
	if _, err := svc.SyncAccounts(ctx, userID, itemID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 7; i++ {
		round.Store(int32(i))
		if err := svc.SyncItem(ctx, userID, itemID); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			id       string
			opening  int64
			balances []int64
			report   int64
		}{
			{"bank", 125, []int64{0, -10, -5, -5, 120, 120, 120}, 120},
			{"card", 0, []int64{0, -50, -58, -58, -58, -60, -60}, -58},
		} {
			acct, err := accounts.FindByPlaidAccountID(ctx, userID, tc.id)
			if err != nil {
				t.Fatal(err)
			}
			first, postedCount := 4, 3
			if tc.id == "card" {
				first, postedCount = 1, 4
				if i == 1 {
					tc.opening = -20
				}
				if i < 4 && (i < 2 || !includesPending) {
					tc.report = -50
				}
			}
			if i == 3 {
				entries, err := transactions.ListByAccountAndAsset(ctx, userID, acct.ID, usdID)
				if err != nil || len(entries) != postedCount {
					t.Fatalf("%s: want three posted transactions during the wait, got %d: %v", tc.id, len(entries), err)
				}
				for _, entry := range entries {
					if entry.Pending {
						t.Errorf("%s: posting was deferred with the balance report", tc.id)
					}
				}
			}
			fold, err := transactions.FoldQuantity(ctx, userID, acct.ID, usdID)
			if err != nil || !fold.Equal(decimal.NewFromInt(tc.balances[i])) {
				t.Errorf("round %d %s ledger = %s, want %d: %v", i, tc.id, fold, tc.balances[i], err)
			}
			summary, err := details.GetResponse(ctx, userID, acct.ID)
			if err != nil || summary.Unconfirmed != (i < first) || summary.BalanceComplete != (i >= first) || !summary.Balance.Equal(fold) {
				t.Errorf("round %d %s account = %+v: %v", i, tc.id, summary, err)
			}
			reports, err := observations.ListByAccountAsset(ctx, userID, acct.ID, usdID)
			if err != nil || len(reports) != max(0, i-first+1) || len(reports) > 0 && !reports[0].ObservedQuantity.Equal(decimal.NewFromInt(tc.report)) {
				t.Errorf("round %d %s reports = %+v: %v", i, tc.id, reports, err)
			}
			rows, err := transactions.ListReconciling(ctx, userID, acct.ID)
			if err != nil {
				t.Fatal(err)
			}
			if i < first {
				if len(rows) != 0 {
					t.Errorf("round %d %s unexpected opening or adjustment", i, tc.id)
				}
			} else if len(rows) != 1 || rows[0].Kind != model.KindOpeningBalance ||
				!rows[0].Amount.Equal(decimal.NewFromInt(tc.opening)) || rows[0].CausedByObservationID == nil ||
				len(reports) == 0 || *rows[0].CausedByObservationID != reports[len(reports)-1].ID {
				t.Errorf("round %d %s want one opening %d tied to first ready report", i, tc.id, tc.opening)
			}
		}
	}
}
