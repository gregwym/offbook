package service_test

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// Reports leave out what is under Investments, like Transfer, and count what
// arrives under Income as income. The Go and SQL versions of that answer agree.
func TestInvestmentCategoriesInReports(t *testing.T) {
	g := openTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	user := seedTestUser(t, g)
	account := model.Account{UserID: user, Name: "Broker", InstitutionSlug: "fixture", AccountType: "investment", PrimaryQuoteAssetID: testutil.LookupUSDAssetID(t, g)}
	if err := g.Create(&account).Error; err != nil {
		t.Fatal(err)
	}
	for slug, parent := range map[string]string{"own-earnings": model.IncomeCategorySlug, "own-swaps": model.InvestmentsCategorySlug} {
		var p model.Category
		if err := g.Where("slug = ?", parent).First(&p).Error; err != nil {
			t.Fatal(err)
		}
		if err := g.Create(&model.Category{Name: slug, Slug: slug, ParentID: &p.ID}).Error; err != nil {
			t.Fatal(err)
		}
	}
	for slug, want := range map[string]struct{ leftOut, refund bool }{
		"investment-buys": {leftOut: true}, "investment-sells": {leftOut: true}, "transfer": {leftOut: true},
		"investments": {leftOut: true}, "own-swaps": {leftOut: true},
		"income": {}, "interest": {}, "dividends": {}, "rewards": {}, "own-earnings": {},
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

// A card reward the bank names is income, whatever general category the bank
// gives it. What the owner chose for the same name before comes first.
func TestBankRewards(t *testing.T) {
	g := openTestDB(t).Begin()
	t.Cleanup(func() { g.Rollback() })
	user := seedTestUser(t, g)
	account := model.Account{UserID: user, Name: "Card", InstitutionSlug: "fixture", AccountType: "credit_card", PrimaryQuoteAssetID: testutil.LookupUSDAssetID(t, g)}
	if err := g.Create(&account).Error; err != nil {
		t.Fatal(err)
	}
	slugs := map[int64]string{}
	var categories []model.Category
	if err := g.Find(&categories).Error; err != nil {
		t.Fatal(err)
	}
	for _, c := range categories {
		slugs[c.ID] = c.Slug
	}
	transfer := repository.BankCategory{Product: "bank", Primary: "TRANSFER_IN", Detailed: "TRANSFER_IN_OTHER_TRANSFER_IN"}
	check := func(name string, amount int64, bank repository.BankCategory, want string) {
		t.Helper()
		filer, err := service.LoadFiler(t.Context(), g, user, repository.ShownAccounts(user))
		if err != nil {
			t.Fatal(err)
		}
		row := model.Transaction{UserID: user, AccountID: account.ID, AssetID: account.PrimaryQuoteAssetID,
			Amount: decimal.NewFromInt(amount), Description: &name, Source: "plaid", TransactionDate: time.Now()}
		got := ""
		if filing := filer.File(&row, bank); filing.Category != 0 {
			got = slugs[filing.Category]
		}
		if got != want {
			t.Errorf("%s %d as %s: %q, want %q", name, amount, bank.Detailed, got, want)
		}
	}
	check("CASH BACK REWARD", 8, transfer, "rewards")
	check("CASH BACK REWARD", 8, repository.BankCategory{Product: "bank"}, "rewards")
	check("Cash Redemption", 8, repository.BankCategory{Product: "bank", Primary: "INCOME", Detailed: "INCOME_OTHER_INCOME"}, "rewards")
	check("POINTS REDEEMED", 8, transfer, "rewards")
	check("Redemption of 1,200 reward points", 8, transfer, "rewards")
	check("Miles redeemed for statement credit", 8, repository.BankCategory{}, "rewards")
	check("POINTS REDEEMED", -8, transfer, "transfer")
	check("Gift card redeemed", 8, transfer, "transfer")
	check("CASH BACK REWARD", -8, transfer, "transfer")
	check("FROM REWARDS CHECKING", 8, transfer, "transfer")
	check("REWARDS CREDIT CARD PAYMENT", 8, repository.BankCategory{}, "")
	check("CASH BACK CREDIT CARD PAYMENT", 8, repository.BankCategory{}, "")
	check("CREDIT CARD REWARDS CREDIT", 8, repository.BankCategory{}, "rewards")
	check("REWARDS CREDIT CARD PAYMENT", 8, repository.BankCategory{Product: "bank", Primary: "LOAN_PAYMENTS", Detailed: "LOAN_PAYMENTS_CREDIT_CARD_PAYMENT"}, "transfer")

	var refunds model.Category
	if err := g.Where("slug = 'shopping'").First(&refunds).Error; err != nil {
		t.Fatal(err)
	}
	name, manual := "CASH BACK REWARD", "manual"
	if err := g.Create(&model.Transaction{UserID: user, AccountID: account.ID, AssetID: account.PrimaryQuoteAssetID, CategoryID: &refunds.ID,
		CategorizationMethod: &manual, Amount: decimal.NewFromInt(5), Description: &name, Source: "manual", TransactionDate: time.Now()}).Error; err != nil {
		t.Fatal(err)
	}
	check("CASH BACK REWARD", 8, repository.BankCategory{Product: "bank"}, "shopping")
}
