package plaid_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// TestService_SyncTransactions_ReconcilesCashPosition proves the ADR-0017
// invariant for the Plaid cash path: after a drain, the transaction fold
// equals the cash position SyncAccounts pinned to Plaid's balance. The first
// reconcile writes an opening_balance anchor (balance − Σ flows); a later
// drift produces an adjustment. Every reported balance is recorded as an
// observation.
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
	if err := g.Model(&opening).Update("transaction_date", obs[0].AsOf).Error; err != nil {
		t.Fatal(err)
	}

	// Drift: SyncAccounts re-pins the cash position to a new balance (5500).
	// The next drain (no new flows) must emit an adjustment of +500, not a
	// silent overwrite, keeping fold == position.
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
	if got := repaired.TransactionDate.Format("2006-01-02"); got != "2026-04-30" {
		t.Errorf("old opening after empty drain = %s, want 2026-04-30", got)
	}
	if repaired.CausedByObservationID == nil || *repaired.CausedByObservationID != obs[0].ID ||
		!repaired.Amount.Equal(opening.Amount) {
		t.Error("aligning a legacy opening should preserve its amount and linked observation")
	}

	fold, err = txRepo.FoldQuantity(ctx, userID, acct.ID, usdID)
	if err != nil {
		t.Fatalf("fold #2: %v", err)
	}
	if !fold.Equal(decimal.NewFromInt(5500)) {
		t.Errorf("fold after drift = %s, want 5500", fold)
	}

	var adjustments []model.Transaction
	if err := g.Where("user_id = ? AND account_id = ? AND kind = ?",
		userID, acct.ID, model.KindAdjustment).Find(&adjustments).Error; err != nil {
		t.Fatalf("load adjustments: %v", err)
	}
	if len(adjustments) != 1 || !adjustments[0].Amount.Equal(decimal.NewFromInt(500)) {
		t.Fatalf("adjustments = %+v, want a single +500 row", adjustments)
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
	if reconCount != 2 {
		t.Errorf("system reconciling rows = %d, want 2 (opening + 1 adjustment)", reconCount)
	}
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
				added = append(added, activity(bankID, "bank-recent", recentDate, 10), activity(cardID, "card-recent", recentDate, 10))
				cursor = "recent-only"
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

	client, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "test", Secret: "test", Env: upstream.URL})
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
	observations := repository.NewBalanceObservationRepository(db)
	positions := repository.NewPositionRepository(db)
	svc := plaidsvc.NewService(client, box, items, accounts, transactions, repository.NewPlaidSyncErrorRepository(db),
		repository.NewAssetRepository(db), positions, service.NewPIIService(repository.NewPIIRepository(db), nil), nil, db)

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
					!checkpoint.ObservedQuantity.Equal(decimal.NewFromInt(current)) ||
					!checkpoint.PriorFold.Add(checkpoint.Delta).Equal(checkpoint.ObservedQuantity) {
					t.Errorf("%s: opening's reconciliation checkpoint changed: %+v", externalID, checkpoint)
				}
				return opening
			}
		}
		t.Fatalf("%s: opening is missing its original observation", externalID)
		return model.Transaction{}
	}

	if err := svc.SyncItem(ctx, userID, itemID, false); err != nil {
		t.Fatal(err)
	}
	bankOpening := assertOpening(bankID, recentDate, 110, 100)
	cardOpening := assertOpening(cardID, recentDate, -40, -50)
	for _, stage := range []string{"older history", "empty replay"} {
		if err := svc.SyncItem(ctx, userID, itemID, false); err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
		if got := assertOpening(bankID, olderDate, 135, 100); got.ID != bankOpening.ID || *got.CausedByObservationID != *bankOpening.CausedByObservationID {
			t.Errorf("%s: bank opening was replaced instead of reusing its original observation", stage)
		}
		if got := assertOpening(cardID, olderDate, -35, -50); got.ID != cardOpening.ID || *got.CausedByObservationID != *cardOpening.CausedByObservationID {
			t.Errorf("%s: card opening was replaced instead of reusing its original observation", stage)
		}
	}

	// A backdated statement should be offset at the original balance
	// observation, not at the now-earlier date of the opening entry.
	if err := db.Transaction(func(tx *gorm.DB) error {
		_, err := service.ReconcilePosition(ctx, repository.NewTransactionRepository(tx),
			repository.NewBalanceObservationRepository(tx), userID, bankOpening.AccountID, usdID,
			decimal.NewFromInt(130), now.AddDate(0, 0, -50).Truncate(24*time.Hour), "statement")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	between, err := transactions.FoldQuantityThrough(ctx, userID, bankOpening.AccountID, usdID, now.AddDate(0, 0, -40))
	if err != nil || !between.Equal(decimal.NewFromInt(105)) {
		t.Errorf("balance between first flow and first observation = %s, want 105: %v", between, err)
	}
	fold, err := transactions.FoldQuantity(ctx, userID, bankOpening.AccountID, usdID)
	if err != nil || !fold.Equal(decimal.NewFromInt(100)) {
		t.Errorf("current balance after backdated statement = %s, want 100: %v", fold, err)
	}
}
