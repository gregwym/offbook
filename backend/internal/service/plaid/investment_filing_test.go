package plaid_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// Investment activity is filed as it arrives: trades and what the account
// earned in their fixed categories, the rest by the owner's rules and earlier
// choices.
func TestSyncItem_FilesInvestmentActivity(t *testing.T) {
	g := openPlaidTestDB(t)
	userID := seedPlaidTestUser(t, g)
	activity := func(id, kind, subtype, name string, amount, quantity float64, security any) map[string]any {
		return map[string]any{
			"investment_transaction_id": id, "account_id": "broker", "security_id": security, "amount": amount, "name": name,
			"date": time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly), "iso_currency_code": "USD",
			"type": kind, "subtype": subtype, "price": 0, "quantity": quantity, "fees": 0,
		}
	}
	reported := []any{
		activity("buy", "buy", "buy", "Bought coins", 20, 0.5, "coin"),
		activity("sell", "sell", "sell", "Sold coins", -10, -0.2, "coin"),
		activity("ruled-buy", "buy", "buy", "Special bonus buy", 6, 0.1, "coin"),
		activity("ruled-sell", "sell", "sell", "Special bonus sale", -7, -0.1, "coin"),
		activity("dividend", "cash", "dividend", "Quarterly payout", -5, 0, nil),
		activity("interest", "cash", "interest", "Cash interest", -3, 0, nil),
		activity("ruled", "cash", "interest", "Special bonus", -4, 0, nil),
		activity("deposit", "cash", "deposit", "Money added", -50, 0, nil),
		activity("withdrawal", "cash", "withdrawal", "Money sent", 30, 0, nil),
		activity("reward", "transfer", "transfer", "Coin reward", 0, 0.01, "coin"),
		activity("unnamed", "transfer", "transfer", "CREDIT", 0, 0.03, "coin"),
		activity("shares", "transfer", "transfer", "Distribution", 0, 10, "stock"),
		activity("withheld", "transfer", "transfer", "Distribution", 0, -4, "stock"),
		activity("paid-in-shares", "transfer", "transfer", "Stock dividend", 0, 2, "stock"),
		activity("split", "transfer", "split", "Stock dividend 6:1 split", 0, 50, "stock"),
		activity("reverse", "transfer", "split", "Reverse split", 0, -8, "stock"),
		activity("fraction", "transfer", "split", "Cash for a fraction", -9, 0, "stock"),
		activity("ruled-shares", "transfer", "transfer", "Special bonus shares", 0, 3, "stock"),
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		out := map[string]any{"request_id": "test", "accounts": []any{map[string]any{
			"account_id": "broker", "name": "Broker", "type": "investment", "subtype": "brokerage",
			"balances": map[string]any{"current": 0, "iso_currency_code": "USD"},
		}}, "item": map[string]any{
			"item_id": "review", "products": []string{"transactions"}, "billed_products": []string{"transactions"},
			"consented_products": []string{"transactions", "investments"},
		}}
		securities := []any{map[string]any{"security_id": "coin", "ticker_symbol": "BTC", "name": "Bitcoin", "type": "cryptocurrency", "is_cash_equivalent": false},
			map[string]any{"security_id": "stock", "ticker_symbol": "STKFILED", "name": "Filed Example", "type": "equity", "is_cash_equivalent": false}}
		switch r.URL.Path {
		case "/transactions/sync":
			out["added"], out["modified"], out["removed"] = []any{}, []any{}, []any{}
			out["next_cursor"], out["has_more"] = "done", false
		case "/investments/holdings/get":
			out["holdings"], out["securities"] = []any{}, securities
		case "/investments/transactions/get":
			out["investment_transactions"], out["securities"], out["total_investment_transactions"] = reported, securities, len(reported)
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(server.Close)
	category := func(slug string) int64 {
		var c model.Category
		if err := g.Where("slug = ?", slug).First(&c).Error; err != nil {
			t.Fatal(slug, err)
		}
		return c.ID
	}
	gifts := category("gifts-and-donations")
	if err := g.Create(&model.CategorizationRule{UserID: userID, Pattern: "SPECIAL BONUS", MatchType: "contains", CategoryID: &gifts, IsActive: true}).Error; err != nil {
		t.Fatal(err)
	}
	svc, _ := brokerageServices(t, g, userID, server.URL)
	sync := func() {
		t.Helper()
		if err := svc.SyncItem(t.Context(), userID, "review"); err != nil {
			t.Fatal(err)
		}
	}
	filed := func(id, slug, method string) model.Transaction {
		t.Helper()
		var row model.Transaction
		side := testutil.BankID
		if strings.HasSuffix(id, ":cash") {
			side = testutil.BankCash
		}
		if err := g.Where("user_id = ? AND "+side, userID, strings.TrimSuffix(id, ":cash")).First(&row).Error; err != nil {
			t.Fatal(id, err)
		}
		if slug == "" {
			if row.CategoryID != nil {
				t.Errorf("%s: filed under %d", id, *row.CategoryID)
			}
		} else if row.CategoryID == nil || *row.CategoryID != category(slug) || row.CategorizationMethod == nil || *row.CategorizationMethod != method {
			t.Errorf("%s: got %v %v, want %s by %s", id, row.CategoryID, row.CategorizationMethod, slug, method)
		}
		if row.Kind == model.KindFlow && row.Unsettled() != (slug == "") {
			t.Errorf("%s: filed by %v", id, row.CategorizationMethod)
		}
		return row
	}

	sync()
	bank := service.MethodBank
	filed("buy", model.InvestmentBuysCategorySlug, bank)
	filed("buy:cash", model.InvestmentBuysCategorySlug, bank)
	filed("sell", model.InvestmentSellsCategorySlug, bank)
	filed("sell:cash", model.InvestmentSellsCategorySlug, bank)
	for _, id := range []string{"ruled-buy", "ruled-buy:cash", "ruled-sell", "ruled-sell:cash"} {
		filed(id, "gifts-and-donations", "rule")
	}
	filed("dividend", model.DividendsCategorySlug, bank)
	filed("interest", model.InterestCategorySlug, bank)
	filed("ruled", "gifts-and-donations", "rule")
	filed("withdrawal", model.TransferCategorySlug, bank)
	filed("deposit", "", "")
	filed("reward", model.RewardsCategorySlug, bank)
	unnamed := filed("unnamed", "", "")
	filed("shares", model.TransferCategorySlug, bank)
	filed("withheld", model.TransferCategorySlug, bank)
	filed("paid-in-shares", model.DividendsCategorySlug, bank)
	filed("ruled-shares", "gifts-and-donations", "rule")
	for id, amount := range map[string]string{"split": "50", "reverse": "-8", "fraction": "9"} {
		if row := filed(id, model.StockSplitsCategorySlug, bank); !row.Amount.Equal(decimal.RequireFromString(amount)) {
			t.Errorf("%s: booked %s, want %s", id, row.Amount, amount)
		}
	}

	// The owner files one once, and the next one follows.
	if err := g.Model(&unnamed).Updates(map[string]any{"category_id": gifts, "categorization_method": "manual"}).Error; err != nil {
		t.Fatal(err)
	}
	reported = append(reported, activity("unnamed-2", "transfer", "transfer", "CREDIT", 0, 0.02, "coin"))
	sync()
	filed("unnamed", "gifts-and-donations", "manual")
	filed("unnamed-2", "gifts-and-donations", "history")
}
