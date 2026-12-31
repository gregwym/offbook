package service_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/valuation"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func TestMain(m *testing.M) {
	os.Exit(testutil.RunWithTestDB(m))
}

func openTestDB(t testing.TB) *gorm.DB {
	t.Helper()
	return testutil.OpenTestDB(t)
}

func newAccountSvc(t *testing.T) (*service.AccountService, int64, *gorm.DB) {
	t.Helper()
	g := openTestDB(t)
	userID := seedTestUser(t, g)
	return service.NewAccountService(g, repository.NewAccountRepository(g), repository.NewAssetRepository(g), repository.NewPositionRepository(g)), userID, g
}

// validInput returns a creator that produces fresh, valid create inputs so
// each subtest gets its own (Name varies by suffix so we don't collide across
// runs that share a DB).
func validInput(suffix string) service.CreateAccountInput {
	return service.CreateAccountInput{
		Name:            "AcctSvc " + suffix,
		InstitutionSlug: "fixture",
		AccountType:     "checking",
		Currency:        "USD",
		OpeningBalance:  decimal.NewFromInt(0),
	}
}

func TestAccountService_Create_Validation(t *testing.T) {
	svc, userID, _ := newAccountSvc(t)
	ctx := context.Background()

	cases := []struct {
		name    string
		mutate  func(*service.CreateAccountInput)
		wantErr error
	}{
		{
			name:    "valid input succeeds",
			mutate:  func(*service.CreateAccountInput) {},
			wantErr: nil,
		},
		{
			name:    "empty name rejected",
			mutate:  func(in *service.CreateAccountInput) { in.Name = "   " },
			wantErr: service.ErrEmptyName,
		},
		{
			name:    "empty institution rejected",
			mutate:  func(in *service.CreateAccountInput) { in.InstitutionSlug = "" },
			wantErr: service.ErrEmptyInstitution,
		},
		{
			name:    "bogus account_type rejected",
			mutate:  func(in *service.CreateAccountInput) { in.AccountType = "bogus" },
			wantErr: service.ErrInvalidType,
		},
		{
			name:    "currency too long rejected",
			mutate:  func(in *service.CreateAccountInput) { in.Currency = "USDD" },
			wantErr: service.ErrInvalidCurrency,
		},
		{
			name: "last_four non-numeric rejected",
			mutate: func(in *service.CreateAccountInput) {
				v := "12ab"
				in.LastFour = &v
			},
			wantErr: service.ErrInvalidLastFour,
		},
		{
			name: "last_four wrong length rejected",
			mutate: func(in *service.CreateAccountInput) {
				v := "12"
				in.LastFour = &v
			},
			wantErr: service.ErrInvalidLastFour,
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in := validInput(t.Name() + "-" + tcSuffix(i))
			tc.mutate(&in)
			got, err := svc.Create(ctx, userID, in)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Errorf("Create err = %v, want %v", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got == nil || got.ID == 0 {
				t.Fatalf("expected created account, got %+v", got)
			}
			t.Cleanup(func() { _ = svc.SoftDelete(ctx, userID, got.ID) })
		})
	}
}

func TestAccountService_SoftDelete_Idempotent(t *testing.T) {
	svc, userID, _ := newAccountSvc(t)
	ctx := context.Background()

	acc, err := svc.Create(ctx, userID, validInput("delete-idem"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	if err := svc.SoftDelete(ctx, userID, acc.ID); err != nil {
		t.Fatalf("first delete: %v", err)
	}

	err = svc.SoftDelete(ctx, userID, acc.ID)
	if !errors.Is(err, service.ErrAccountNotFound) {
		t.Errorf("second delete err = %v, want ErrAccountNotFound", err)
	}

	if _, err := svc.Get(ctx, userID, acc.ID); !errors.Is(err, service.ErrAccountNotFound) {
		t.Errorf("Get after delete err = %v, want ErrAccountNotFound", err)
	}
}

// TestAccountService_Get_TenantIsolation enforces the multi-tenant rule:
// fetching another user's account returns ErrAccountNotFound.
func TestAccountService_Get_TenantIsolation(t *testing.T) {
	svc, userID, g := newAccountSvc(t)
	ctx := context.Background()

	acc, err := svc.Create(ctx, userID, validInput("tenant-iso"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _ = svc.SoftDelete(ctx, userID, acc.ID) })

	other := seedTestUser(t, g)
	if _, err := svc.Get(ctx, other, acc.ID); !errors.Is(err, service.ErrAccountNotFound) {
		t.Errorf("cross-tenant Get err = %v, want ErrAccountNotFound", err)
	}
}

func TestAccountService_Identity(t *testing.T) {
	svc, userID, g := newAccountSvc(t)
	ctx := context.Background()
	acc, err := svc.Create(ctx, userID, validInput("identity"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Cleanup(func() { _ = svc.SoftDelete(ctx, userID, acc.ID) })

	if got, err := svc.Identity(ctx, userID, acc.ID); err != nil || got != (model.AccountIdentity{AccountID: acc.ID}) {
		t.Fatalf("before saving = %+v, %v", got, err)
	}
	save := func(changes model.AccountIdentityChanges) {
		t.Helper()
		if _, err := svc.SaveIdentity(ctx, userID, acc.ID, changes); err != nil {
			t.Fatalf("save: %v", err)
		}
	}
	save(model.AccountIdentityChanges{HolderName: new("Jane Doe Test"), AccountNumber: new(" 000123 ")})
	save(model.AccountIdentityChanges{RoutingNumber: new("021000"), Address: new("1 Test St")})
	// A sync refreshes only the holder, and an account edit touches nothing here.
	if err := repository.SaveAccountIdentity(ctx, g, acc.ID, model.AccountIdentityChanges{HolderName: new("Jane D")}); err != nil {
		t.Fatalf("sync holder: %v", err)
	}
	name := "Renamed"
	if _, err := svc.Update(ctx, userID, acc.ID, service.UpdateAccountInput{Name: &name}); err != nil {
		t.Fatalf("update: %v", err)
	}
	got, err := svc.Identity(ctx, userID, acc.ID)
	if err != nil || got.HolderName != "Jane D" || got.AccountNumber != "000123" || got.RoutingNumber != "021000" || got.Address != "1 Test St" {
		t.Fatalf("after a sync and an edit = %+v, %v", got, err)
	}

	// An empty field clears the saved value.
	save(model.AccountIdentityChanges{AccountNumber: new(" ")})
	if got, err := svc.Identity(ctx, userID, acc.ID); err != nil || got.AccountNumber != "" || got.HolderName != "Jane D" {
		t.Fatalf("after clearing = %+v, %v", got, err)
	}

	other := seedTestUser(t, g)
	if _, err := svc.Identity(ctx, other, acc.ID); !errors.Is(err, service.ErrAccountNotFound) {
		t.Errorf("another user read = %v, want not found", err)
	}
	if _, err := svc.SaveIdentity(ctx, other, acc.ID, model.AccountIdentityChanges{Address: new("2 Test St")}); !errors.Is(err, service.ErrAccountNotFound) {
		t.Errorf("another user write = %v, want not found", err)
	}
}

func tcSuffix(i int) string {
	const letters = "abcdefghijklmnopqrstuvwxyz"
	return string(letters[i%len(letters)]) + time.Now().Format("150405.000000")
}

// TestAccountService_CurrencyDerivedFromAsset proves currency is no longer a
// stored column (#284): after Create, Get/List resolve it from the account's
// primary quote asset symbol, not a persisted accounts.currency value.
func TestAccountService_CurrencyDerivedFromAsset(t *testing.T) {
	svc, userID, _ := newAccountSvc(t)
	ctx := context.Background()

	in := validInput(tcSuffix(0))
	in.Currency = "EUR"
	created, err := svc.Create(ctx, userID, in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.Currency != "EUR" {
		t.Errorf("create response currency = %q, want EUR", created.Currency)
	}

	// Read back via the service — currency must be hydrated from the asset,
	// since the accounts.currency column no longer exists.
	got, err := svc.Get(ctx, userID, created.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Currency != "EUR" {
		t.Errorf("get currency = %q, want EUR (derived from primary_quote_asset)", got.Currency)
	}
	if got.PrimaryQuoteAssetID == 0 {
		t.Error("primary_quote_asset_id not set")
	}
}

// TestAccountService_Create_OpeningBalanceIsLedgerFact: an opening balance is
// recorded as an opening_balance transaction (ADR-0017) that counts toward
// net worth but is excluded from income/spending flow analytics. (#293)
func TestAccountService_Create_OpeningBalanceIsLedgerFact(t *testing.T) {
	svc, userID, g := newAccountSvc(t)
	ctx := context.Background()

	in := validInput(tcSuffix(7))
	in.OpeningBalance = decimal.NewFromInt(1000)
	acct, err := svc.Create(ctx, userID, in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	// The anchor is a real ledger row tagged opening_balance.
	var tx model.Transaction
	if err := g.Where("account_id = ? AND kind = ?", acct.ID, model.KindOpeningBalance).
		First(&tx).Error; err != nil {
		t.Fatalf("opening_balance transaction not found: %v", err)
	}
	if !tx.Amount.Equal(decimal.NewFromInt(1000)) {
		t.Errorf("opening_balance amount = %s, want 1000", tx.Amount)
	}

	// The typed starting balance is a reported balance (#704): a manual
	// observation exists and the anchor is linked to it, so Reconciliation
	// lists it as the first checkpoint.
	var obs []model.AccountBalanceObservation
	if err := g.Where("account_id = ?", acct.ID).Find(&obs).Error; err != nil {
		t.Fatalf("list observations: %v", err)
	}
	if len(obs) != 1 || obs[0].Source != "manual" || !obs[0].ObservedQuantity.Equal(decimal.NewFromInt(1000)) {
		t.Fatalf("observations = %+v, want one manual 1000", obs)
	}
	if tx.CausedByObservationID == nil || *tx.CausedByObservationID != obs[0].ID {
		t.Errorf("opening_balance caused_by_observation_id = %v, want %d", tx.CausedByObservationID, obs[0].ID)
	}
	recon := service.NewReconciliationService(repository.NewTransactionRepository(g),
		repository.NewBalanceObservationRepository(g), repository.NewAccountRepository(g), 5)
	report, err := recon.Report(ctx, userID, acct.ID)
	if err != nil {
		t.Fatalf("reconciliation report: %v", err)
	}
	if len(report.Checkpoints) != 1 || report.Checkpoints[0].Kind != model.KindOpeningBalance ||
		!report.Checkpoints[0].Delta.Equal(decimal.NewFromInt(1000)) || report.NeedsAttention {
		t.Errorf("reconciliation = %+v, want one opening_balance checkpoint of 1000, no attention", report)
	}

	// Counts toward net worth (positions × price) but NOT income/spending.
	// Net worth comes from the service since #344 (single valuation
	// derivation; the repo no longer computes it).
	dashSvc := service.NewDashboardService(
		repository.NewDashboardRepository(g),
		valuation.NewService(
			repository.NewPositionRepository(g),
			repository.NewPriceRepository(g),
			repository.NewAssetRepository(g),
			repository.NewAccountRepository(g),
		),
	)
	summary, err := dashSvc.Summarize(ctx, repository.PersonalBook(userID), service.PeriodCurrentMonth)
	if err != nil {
		t.Fatalf("summarize: %v", err)
	}
	if summary.NetWorth != "1000" {
		t.Errorf("net worth = %s, want 1000 (opening balance counts)", summary.NetWorth)
	}
	if !summary.NetWorthComplete {
		t.Error("net_worth_complete = false, want true (primary-currency cash needs no price)")
	}
	if summary.Income != "0" || summary.Spending != "0" {
		t.Errorf("income=%s spending=%s, want 0/0 (opening_balance excluded from flow)", summary.Income, summary.Spending)
	}
}

// TestListResponse_DerivedBalance verifies the accounts API serves the
// valuation-derived balance (#291): the opening cash position values at
// quantity in the account's own quote asset, and an unpriced position flips
// balance_complete to false instead of silently contributing $0 (#282).
func TestListResponse_DerivedBalance(t *testing.T) {
	svc, userID, g := newAccountSvc(t)
	svc.WithValuation(valuation.NewService(
		repository.NewPositionRepository(g),
		repository.NewPriceRepository(g),
		repository.NewAssetRepository(g),
		repository.NewAccountRepository(g),
	))
	ctx := context.Background()

	in := validInput(tcSuffix(8))
	in.OpeningBalance = decimal.RequireFromString("123.45")
	acct, err := svc.Create(ctx, userID, in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	find := func(t *testing.T) service.AccountResponse {
		t.Helper()
		resps, _, err := svc.ListResponse(ctx, userID, repository.AccountFilter{})
		if err != nil {
			t.Fatalf("list response: %v", err)
		}
		for _, r := range resps {
			if r.ID == acct.ID {
				return r
			}
		}
		t.Fatalf("account %d not in list response", acct.ID)
		return service.AccountResponse{}
	}

	t.Run("cash position values at quantity", func(t *testing.T) {
		r := find(t)
		if !r.Balance.Equal(decimal.RequireFromString("123.45")) {
			t.Errorf("balance = %s, want 123.45", r.Balance)
		}
		if !r.BalanceComplete {
			t.Error("balance_complete = false, want true (same-asset cash needs no price)")
		}
		if r.UnpricedAssets == nil || len(r.UnpricedAssets) != 0 {
			t.Errorf("unpriced_assets = %#v, want [] (non-nil) when complete", r.UnpricedAssets)
		}
	})

	t.Run("unpriced position flips balance_complete", func(t *testing.T) {
		assetRepo := repository.NewAssetRepository(g)
		btc, err := assetRepo.EnsureBySymbolKind(ctx, "BTC", model.AssetKindCrypto, "Bitcoin")
		if err != nil {
			t.Fatalf("ensure BTC asset: %v", err)
		}
		posRepo := repository.NewPositionRepository(g)
		if err := posRepo.Upsert(ctx, &model.Position{
			UserID:    userID,
			AccountID: acct.ID,
			AssetID:   btc.ID,
			Quantity:  decimal.RequireFromString("0.5"),
		}); err != nil {
			t.Fatalf("upsert BTC position: %v", err)
		}

		r := find(t)
		if !r.Balance.Equal(decimal.RequireFromString("123.45")) {
			t.Errorf("balance = %s, want 123.45 (unpriced BTC excluded, not $0-coerced)", r.Balance)
		}
		if r.BalanceComplete {
			t.Error("balance_complete = true, want false (BTC has no price chain)")
		}
		if len(r.UnpricedAssets) != 1 || r.UnpricedAssets[0].AssetID != btc.ID ||
			r.UnpricedAssets[0].Symbol != "BTC" || r.UnpricedAssets[0].Kind != model.AssetKindCrypto {
			t.Errorf("unpriced_assets = %+v, want exactly BTC/crypto (#530)", r.UnpricedAssets)
		}

		single, err := svc.GetResponse(ctx, userID, acct.ID)
		if err != nil {
			t.Fatalf("get response: %v", err)
		}
		if !single.Balance.Equal(r.Balance) || single.BalanceComplete != r.BalanceComplete {
			t.Errorf("GetResponse balance=%s complete=%v, want %s/%v (must match ListResponse)",
				single.Balance, single.BalanceComplete, r.Balance, r.BalanceComplete)
		}
	})
}

// TestListResponse_UnpricedAssets verifies the accounts API names the holding
// behind a partial balance (#530): only a holding that never had a price is
// listed. A price of any age counts and carries its date.
func TestListResponse_UnpricedAssets(t *testing.T) {
	svc, userID, g := newAccountSvc(t)
	svc.WithValuation(valuation.NewService(
		repository.NewPositionRepository(g),
		repository.NewPriceRepository(g),
		repository.NewAssetRepository(g),
		repository.NewAccountRepository(g),
	))
	ctx := context.Background()

	in := validInput(tcSuffix(9))
	in.AccountType = "investment"
	in.OpeningBalance = decimal.RequireFromString("100")
	acct, err := svc.Create(ctx, userID, in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	symbol := "U530" + strings.ReplaceAll(tcSuffix(10), ".", "")
	asset, err := repository.NewAssetRepository(g).EnsureBySymbolKind(ctx, symbol, model.AssetKindEquity, "")
	if err != nil {
		t.Fatalf("ensure asset: %v", err)
	}
	if err := repository.NewPositionRepository(g).Upsert(ctx, &model.Position{
		UserID: userID, AccountID: acct.ID, AssetID: asset.ID, Quantity: decimal.RequireFromString("2"),
	}); err != nil {
		t.Fatalf("upsert position: %v", err)
	}
	prices := repository.NewPriceRepository(g)
	addPrice := func(t *testing.T, asOf time.Time, px string) {
		t.Helper()
		if err := prices.Insert(ctx, &model.Price{
			AssetID: asset.ID, QuoteAssetID: acct.PrimaryQuoteAssetID, AsOf: asOf,
			Price: decimal.RequireFromString(px), Source: "manual",
		}); err != nil {
			t.Fatalf("insert price: %v", err)
		}
	}
	get := func(t *testing.T) *service.AccountResponse {
		t.Helper()
		r, err := svc.GetResponse(ctx, userID, acct.ID)
		if err != nil {
			t.Fatalf("get response: %v", err)
		}
		return r
	}

	tests := []struct {
		name         string
		priceAge     time.Duration
		price        string
		wantBalance  string
		wantUnpriced []string
		wantValue    string
	}{
		{"no price names the holding", 0, "", "100", []string{symbol}, ""},
		{"old price counts", 30 * 24 * time.Hour, "40", "180", nil, "80"},
		{"newer price wins", time.Hour, "50.25", "200.5", nil, "100.5"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var priced *time.Time
			if tc.price != "" {
				at := time.Now().UTC().Add(-tc.priceAge).Truncate(time.Second)
				priced = &at
				addPrice(t, at, tc.price)
			}
			r := get(t)
			sameDate := func(got *time.Time) bool {
				return (got == nil) == (priced == nil) && (got == nil || got.Equal(*priced))
			}
			if !sameDate(r.PricesFrom) {
				t.Errorf("prices_from = %v, want %v", r.PricesFrom, priced)
			}
			if !r.Balance.Equal(decimal.RequireFromString(tc.wantBalance)) {
				t.Errorf("balance = %s, want %s", r.Balance, tc.wantBalance)
			}
			got := []string{}
			for _, u := range r.UnpricedAssets {
				got = append(got, u.Symbol)
				if u.Kind != model.AssetKindEquity || u.AssetID != asset.ID {
					t.Errorf("unpriced asset = %+v, want id %d kind equity", u, asset.ID)
				}
			}
			if len(got) != len(tc.wantUnpriced) || (len(got) == 1 && got[0] != tc.wantUnpriced[0]) {
				t.Errorf("unpriced symbols = %v, want %v", got, tc.wantUnpriced)
			}
			if r.BalanceComplete != (len(tc.wantUnpriced) == 0) {
				t.Errorf("balance_complete = %v, want %v", r.BalanceComplete, len(tc.wantUnpriced) == 0)
			}
			if r.Positions == nil || len(*r.Positions) != 2 {
				t.Fatalf("positions = %v, want cash and stock", r.Positions)
			}
			bySymbol := make(map[string]service.AccountPosition, 2)
			for _, position := range *r.Positions {
				bySymbol[position.Symbol] = position
			}
			cash := bySymbol[acct.Currency]
			if cash.Kind != model.AssetKindFiat || cash.Quantity.String() != "100" || cash.Value == nil || cash.Value.String() != "100" {
				t.Errorf("cash position = %+v, want 100 valued at 100", cash)
			}
			stock := bySymbol[symbol]
			if stock.Quantity.String() != "2" || stock.Kind != model.AssetKindEquity {
				t.Errorf("stock position = %+v, want 2 shares", stock)
			}
			if !sameDate(stock.PriceAsOf) || cash.PriceAsOf != nil {
				t.Errorf("price_as_of = %v (cash %v), want %v (cash nil)", stock.PriceAsOf, cash.PriceAsOf, priced)
			}
			if tc.wantValue == "" {
				if stock.Value != nil {
					t.Errorf("unpriced stock value = %s, want nil", stock.Value)
				}
			} else if stock.Value == nil || stock.Value.String() != tc.wantValue {
				t.Errorf("stock value = %v, want %s", stock.Value, tc.wantValue)
			}
			if cash.Price != nil || (stock.Price == nil) != (stock.Value == nil) || (stock.Price != nil && !stock.Price.Mul(stock.Quantity).Equal(*stock.Value)) {
				t.Errorf("price = %v (cash %v), want the value of one share (cash nil)", stock.Price, cash.Price)
			}
		})
	}

	// A gain needs the cost of every unit, so it goes when units come without one.
	// The cost is the bank's saved report covering exactly the ledger's units.
	item := model.PlaidItem{UserID: userID, PlaidItemID: "unpriced-" + tcSuffix(11), AccessTokenEnc: []byte("fixture")}
	if err := g.Create(&item).Error; err != nil {
		t.Fatal(err)
	}
	ledger := &model.Transaction{UserID: userID, AccountID: acct.ID, AssetID: asset.ID, Amount: decimal.NewFromInt(2),
		TransactionDate: time.Now().UTC(), Kind: model.KindFlow, Source: "manual"}
	if err := g.Create(ledger).Error; err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct{ quantity, cost, wantCost, wantGain string }{
		{"2", "", "", ""},
		{"2", "60", "60", "40.5"},
		{"2", "", "", ""},
		{"3", "", "", ""},
		{"4", "250", "250", "-49"},
	} {
		if err := g.Model(ledger).Update("amount", decimal.RequireFromString(step.quantity)).Error; err != nil {
			t.Fatal(err)
		}
		parts := fmt.Sprintf(`[{"quantity":"%s"}]`, step.quantity)
		if step.cost != "" {
			parts = fmt.Sprintf(`[{"quantity":"%s","cost":"%s"}]`, step.quantity, step.cost)
		}
		if err := g.Exec(`INSERT INTO plaid_holding_links (account_id, plaid_item_id, security_id, symbol, security_name, source_asset_id, ambiguous, as_of, present, quantity, parts)
			VALUES (?, ?, 'unpriced', ?, ?, ?, false, now(), true, ?, ?)
			ON CONFLICT (account_id, security_id) DO UPDATE SET quantity = EXCLUDED.quantity, parts = EXCLUDED.parts, present = true`,
			acct.ID, item.ID, symbol, symbol, asset.ID, step.quantity, parts).Error; err != nil {
			t.Fatal(err)
		}
		position := &model.Position{UserID: userID, AccountID: acct.ID, AssetID: asset.ID, Quantity: decimal.RequireFromString(step.quantity)}
		if step.cost != "" {
			cost := decimal.RequireFromString(step.cost)
			position.CostBasis = &cost
		}
		if err := repository.NewPositionRepository(g).Upsert(ctx, position); err != nil {
			t.Fatal(err)
		}
		text := func(d *decimal.Decimal) string {
			if d == nil {
				return ""
			}
			return d.String()
		}
		r := get(t)
		if g := r.HoldingsGain; (g == nil) != (step.wantGain == "") || (g != nil && (g.Gain.String() != step.wantGain || g.Cost.String() != step.wantCost || g.Unknown != 0)) {
			t.Errorf("holdings gain = %+v, want %s on %s", g, step.wantGain, step.wantCost)
		}
		for _, p := range *r.Positions {
			want := [2]string{step.wantCost, step.wantGain}
			if p.Kind == model.AssetKindFiat {
				want = [2]string{}
			}
			if got := [2]string{text(p.Cost), text(p.Gain)}; got != want {
				t.Errorf("%s of %s with cost %q: cost and gain = %v, want %v", step.quantity, p.Symbol, step.cost, got, want)
			}
		}
	}
}
