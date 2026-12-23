package service_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// Reports leave out buys and sells, count other money that arrives under
// Investments as income, and count money that leaves it as spending. The Go
// and SQL versions of that answer agree.
func TestInvestmentCategoriesInReports(t *testing.T) {
	g := openTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	user := seedTestUser(t, g)
	account := model.Account{UserID: user, Name: "Broker", InstitutionSlug: "fixture", AccountType: "investment", PrimaryQuoteAssetID: testutil.LookupUSDAssetID(t, g)}
	if err := g.Create(&account).Error; err != nil {
		t.Fatal(err)
	}
	var investments model.Category
	if err := g.Where("slug = ?", model.InvestmentsCategorySlug).First(&investments).Error; err != nil {
		t.Fatal(err)
	}
	rewards := model.Category{Name: "Rewards", Slug: "synthetic-rewards", ParentID: &investments.ID}
	if err := g.Create(&rewards).Error; err != nil {
		t.Fatal(err)
	}
	for slug, want := range map[string]struct{ leftOut, refund bool }{
		"investment-buys": {leftOut: true}, "investment-sells": {leftOut: true}, "transfer": {leftOut: true},
		"investments": {}, "dividends": {}, "synthetic-rewards": {}, "income": {},
		"groceries": {refund: true},
	} {
		var c model.Category
		if err := g.Preload("Parent").Where("slug = ?", slug).First(&c).Error; err != nil {
			t.Fatal(slug, err)
		}
		row := model.Transaction{UserID: user, AccountID: account.ID, AssetID: account.PrimaryQuoteAssetID, CategoryID: &c.ID,
			Amount: decimal.NewFromInt(5), Source: "manual", TransactionDate: time.Now()}
		if err := g.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		var got struct{ IsTransfer, IsRefund bool }
		if err := g.Raw("SELECT is_transfer, is_refund FROM spend_lines WHERE id = ?", row.ID).Scan(&got).Error; err != nil {
			t.Fatal(err)
		}
		if got.IsTransfer != want.leftOut || got.IsRefund != want.refund {
			t.Errorf("%s: left out=%v refund=%v, want %+v", slug, got.IsTransfer, got.IsRefund, want)
		}
		if model.IsUncountedCategory(&c, c.Parent) != want.leftOut || model.IsIncomeCategory(&c, c.Parent) == (want.leftOut || want.refund) {
			t.Errorf("%s: the ledger and the reports disagree", slug)
		}
	}
}
