package plaid_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/plaid/plaid-go/v40/plaid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/service"
	plaidsvc "github.com/gregwym/offbook/backend/internal/service/plaid"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// consentFakeClient scripts live Item product grants and transaction pages so
// the prompt tests can drive the cursor states Plaid reports.
type consentFakeClient struct {
	mu          sync.Mutex
	accounts    []plaidsvc.DiscoveredAccount
	holdings    plaidsvc.HoldingsResult
	products    plaidsvc.ItemProducts
	productsErr error
	syncPages   []plaidsvc.SyncTransactionsPage
	syncErr     error
	syncCalls   int
	requests    int
	additional  []plaidsvc.LinkProduct
}

func (f *consentFakeClient) CreateLinkToken(context.Context, int64, plaidsvc.LinkProduct) (plaidsvc.LinkToken, error) {
	return plaidsvc.LinkToken{}, errors.New("not used in test")
}

func (f *consentFakeClient) CreateUpdateLinkToken(_ context.Context, _ int64, _ string, additional []plaidsvc.LinkProduct) (plaidsvc.LinkToken, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	f.additional = append([]plaidsvc.LinkProduct(nil), additional...)
	return plaidsvc.LinkToken{Token: "synthetic-update-link", Expiration: time.Now().Add(time.Hour)}, nil
}

func (f *consentFakeClient) ExchangePublicToken(context.Context, string) (plaidsvc.Item, error) {
	return plaidsvc.Item{}, errors.New("not used in test")
}

func (f *consentFakeClient) FetchInstitutionName(context.Context, string) (string, error) {
	return "", nil
}

func (f *consentFakeClient) FetchAccounts(context.Context, string) (plaidsvc.AccountsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	if f.accounts == nil {
		return plaidsvc.AccountsResult{}, errors.New("not used in test")
	}
	return plaidsvc.AccountsResult{Accounts: f.accounts, ItemProducts: f.products}, nil
}

func (f *consentFakeClient) transactionsSyncCalls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.syncCalls
}

// syntheticChecking is the bank account a full SyncItem discovers.
func syntheticChecking(plaidItemID string) []plaidsvc.DiscoveredAccount {
	return []plaidsvc.DiscoveredAccount{{
		PlaidAccountID: plaidItemID + "-checking-" + time.Now().Format("150405.000000000"),
		Name:           "Synthetic Checking",
		Type:           "depository",
		Subtype:        "checking",
		Currency:       "USD",
		Balances:       plaidsvc.ReportedBalances{Current: decimal.NewNullDecimal(decimal.NewFromInt(100))},
	}}
}

func (f *consentFakeClient) SyncTransactions(context.Context, string, string, int) (plaidsvc.SyncTransactionsPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	call := f.syncCalls
	f.syncCalls++
	if f.syncErr != nil {
		return plaidsvc.SyncTransactionsPage{}, f.syncErr
	}
	if call < len(f.syncPages) {
		return f.syncPages[call], nil
	}
	return plaidsvc.SyncTransactionsPage{
		NextCursor:   "synthetic-tail-cursor",
		UpdateStatus: plaid.TRANSACTIONSUPDATESTATUS_HISTORICAL_UPDATE_COMPLETE,
	}, nil
}

func (f *consentFakeClient) FetchInvestmentTransactions(context.Context, string, []string, time.Time, time.Time) (plaidsvc.InvestmentTransactionsResult, error) {
	return plaidsvc.InvestmentTransactionsResult{}, nil
}

func (f *consentFakeClient) FetchHoldings(context.Context, string) (plaidsvc.HoldingsResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.holdings, nil
}

func (f *consentFakeClient) FetchItemProducts(context.Context, string) (plaidsvc.ItemProducts, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	if f.productsErr != nil {
		return plaidsvc.ItemProducts{}, f.productsErr
	}
	return f.products, nil
}

func (f *consentFakeClient) ResetSandboxItemLogin(context.Context, string) error {
	return errors.New("not used in test")
}

func (f *consentFakeClient) setProducts(products plaidsvc.ItemProducts) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.products = products
}

func (f *consentFakeClient) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests
}

func (f *consentFakeClient) requestedAdditional() []plaidsvc.LinkProduct {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]plaidsvc.LinkProduct(nil), f.additional...)
}

// seedConsentItem creates a user, an active Plaid item and local accounts of
// the supplied types so linkedAccountProducts has a hint to work from.
func seedConsentItem(t *testing.T, g *gorm.DB, plaidItemID string, accountTypes ...string) (int64, *model.PlaidItem) {
	t.Helper()
	userID := seedPlaidTestUser(t, g)
	usdID := testutil.LookupUSDAssetID(t, g)
	box, err := crypto.NewSecretBox(newTestKey())
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	enc, err := box.Encrypt([]byte("access-token-consent"))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	item := &model.PlaidItem{
		UserID:         userID,
		PlaidItemID:    plaidItemID,
		AccessTokenEnc: enc,
		Status:         "active",
	}
	if err := repository.NewPlaidItemRepository(g).Create(context.Background(), item); err != nil {
		t.Fatalf("seed item: %v", err)
	}
	for i, accountType := range accountTypes {
		itemID := plaidItemID
		externalID := fmt.Sprintf("%s-account-%d", plaidItemID, i)
		account := &model.Account{
			UserID: userID, Name: fmt.Sprintf("Prompt %s %d", accountType, i),
			AccountType: accountType, Currency: "USD", PrimaryQuoteAssetID: usdID,
			PlaidItemID: &itemID, PlaidAccountID: &externalID, IsActive: true,
		}
		if err := g.Create(account).Error; err != nil {
			t.Fatalf("seed account: %v", err)
		}
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", userID).Delete(&plaidsource.Row{})
	})
	return userID, item
}

func newConsentService(t *testing.T, g *gorm.DB, client plaidsvc.Client) *plaidsvc.Service {
	t.Helper()
	box, err := crypto.NewSecretBox(newTestKey())
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	acctRepo := repository.NewAccountRepository(g)
	assetRepo := repository.NewAssetRepository(g)
	positionRepo := repository.NewPositionRepository(g)
	piiSvc := service.NewPIIService(repository.NewPIIRepository(g), service.NewAccountService(g, acctRepo, assetRepo, positionRepo))
	return plaidsvc.NewService(client, box, repository.NewPlaidItemRepository(g), acctRepo,
		repository.NewTransactionRepository(g), repository.NewPlaidSyncErrorRepository(g),
		assetRepo, positionRepo, piiSvc, nil, g)
}

func assertNoReauthorizePrompt(t *testing.T, summaries []plaidsvc.PlaidItemSummary) {
	t.Helper()
	if len(summaries) != 1 {
		t.Fatalf("summaries = %d, want 1", len(summaries))
	}
	if len(summaries[0].ReauthorizeFor) != 0 {
		t.Fatalf("reauthorize_for = %v, want none", summaries[0].ReauthorizeFor)
	}
}

// TestListItemsWithSyncErrors_TransactionsPending is case A: a stored but
// empty cursor means Plaid accepted transactions but the first batch is not
// ready, so the row waits instead of asking for consent again.
func TestListItemsWithSyncErrors_TransactionsPending(t *testing.T) {
	g := openPlaidTestDB(t)
	const plaidItemID = "item-consent-pending"
	userID, _ := seedConsentItem(t, g, plaidItemID, "checking")
	plaidAcctID := plaidItemID + "-account-0"

	syncCall := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/transactions/sync" {
			t.Errorf("unexpected Plaid route: %s", r.URL.Path)
			http.Error(w, "unexpected", http.StatusNotFound)
			return
		}
		syncCall++
		out := map[string]any{
			"added": []any{}, "modified": []any{}, "removed": []any{},
			"next_cursor": "", "has_more": false, "request_id": "synthetic-consent-pending",
			"transactions_update_status": "NOT_READY",
		}
		if syncCall >= 2 {
			out["next_cursor"] = "synthetic-ready-cursor"
			out["transactions_update_status"] = "HISTORICAL_UPDATE_COMPLETE"
		}
		if syncCall == 2 {
			out["added"] = []any{map[string]any{
				"transaction_id": "ptx-consent-pending", "account_id": plaidAcctID,
				"amount": 12, "iso_currency_code": "USD",
				"name": "Synthetic pending-batch charge", "date": "2026-12-14",
			}}
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(out); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(upstream.Close)
	sdk, err := plaidsvc.NewSDKClient(plaidsvc.Config{ClientID: "cid", Secret: "csec", Env: upstream.URL})
	if err != nil {
		t.Fatalf("sdk client: %v", err)
	}
	svc := newConsentService(t, g, sdk)
	ctx := context.Background()

	if _, err := svc.SyncTransactions(ctx, userID, plaidItemID); err != nil {
		t.Fatalf("first sync: %v", err)
	}
	summaries, err := svc.ListItemsWithSyncErrors(ctx, userID)
	if err != nil {
		t.Fatalf("list after not-ready sync: %v", err)
	}
	assertNoReauthorizePrompt(t, summaries)
	if !summaries[0].TransactionsPending {
		t.Fatal("transactions_pending = false after NOT_READY with an empty cursor")
	}

	if _, err := svc.SyncTransactions(ctx, userID, plaidItemID); err != nil {
		t.Fatalf("second sync: %v", err)
	}
	summaries, err = svc.ListItemsWithSyncErrors(ctx, userID)
	if err != nil {
		t.Fatalf("list after ready sync: %v", err)
	}
	assertNoReauthorizePrompt(t, summaries)
	if summaries[0].TransactionsPending {
		t.Fatal("transactions_pending stayed true after the first batch")
	}

	countRows := func() (transactions, sources int64) {
		t.Helper()
		if err := g.Model(&model.Transaction{}).
			Where("user_id = ? AND plaid_transaction_id = ?", userID, "ptx-consent-pending").
			Count(&transactions).Error; err != nil {
			t.Fatalf("count transactions: %v", err)
		}
		if err := g.Model(&plaidsource.Row{}).
			Where("user_id = ? AND provider_id = ?", userID, "ptx-consent-pending").
			Count(&sources).Error; err != nil {
			t.Fatalf("count source rows: %v", err)
		}
		return transactions, sources
	}
	if transactions, sources := countRows(); transactions != 1 || sources != 1 {
		t.Fatalf("after first batch: transactions=%d sources=%d, want one of each", transactions, sources)
	}

	if _, err := svc.SyncTransactions(ctx, userID, plaidItemID); err != nil {
		t.Fatalf("repeat sync: %v", err)
	}
	if transactions, sources := countRows(); transactions != 1 || sources != 1 {
		t.Fatalf("repeat sync duplicated rows: transactions=%d sources=%d, want one of each", transactions, sources)
	}
	summaries, err = svc.ListItemsWithSyncErrors(ctx, userID)
	if err != nil {
		t.Fatalf("list after repeat sync: %v", err)
	}
	if summaries[0].TransactionsPending {
		t.Fatal("transactions_pending returned after a repeat sync")
	}
}

// TestListItemsWithSyncErrors_MissingConsent is case B: a completed sync that
// skipped transactions because Plaid reported known grants without them is
// the evidence for the prompt, and Link requests exactly that product. New
// links require transactions, so the realistic shape is an investment-only
// Item that also reports a cash account.
func TestListItemsWithSyncErrors_MissingConsent(t *testing.T) {
	g := openPlaidTestDB(t)
	const plaidItemID = "item-consent-missing"
	userID, _ := seedConsentItem(t, g, plaidItemID)

	accounts := syntheticChecking(plaidItemID)
	brokerageID := plaidItemID + "-brokerage-" + time.Now().Format("150405.000000000")
	accounts = append(accounts, plaidsvc.DiscoveredAccount{
		PlaidAccountID: brokerageID,
		Name:           "Synthetic Brokerage",
		Type:           "investment",
		Subtype:        "brokerage",
		Currency:       "USD",
	})
	client := &consentFakeClient{
		accounts: accounts,
		products: plaidsvc.ItemProducts{
			Products:  []plaidsvc.LinkProduct{plaidsvc.LinkInvestments},
			Available: []plaidsvc.LinkProduct{plaidsvc.LinkTransactions},
			Consented: []plaidsvc.LinkProduct{plaidsvc.LinkInvestments},
		},
		holdings: plaidsvc.HoldingsResult{
			Holdings:   []plaidsvc.PlaidHolding{{PlaidAccountID: brokerageID, PlaidSecurityID: "cash", Quantity: decimal.NewFromInt(10)}},
			Securities: []plaidsvc.PlaidSecurity{{PlaidSecurityID: "cash", TickerSymbol: "USD", Type: "cash", IsoCurrencyCode: "USD"}},
		},
	}
	svc := newConsentService(t, g, client)
	ctx := context.Background()

	if err := svc.SyncItem(ctx, userID, plaidItemID); err != nil {
		t.Fatalf("sync before consent: %v", err)
	}
	if got := client.transactionsSyncCalls(); got != 0 {
		t.Fatalf("sync without the transactions grant called /transactions/sync %d times", got)
	}
	summaries, err := svc.ListItemsWithSyncErrors(ctx, userID)
	if err != nil {
		t.Fatalf("list before consent: %v", err)
	}
	if len(summaries) != 1 || summaries[0].LastSyncStatus != "ok" || len(summaries[0].ReauthorizeFor) != 1 ||
		summaries[0].ReauthorizeFor[0] != plaidsvc.LinkTransactions || summaries[0].TransactionsPending {
		t.Fatalf("before consent: %+v, want status ok and reauthorize_for [transactions] only", summaries)
	}

	if _, err := svc.CreateUpdateLinkToken(ctx, userID, plaidItemID); err != nil {
		t.Fatalf("update link token: %v", err)
	}
	if got := client.requestedAdditional(); len(got) != 1 || got[0] != plaidsvc.LinkTransactions {
		t.Fatalf("additional_consented_products = %v, want [transactions]", got)
	}

	// Plaid now grants transactions and the next sync stores a cursor.
	client.setProducts(plaidsvc.ItemProducts{
		Products:  []plaidsvc.LinkProduct{plaidsvc.LinkInvestments, plaidsvc.LinkTransactions},
		Consented: []plaidsvc.LinkProduct{plaidsvc.LinkInvestments, plaidsvc.LinkTransactions},
	})
	client.mu.Lock()
	client.syncPages = []plaidsvc.SyncTransactionsPage{{
		NextCursor:   "synthetic-consented-cursor",
		UpdateStatus: plaid.TRANSACTIONSUPDATESTATUS_HISTORICAL_UPDATE_COMPLETE,
	}}
	client.mu.Unlock()
	if err := svc.SyncItem(ctx, userID, plaidItemID); err != nil {
		t.Fatalf("sync after consent: %v", err)
	}
	summaries, err = svc.ListItemsWithSyncErrors(ctx, userID)
	if err != nil {
		t.Fatalf("list after consent: %v", err)
	}
	assertNoReauthorizePrompt(t, summaries)
}

// TestListItemsWithSyncErrors_UnknownConsent covers the cases where the
// stored state says nothing about consent: Plaid reports no product lists,
// the Item has not synced yet, or its last sync failed.
func TestListItemsWithSyncErrors_UnknownConsent(t *testing.T) {
	t.Run("unknown grants still run the transactions sync", func(t *testing.T) {
		g := openPlaidTestDB(t)
		const plaidItemID = "item-consent-unknown"
		userID, _ := seedConsentItem(t, g, plaidItemID)
		client := &consentFakeClient{
			accounts: syntheticChecking(plaidItemID),
			syncPages: []plaidsvc.SyncTransactionsPage{{
				NextCursor:   "",
				UpdateStatus: plaid.TRANSACTIONSUPDATESTATUS_NOT_READY,
			}},
		}
		svc := newConsentService(t, g, client)
		if err := svc.SyncItem(context.Background(), userID, plaidItemID); err != nil {
			t.Fatalf("sync: %v", err)
		}
		if got := client.transactionsSyncCalls(); got == 0 {
			t.Fatal("unknown grants skipped /transactions/sync")
		}
		summaries, err := svc.ListItemsWithSyncErrors(context.Background(), userID)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		assertNoReauthorizePrompt(t, summaries)
		if !summaries[0].TransactionsPending {
			t.Fatal("transactions_pending = false after NOT_READY with unknown grants")
		}
	})

	for _, status := range []string{"never", "syncing", "error"} {
		t.Run("no cursor and status "+status, func(t *testing.T) {
			g := openPlaidTestDB(t)
			plaidItemID := "item-consent-" + status
			userID, item := seedConsentItem(t, g, plaidItemID, "checking")
			if err := g.Model(&model.PlaidItem{}).Where("id = ?", item.ID).
				Update("last_sync_status", status).Error; err != nil {
				t.Fatalf("set status: %v", err)
			}
			svc := newConsentService(t, g, &consentFakeClient{})
			summaries, err := svc.ListItemsWithSyncErrors(context.Background(), userID)
			if err != nil {
				t.Fatalf("list: %v", err)
			}
			assertNoReauthorizePrompt(t, summaries)
		})
	}
}

// syntheticBrokerage is the investment account an investment-only Item reports.
func syntheticBrokerage(plaidItemID string) plaidsvc.DiscoveredAccount {
	return plaidsvc.DiscoveredAccount{
		PlaidAccountID: plaidItemID + "-brokerage-" + time.Now().Format("150405.000000000"),
		Name:           "Synthetic Brokerage",
		Type:           "investment",
		Subtype:        "brokerage",
		Currency:       "USD",
	}
}

// TestListItemsWithSyncErrors_LoginRequiredFirstSync: transactions are
// already granted, but the first /transactions/sync fails with
// ITEM_LOGIN_REQUIRED, so no cursor is stored. The row offers the ordinary
// reconnect, not a transactions consent prompt, and Link adds no product.
func TestListItemsWithSyncErrors_LoginRequiredFirstSync(t *testing.T) {
	g := openPlaidTestDB(t)
	const plaidItemID = "item-consent-login-required"
	userID, _ := seedConsentItem(t, g, plaidItemID)
	client := &consentFakeClient{
		accounts: syntheticChecking(plaidItemID),
		products: plaidsvc.ItemProducts{
			Products:  []plaidsvc.LinkProduct{plaidsvc.LinkTransactions},
			Consented: []plaidsvc.LinkProduct{plaidsvc.LinkTransactions},
		},
		syncErr: plaid.MakeGenericOpenAPIError(nil, "synthetic login failure", plaid.PlaidError{
			ErrorType:    plaid.PLAIDERRORTYPE_ITEM_ERROR,
			ErrorCode:    "ITEM_LOGIN_REQUIRED",
			ErrorMessage: "synthetic login details changed",
		}),
	}
	svc := newConsentService(t, g, client)
	ctx := context.Background()

	if err := svc.SyncItem(ctx, userID, plaidItemID); err == nil {
		t.Fatal("first sync with ITEM_LOGIN_REQUIRED reported success")
	}
	if got := client.transactionsSyncCalls(); got == 0 {
		t.Fatal("granted transactions skipped /transactions/sync")
	}
	summaries, err := svc.ListItemsWithSyncErrors(ctx, userID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(summaries) != 1 || summaries[0].LastSyncStatus != "reauth_required" {
		t.Fatalf("summary = %+v, want status reauth_required", summaries)
	}
	assertNoReauthorizePrompt(t, summaries)

	if _, err := svc.CreateUpdateLinkToken(ctx, userID, plaidItemID); err != nil {
		t.Fatalf("ordinary reconnect link token: %v", err)
	}
	if got := client.requestedAdditional(); len(got) != 0 {
		t.Fatalf("additional_consented_products = %v, want none for a login reconnect", got)
	}
}

// TestListItemsWithSyncErrors_TransactionsNotOffered: an investment-only Item
// also reports a cash account, but Plaid does not offer transactions on it.
// Link has nothing to add, so the row must not ask for transactions consent.
func TestListItemsWithSyncErrors_TransactionsNotOffered(t *testing.T) {
	g := openPlaidTestDB(t)
	const plaidItemID = "item-consent-not-offered"
	userID, _ := seedConsentItem(t, g, plaidItemID)
	brokerage := syntheticBrokerage(plaidItemID)
	client := &consentFakeClient{
		accounts: append(syntheticChecking(plaidItemID), brokerage),
		products: plaidsvc.ItemProducts{
			Products:  []plaidsvc.LinkProduct{plaidsvc.LinkInvestments},
			Available: []plaidsvc.LinkProduct{},
			Consented: []plaidsvc.LinkProduct{plaidsvc.LinkInvestments},
		},
		holdings: plaidsvc.HoldingsResult{
			Holdings:   []plaidsvc.PlaidHolding{{PlaidAccountID: brokerage.PlaidAccountID, PlaidSecurityID: "cash", Quantity: decimal.NewFromInt(10)}},
			Securities: []plaidsvc.PlaidSecurity{{PlaidSecurityID: "cash", TickerSymbol: "USD", Type: "cash", IsoCurrencyCode: "USD"}},
		},
	}
	svc := newConsentService(t, g, client)
	ctx := context.Background()

	if err := svc.SyncItem(ctx, userID, plaidItemID); err != nil {
		t.Fatalf("holdings sync: %v", err)
	}
	if _, err := svc.CreateUpdateLinkToken(ctx, userID, plaidItemID); err != nil {
		t.Fatalf("update link token: %v", err)
	}
	if got := client.requestedAdditional(); len(got) != 0 {
		t.Fatalf("additional_consented_products = %v, want none when Plaid does not offer transactions", got)
	}
	// The Settings list cannot tell "not offered" from "offered but not
	// granted" from stored state yet; that needs the stored product grants
	// awaiting approval in #904.
	t.Skip("#904: list prompt for products Plaid does not offer awaits the stored product grants")
	summaries, err := svc.ListItemsWithSyncErrors(ctx, userID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(summaries) != 1 || summaries[0].LastSyncStatus != "ok" {
		t.Fatalf("summary = %+v, want status ok", summaries)
	}
	assertNoReauthorizePrompt(t, summaries)
}

// TestListItemsWithSyncErrors_CursorRules is case C: the stored cursor and
// the refreshed investments flag decide the prompt, and a reauth row keeps
// its status.
func TestListItemsWithSyncErrors_CursorRules(t *testing.T) {
	t.Run("mixed bank with cursor asks only for investments", func(t *testing.T) {
		g := openPlaidTestDB(t)
		const plaidItemID = "item-consent-mixed"
		userID, item := seedConsentItem(t, g, plaidItemID, "checking", "investment")
		cursor := "synthetic-bank-cursor"
		if err := g.Model(&model.PlaidItem{}).Where("id = ?", item.ID).
			Update("cursor", cursor).Error; err != nil {
			t.Fatalf("store cursor: %v", err)
		}
		client := &consentFakeClient{}
		svc := newConsentService(t, g, client)
		summaries, err := svc.ListItemsWithSyncErrors(context.Background(), userID)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(summaries) != 1 || len(summaries[0].ReauthorizeFor) != 1 ||
			summaries[0].ReauthorizeFor[0] != plaidsvc.LinkInvestments {
			t.Fatalf("reauthorize_for = %v, want [investments] only", summaries[0].ReauthorizeFor)
		}
	})

	t.Run("reauth_required item keeps its status", func(t *testing.T) {
		g := openPlaidTestDB(t)
		const plaidItemID = "item-consent-reauth"
		userID, item := seedConsentItem(t, g, plaidItemID, "checking")
		cursor := "synthetic-existing-cursor"
		if err := g.Model(&model.PlaidItem{}).Where("id = ?", item.ID).Updates(map[string]any{
			"last_sync_status": "reauth_required", "cursor": cursor,
		}).Error; err != nil {
			t.Fatalf("mark reauth: %v", err)
		}
		svc := newConsentService(t, g, &consentFakeClient{})
		summaries, err := svc.ListItemsWithSyncErrors(context.Background(), userID)
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(summaries) != 1 || summaries[0].LastSyncStatus != "reauth_required" {
			t.Fatalf("reauth summary changed: %+v", summaries)
		}
	})
}

// TestListItemsWithSyncErrors_NoProviderReads is case D: listing Items uses
// only stored state — no token decrypt and no Plaid request.
func TestListItemsWithSyncErrors_NoProviderReads(t *testing.T) {
	g := openPlaidTestDB(t)
	const plaidItemID = "item-consent-listing"
	userID, _ := seedConsentItem(t, g, plaidItemID, "checking")

	client := &consentFakeClient{}
	svc := newConsentService(t, g, client)
	if _, err := svc.ListItemsWithSyncErrors(context.Background(), userID); err != nil {
		t.Fatalf("list: %v", err)
	}
	if got := client.requestCount(); got != 0 {
		t.Fatalf("listing made %d Plaid requests, want 0", got)
	}
}
