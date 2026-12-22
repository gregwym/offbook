package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// TestSpending_TransferByCategoryOnly covers #447 and #814: reports only
// exclude the Transfers category. An opposite-amount row in another account
// counts by its amount until the owner files it under Transfers, which takes
// it out, and a lone row still counts.
func TestSpending_TransferByCategoryOnly(t *testing.T) {
	dash, userID, checkingID, g := newDashboardSvc(t)
	ctx := context.Background()

	savings := &model.Account{
		UserID: userID, Name: "Savings-" + time.Now().Format("150405.000000"),
		InstitutionSlug: "fixture", AccountType: "savings", Currency: "USD",
	}
	if err := g.Create(savings).Error; err != nil {
		t.Fatalf("seed savings: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", savings.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, savings.ID)
	})

	d := func(day int) time.Time { return time.Date(2026, 5, day, 0, 0, 0, 0, time.UTC) }
	seed := func(acct int64, day int, amt, desc string) *model.Transaction {
		tx := &model.Transaction{
			UserID: userID, AccountID: acct, Amount: decimal.RequireFromString(amt),
			Description: &desc, TransactionDate: d(day), Source: "manual",
		}
		if err := g.Create(tx).Error; err != nil {
			t.Fatalf("seed %s: %v", desc, err)
		}
		return tx
	}
	seed(checkingID, 1, "3000.00", "Payroll")
	seed(checkingID, 3, "-82.15", "Whole Foods")
	seed(checkingID, 5, "-1500.00", "Landlord")
	out := seed(checkingID, 9, "-500.00", "Transfer to Savings")
	in := seed(savings.ID, 10, "500.00", "Transfer from Checking") // 1 day later

	check := func(t *testing.T, wantIncome, wantSpend string) {
		t.Helper()
		sum, err := dash.Summarize(ctx, repository.PersonalBook(userID), service.PeriodCurrentMonth)
		if err != nil {
			t.Fatal(err)
		}
		if !decimal.RequireFromString(sum.Income).Equal(decimal.RequireFromString(wantIncome)) {
			t.Errorf("income = %s, want %s", sum.Income, wantIncome)
		}
		if !decimal.RequireFromString(sum.Spending).Equal(decimal.RequireFromString(wantSpend)) {
			t.Errorf("spending = %s, want %s", sum.Spending, wantSpend)
		}
		merchants, err := dash.TopMerchants(ctx, repository.PersonalBook(userID), d(1), time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range merchants {
			if m.Merchant == "Transfer to Savings" && wantSpend == "1582.15" {
				t.Errorf("transfer-category row leaked into top merchants: %+v", m)
			}
		}
	}

	t.Run("opposite amounts count until filed under Transfers", func(t *testing.T) { check(t, "3500.00", "2082.15") })

	t.Run("filing both rows under Transfers excludes them", func(t *testing.T) {
		var transfer model.Category
		if err := g.Where("slug = ?", model.TransferCategorySlug).Take(&transfer).Error; err != nil {
			t.Fatal(err)
		}
		method := "manual"
		if err := g.Model(&model.Transaction{}).Where("id IN ?", []int64{out.ID, in.ID}).
			Updates(map[string]any{"category_id": transfer.ID, "categorization_method": method}).Error; err != nil {
			t.Fatal(err)
		}
		for _, id := range []int64{out.ID, in.ID} {
			var got model.Transaction
			if err := g.First(&got, id).Error; err != nil {
				t.Fatal(err)
			}
			if got.CategoryID == nil || *got.CategoryID != transfer.ID || got.CategorizationMethod == nil || *got.CategorizationMethod != "manual" {
				t.Errorf("row %d after filing: category %v method %v", id, got.CategoryID, got.CategorizationMethod)
			}
		}
		check(t, "3000.00", "1582.15")
	})

	t.Run("lone unmatched row still counts", func(t *testing.T) {
		seed(checkingID, 20, "-40.00", "Solo")
		sum, err := dash.Summarize(ctx, repository.PersonalBook(userID), service.PeriodCurrentMonth)
		if err != nil {
			t.Fatal(err)
		}
		if !decimal.RequireFromString(sum.Spending).Equal(decimal.RequireFromString("1622.15")) {
			t.Errorf("spending = %s, want 1622.15", sum.Spending)
		}
	})
}
