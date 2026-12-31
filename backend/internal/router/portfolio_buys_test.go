package router_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func (s *spendingSession) send(method, path, body string, want int) []byte {
	s.t.Helper()
	req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(s.cookie)
	res := httptest.NewRecorder()
	s.api.ServeHTTP(res, req)
	if res.Code != want {
		s.t.Fatalf("%s %s: got %d, want %d: %s", method, path, res.Code, want, res.Body)
	}
	return res.Body.Bytes()
}

func TestPortfolioUnpairedBuyThroughHTTPAndRecategorization(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	token := fmt.Sprintf("buy-%d", time.Now().UnixNano())
	usd := testutil.LookupUSDAssetID(t, db)
	stock, err := repository.NewAssetRepository(db).EnsureBySymbolKind(ctx, "B"+token, model.AssetKindEquity, "Sample shares")
	if err != nil {
		t.Fatal(err)
	}
	user := model.User{Email: token + "@example.test", LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal, PrimaryCurrencyAssetID: usd}
	s := newSpendingSession(t, db, &user)
	account := &model.Account{UserID: user.ID, Name: "Synthetic broker", InstitutionSlug: "synthetic", AccountType: "investment", PrimaryQuoteAssetID: usd, IsActive: true}
	if err := db.Create(account).Error; err != nil {
		t.Fatal(err)
	}
	var buy, transfer model.Category
	if err := db.Where("slug = ?", model.InvestmentBuysCategorySlug).First(&buy).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Where("slug = ?", model.TransferCategorySlug).First(&transfer).Error; err != nil {
		t.Fatal(err)
	}
	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -2)
	tx := &model.Transaction{UserID: user.ID, AccountID: account.ID, AssetID: stock.ID, CategoryID: &transfer.ID,
		Kind: model.KindFlow, Amount: decimal.NewFromInt(20), TransactionDate: day, Source: "manual"}
	if err := db.Create(tx).Error; err != nil {
		t.Fatal(err)
	}
	position := &model.Position{UserID: user.ID, AccountID: account.ID, AssetID: stock.ID, Quantity: decimal.NewFromInt(20)}
	if err := db.Create(position).Error; err != nil {
		t.Fatal(err)
	}
	price := &model.Price{AssetID: stock.ID, QuoteAssetID: usd, Price: decimal.NewFromInt(50), AsOf: day, Source: "test"}
	if err := db.Create(price).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Session{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Transaction{})
		db.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Position{})
		db.Unscoped().Where("account_id = ?", account.ID).Delete(&model.Account{})
		db.Unscoped().Delete(&user)
		db.Unscoped().Delete(&model.Price{}, price.ID)
		db.Unscoped().Delete(stock)
	})

	// The days include today: a report that ends yesterday stops showing the
	// cost of what is held now at noon UTC.
	from, to := day.Format(time.DateOnly), day.AddDate(0, 0, 3).Format(time.DateOnly)
	query := fmt.Sprintf("from=%s&to=%s", from, to)
	var summary struct {
		NetWorth string `json:"net_worth"`
		Income   string `json:"income"`
		Spending string `json:"spending"`
	}
	decodeSummary := func() string {
		t.Helper()
		var out struct {
			Data struct {
				NetWorth string `json:"net_worth"`
				Income   string `json:"income"`
				Spending string `json:"spending"`
			} `json:"data"`
		}
		body := s.send(http.MethodGet, "/dashboard/summary?period=last_30d", "", http.StatusOK)
		if err := json.Unmarshal(body, &out); err != nil {
			t.Fatal(err)
		}
		summary.NetWorth, summary.Income, summary.Spending = out.Data.NetWorth, out.Data.Income, out.Data.Spending
		return summary.NetWorth + " " + summary.Income + " " + summary.Spending
	}

	type activity struct {
		TransactionID  *int64  `json:"transaction_id"`
		Kind           string  `json:"kind"`
		Symbol         string  `json:"symbol"`
		Quantity       string  `json:"quantity"`
		Value          *string `json:"value"`
		ValueEstimated bool    `json:"value_estimated"`
		NetDeposit     string  `json:"net_deposit"`
	}
	type activityPage struct {
		Data  []activity `json:"data"`
		Total int        `json:"total"`
	}
	readActivity := func(kind string) activityPage {
		t.Helper()
		var out activityPage
		path := "/dashboard/portfolio/activity?" + query
		if kind != "" {
			path += "&kind=" + kind
		}
		if err := json.Unmarshal(s.send(http.MethodGet, path, "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	type portfolioBody struct {
		Data struct {
			Currency    string `json:"currency"`
			Start       string `json:"start"`
			End         string `json:"end"`
			Gain        struct{ Total, Market string }
			NetDeposits struct {
				Total       string `json:"total"`
				Deposits    string `json:"deposits"`
				Withdrawals string `json:"withdrawals"`
				Other       string `json:"other"`
			} `json:"net_deposits"`
			Holdings []struct {
				Symbol   string  `json:"symbol"`
				Quantity string  `json:"quantity"`
				Value    *string `json:"value"`
				Cost     *string `json:"cost"`
			} `json:"holdings"`
			Activity []activity `json:"activity"`
		} `json:"data"`
	}
	readPortfolio := func() portfolioBody {
		t.Helper()
		var out portfolioBody
		if err := json.Unmarshal(s.send(http.MethodGet, "/dashboard/portfolio?"+query, "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	type transactionPage struct {
		Data []model.Transaction `json:"data"`
	}
	readOriginal := func() model.Transaction {
		t.Helper()
		var out transactionPage
		if err := json.Unmarshal(s.send(http.MethodGet, "/transactions?transaction_id="+fmt.Sprint(tx.ID), "", http.StatusOK), &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Data) != 1 {
			t.Fatalf("original transaction rows = %+v", out.Data)
		}
		return out.Data[0]
	}
	ledgerCount := func() int64 {
		t.Helper()
		var count int64
		if err := db.Model(&model.Transaction{}).Where("account_id = ?", account.ID).Count(&count).Error; err != nil {
			t.Fatal(err)
		}
		return count
	}

	baselineSummary := decodeSummary()
	baselinePortfolio := readPortfolio()
	if baselinePortfolio.Data.NetDeposits.Deposits != "1000" || baselinePortfolio.Data.NetDeposits.Other != "0" ||
		len(baselinePortfolio.Data.Activity) != 1 || baselinePortfolio.Data.Activity[0].Kind != "deposit" {
		t.Fatalf("baseline portfolio = %+v", baselinePortfolio.Data)
	}
	if len(baselinePortfolio.Data.Holdings) != 1 || baselinePortfolio.Data.Holdings[0].Symbol != stock.Symbol ||
		baselinePortfolio.Data.Holdings[0].Quantity != "20" || baselinePortfolio.Data.Holdings[0].Cost != nil {
		t.Fatalf("baseline holding = %+v", baselinePortfolio.Data.Holdings)
	}
	if p := readActivity("buy"); p.Total != 0 || len(p.Data) != 0 {
		t.Fatalf("transfer appeared under Buy: %+v", p)
	}
	if p := readActivity("deposits"); p.Total != 1 || len(p.Data) != 1 || p.Data[0].TransactionID == nil || *p.Data[0].TransactionID != tx.ID {
		t.Fatalf("baseline deposits source = %+v", p)
	}

	// Change only the category through the ordinary transaction endpoint.
	s.send(http.MethodPatch, fmt.Sprintf("/transactions/%d", tx.ID), fmt.Sprintf(`{"category_id":%d}`, buy.ID), http.StatusOK)
	if got := ledgerCount(); got != 1 {
		t.Fatalf("recategorizing created ledger rows: %d", got)
	}
	original := readOriginal()
	if original.ID != tx.ID || original.AssetID != stock.ID || !original.Amount.Equal(decimal.NewFromInt(20)) ||
		original.Kind != model.KindFlow || original.CategoryID == nil || *original.CategoryID != buy.ID || original.TransferPairID != nil {
		t.Fatalf("original transaction changed beyond its category: %+v", original)
	}
	summaryAfter := decodeSummary()
	if summaryAfter != baselineSummary || summary.Income != "0" || summary.Spending != "0" {
		t.Fatalf("summary changed: %q -> %q (%+v)", baselineSummary, summaryAfter, summary)
	}

	buys := readActivity("buy")
	if buys.Total != 1 || len(buys.Data) != 1 {
		t.Fatalf("Buy activity = %+v", buys)
	}
	entry := buys.Data[0]
	if entry.TransactionID == nil || *entry.TransactionID != tx.ID || entry.Kind != "buy" || entry.Symbol != stock.Symbol ||
		entry.Quantity != "20" || entry.Value == nil || *entry.Value != "-1000" || !entry.ValueEstimated || entry.NetDeposit != "1000" {
		t.Fatalf("unpaired buy = %+v", entry)
	}
	portfolio := readPortfolio()
	if portfolio.Data.NetDeposits.Deposits != "1000" || portfolio.Data.NetDeposits.Other != "0" || portfolio.Data.NetDeposits.Total != "1000" ||
		portfolio.Data.Start != baselinePortfolio.Data.Start || portfolio.Data.End != baselinePortfolio.Data.End ||
		portfolio.Data.Gain.Total != baselinePortfolio.Data.Gain.Total || portfolio.Data.Gain.Market != baselinePortfolio.Data.Gain.Market ||
		len(portfolio.Data.Activity) != 1 || portfolio.Data.Activity[0].Kind != "buy" ||
		!portfolio.Data.Activity[0].ValueEstimated || portfolio.Data.Activity[0].Value == nil || *portfolio.Data.Activity[0].Value != "-1000" {
		t.Fatalf("portfolio after recategorizing = %+v", portfolio.Data)
	}
	if len(portfolio.Data.Holdings) != 1 || portfolio.Data.Holdings[0].Quantity != "20" ||
		portfolio.Data.Holdings[0].Cost == nil || *portfolio.Data.Holdings[0].Cost != "1000" {
		t.Fatalf("holding after recategorizing = %+v", portfolio.Data.Holdings)
	}
	if p := readActivity("deposits"); p.Total != 1 || len(p.Data) != 1 || p.Data[0].TransactionID == nil || *p.Data[0].TransactionID != tx.ID {
		t.Fatalf("deposits source after recategorizing = %+v", p)
	}
	all := readActivity("")
	if all.Total != 1 || len(all.Data) != 1 || all.Data[0].Kind != "buy" {
		t.Fatalf("all activity after recategorizing = %+v", all)
	}

	// Back to Transfer: the same single purchase disappears again.
	s.send(http.MethodPatch, fmt.Sprintf("/transactions/%d", tx.ID), fmt.Sprintf(`{"category_id":%d}`, transfer.ID), http.StatusOK)
	if got := ledgerCount(); got != 1 {
		t.Fatalf("changing back created ledger rows: %d", got)
	}
	if summaryAfter := decodeSummary(); summaryAfter != baselineSummary {
		t.Fatalf("summary changed after changing back: %q -> %q", baselineSummary, summaryAfter)
	}
	if p := readActivity("buy"); p.Total != 0 || len(p.Data) != 0 {
		t.Fatalf("Buy after changing back = %+v", p)
	}
	restored := readPortfolio()
	if restored.Data.NetDeposits.Deposits != "1000" || restored.Data.NetDeposits.Other != "0" ||
		restored.Data.End != baselinePortfolio.Data.End || len(restored.Data.Activity) != 1 ||
		restored.Data.Activity[0].Kind != "deposit" || restored.Data.Activity[0].ValueEstimated {
		t.Fatalf("restored portfolio = %+v", restored.Data)
	}
	if p := readActivity("deposits"); p.Total != 1 || len(p.Data) != 1 || p.Data[0].Kind != "deposit" || p.Data[0].ValueEstimated {
		t.Fatalf("restored deposits source = %+v", p)
	}
}
