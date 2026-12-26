package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func seedUnmatchedAccount(t *testing.T, g *gorm.DB, userID, assetID int64, suffix string) int64 {
	t.Helper()
	acct := &model.Account{
		UserID: userID, Name: "unmatched-" + suffix + "-" + time.Now().Format("150405.000000000"),
		InstitutionSlug: "manual", AccountType: "checking", Currency: "USD",
		PrimaryQuoteAssetID: assetID, IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", acct.ID).Delete(&model.AccountBalanceObservation{})
		g.Unscoped().Where("account_id = ?", acct.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, acct.ID)
	})
	return acct.ID
}

func seedUnmatchedMainAccount(t *testing.T, g *gorm.DB, userID int64) (int64, int64) {
	t.Helper()
	accountID, usdID := seedReconcileAccount(t, g, userID)
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", accountID).Delete(&model.Transaction{})
		g.Unscoped().Where("account_id = ?", accountID).Delete(&model.AccountBalanceObservation{})
	})
	return accountID, usdID
}

func seedUnmatchedTxn(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, amount string, day int, categoryID *int64, description string) *model.Transaction {
	t.Helper()
	desc := description
	tx := &model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: assetID, Kind: model.KindFlow,
		Amount: decimal.RequireFromString(amount), CategoryID: categoryID,
		Description: &desc, TransactionDate: time.Date(2026, 6, day, 0, 0, 0, 0, time.UTC), Source: "manual",
	}
	if err := g.Create(tx).Error; err != nil {
		t.Fatalf("seed txn: %v", err)
	}
	return tx
}

func seedUnmatchedObservation(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, observed string, at time.Time) *model.AccountBalanceObservation {
	t.Helper()
	obs := &model.AccountBalanceObservation{
		UserID: userID, AccountID: accountID, AssetID: assetID,
		ObservedQuantity: decimal.RequireFromString(observed), AsOf: at, Source: "manual",
	}
	if err := g.Create(obs).Error; err != nil {
		t.Fatalf("seed observation: %v", err)
	}
	return obs
}

func unmatchedReport(t *testing.T, g *gorm.DB, userID, accountID int64) *service.ReconciliationReport {
	t.Helper()
	svc := service.NewReconciliationService(
		repository.NewTransactionRepository(g),
		repository.NewBalanceObservationRepository(g),
		repository.NewAccountRepository(g),
		0.01,
	)
	report, err := svc.Report(context.Background(), userID, accountID)
	if err != nil {
		t.Fatalf("report: %v", err)
	}
	return report
}

func TestReconciliationService_UnmatchedTransfers(t *testing.T) {
	asOf := time.Date(2026, 6, 30, 12, 0, 0, 0, time.UTC)
	transfer := func(t *testing.T, g *gorm.DB) int64 {
		return categorySlugID(t, g, "transfer")
	}

	t.Run("matching balance with a one-sided transfer omits the field", func(t *testing.T) {
		g := openTestDB(t)
		userID := seedTestUser(t, g)
		accountID, usdID := seedUnmatchedMainAccount(t, g, userID)
		transferID := transfer(t, g)
		seedUnmatchedTxn(t, g, userID, accountID, usdID, "-500.00", 10, &transferID, "Move to external")
		seedUnmatchedObservation(t, g, userID, accountID, usdID, "-500.00", asOf)

		report := unmatchedReport(t, g, userID, accountID)
		if len(report.Checkpoints) != 1 {
			t.Fatalf("checkpoints = %d, want 1", len(report.Checkpoints))
		}
		cp := report.Checkpoints[0]
		if !cp.Difference.IsZero() {
			t.Fatalf("difference = %s, want 0", cp.Difference)
		}
		if cp.UnmatchedTransfers != nil {
			t.Fatalf("unmatched_transfers = %+v, want omitted", *cp.UnmatchedTransfers)
		}
		raw, err := json.Marshal(cp)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "unmatched_transfers") {
			t.Fatalf("zero-difference checkpoint JSON = %s, want no unmatched_transfers field", raw)
		}
	})

	t.Run("mismatched balance returns the one-sided transfer in the period", func(t *testing.T) {
		g := openTestDB(t)
		userID := seedTestUser(t, g)
		accountID, usdID := seedUnmatchedMainAccount(t, g, userID)
		seedUnmatchedAccount(t, g, userID, usdID, "savings")
		parent := transfer(t, g)
		child := &model.Category{Name: "External transfer", Slug: fmt.Sprintf("external-transfer-%d", time.Now().UnixNano()), ParentID: &parent}
		if err := g.Create(child).Error; err != nil {
			t.Fatalf("seed child category: %v", err)
		}
		t.Cleanup(func() { g.Unscoped().Delete(&model.Category{}, child.ID) })
		tx := seedUnmatchedTxn(t, g, userID, accountID, usdID, "-500.00", 10, &child.ID, "Move to external")
		seedUnmatchedObservation(t, g, userID, accountID, usdID, "-450.00", asOf)

		cp := unmatchedReport(t, g, userID, accountID).Checkpoints[0]
		if cp.Difference.IsZero() {
			t.Fatal("difference = 0, want nonzero")
		}
		if cp.UnmatchedTransfers == nil {
			t.Fatal("unmatched_transfers missing for a nonzero difference")
		}
		rows := *cp.UnmatchedTransfers
		if len(rows) != 1 {
			t.Fatalf("unmatched_transfers = %+v, want 1 row", rows)
		}
		row := rows[0]
		if row.ID != tx.ID || row.Date != "2026-06-10" || row.Description == nil || *row.Description != "Move to external" || !row.Amount.Equal(decimal.RequireFromString("-500")) {
			t.Fatalf("row = %+v, want id %d date 2026-06-10 description Move to external amount -500", row, tx.ID)
		}
	})

	t.Run("counterpart four days later matches and is not listed", func(t *testing.T) {
		g := openTestDB(t)
		userID := seedTestUser(t, g)
		accountID, usdID := seedUnmatchedMainAccount(t, g, userID)
		otherID := seedUnmatchedAccount(t, g, userID, usdID, "savings")
		transferID := transfer(t, g)
		seedUnmatchedTxn(t, g, userID, accountID, usdID, "-500.00", 10, &transferID, "Move out")
		seedUnmatchedTxn(t, g, userID, otherID, usdID, "500.00", 14, nil, "Move in")
		seedUnmatchedObservation(t, g, userID, accountID, usdID, "-450.00", asOf)

		cp := unmatchedReport(t, g, userID, accountID).Checkpoints[0]
		if cp.UnmatchedTransfers == nil || len(*cp.UnmatchedTransfers) != 0 {
			t.Fatalf("unmatched_transfers = %+v, want empty", cp.UnmatchedTransfers)
		}
	})

	t.Run("counterpart six days apart is listed", func(t *testing.T) {
		g := openTestDB(t)
		userID := seedTestUser(t, g)
		accountID, usdID := seedUnmatchedMainAccount(t, g, userID)
		otherID := seedUnmatchedAccount(t, g, userID, usdID, "savings")
		transferID := transfer(t, g)
		tx := seedUnmatchedTxn(t, g, userID, accountID, usdID, "-500.00", 10, &transferID, "Move out")
		seedUnmatchedTxn(t, g, userID, otherID, usdID, "500.00", 16, nil, "Move in")
		seedUnmatchedObservation(t, g, userID, accountID, usdID, "-450.00", asOf)

		cp := unmatchedReport(t, g, userID, accountID).Checkpoints[0]
		if cp.UnmatchedTransfers == nil || len(*cp.UnmatchedTransfers) != 1 || (*cp.UnmatchedTransfers)[0].ID != tx.ID {
			t.Fatalf("unmatched_transfers = %+v, want only txn %d", cp.UnmatchedTransfers, tx.ID)
		}
	})

	t.Run("paired transfers and non-transfer categories are not listed", func(t *testing.T) {
		g := openTestDB(t)
		userID := seedTestUser(t, g)
		accountID, usdID := seedUnmatchedMainAccount(t, g, userID)
		otherID := seedUnmatchedAccount(t, g, userID, usdID, "savings")
		transferID := transfer(t, g)
		groceriesID := categorySlugID(t, g, "groceries")
		seedUnmatchedTxn(t, g, userID, accountID, usdID, "-500.00", 10, &transferID, "Paired out")
		seedUnmatchedTxn(t, g, userID, otherID, usdID, "500.00", 10, &transferID, "Paired in")
		seedUnmatchedTxn(t, g, userID, accountID, usdID, "-300.00", 12, &groceriesID, "Groceries")
		seedUnmatchedObservation(t, g, userID, accountID, usdID, "-700.00", asOf)

		cp := unmatchedReport(t, g, userID, accountID).Checkpoints[0]
		if cp.UnmatchedTransfers == nil || len(*cp.UnmatchedTransfers) != 0 {
			t.Fatalf("unmatched_transfers = %+v, want empty", cp.UnmatchedTransfers)
		}
	})

	t.Run("shares do not explain a difference in cash", func(t *testing.T) {
		g := openTestDB(t)
		userID := seedTestUser(t, g)
		accountID, usdID := seedUnmatchedMainAccount(t, g, userID)
		transferID := transfer(t, g)
		seedUnmatchedTxn(t, g, userID, accountID, testutil.LookupAssetID(t, g, "EUR", "fiat"), "10", 10, &transferID, "Another asset")
		seedUnmatchedObservation(t, g, userID, accountID, usdID, "50.00", asOf)

		for _, cp := range unmatchedReport(t, g, userID, accountID).Checkpoints {
			if cp.UnmatchedTransfers == nil || len(*cp.UnmatchedTransfers) != 0 {
				t.Fatalf("unmatched_transfers = %+v, want empty", cp.UnmatchedTransfers)
			}
		}
	})

	t.Run("same amount in a different asset is not a counterpart", func(t *testing.T) {
		g := openTestDB(t)
		userID := seedTestUser(t, g)
		accountID, usdID := seedUnmatchedMainAccount(t, g, userID)
		eurID := testutil.LookupAssetID(t, g, "EUR", "fiat")
		otherID := seedUnmatchedAccount(t, g, userID, eurID, "eur")
		transferID := transfer(t, g)
		tx := seedUnmatchedTxn(t, g, userID, accountID, usdID, "-500.00", 10, &transferID, "Move out")
		seedUnmatchedTxn(t, g, userID, otherID, eurID, "500.00", 10, nil, "Euro move in")
		seedUnmatchedObservation(t, g, userID, accountID, usdID, "-450.00", asOf)

		cp := unmatchedReport(t, g, userID, accountID).Checkpoints[0]
		if cp.UnmatchedTransfers == nil || len(*cp.UnmatchedTransfers) != 1 || (*cp.UnmatchedTransfers)[0].ID != tx.ID {
			t.Fatalf("unmatched_transfers = %+v, want only txn %d", cp.UnmatchedTransfers, tx.ID)
		}
	})

	t.Run("transfer outside the checkpoint period is not listed", func(t *testing.T) {
		g := openTestDB(t)
		userID := seedTestUser(t, g)
		accountID, usdID := seedUnmatchedMainAccount(t, g, userID)
		transferID := transfer(t, g)
		groceriesID := categorySlugID(t, g, "groceries")
		seedUnmatchedTxn(t, g, userID, accountID, usdID, "-100.00", 5, &groceriesID, "Groceries")
		seedUnmatchedTxn(t, g, userID, accountID, usdID, "-500.00", 10, &transferID, "Earlier move out")
		seedUnmatchedObservation(t, g, userID, accountID, usdID, "-590.00", time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC))
		seedUnmatchedTxn(t, g, userID, accountID, usdID, "-200.00", 20, &groceriesID, "Later groceries")
		seedUnmatchedObservation(t, g, userID, accountID, usdID, "-750.00", asOf)

		report := unmatchedReport(t, g, userID, accountID)
		if len(report.Checkpoints) != 2 {
			t.Fatalf("checkpoints = %d, want 2", len(report.Checkpoints))
		}
		latest, earlier := report.Checkpoints[0], report.Checkpoints[1]
		if latest.Difference.IsZero() || earlier.Difference.IsZero() {
			t.Fatalf("differences = %s / %s, want both nonzero", latest.Difference, earlier.Difference)
		}
		if latest.UnmatchedTransfers == nil || len(*latest.UnmatchedTransfers) != 0 {
			t.Fatalf("latest period unmatched_transfers = %+v, want empty", latest.UnmatchedTransfers)
		}
		if earlier.UnmatchedTransfers == nil || len(*earlier.UnmatchedTransfers) != 1 || (*earlier.UnmatchedTransfers)[0].Description == nil || *(*earlier.UnmatchedTransfers)[0].Description != "Earlier move out" {
			t.Fatalf("earlier period unmatched_transfers = %+v, want the earlier transfer", earlier.UnmatchedTransfers)
		}
	})
}
