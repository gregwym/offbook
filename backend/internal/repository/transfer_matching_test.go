package repository_test

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
)

// seedTransferFixtureAccounts creates two accounts (same USD asset) for a
// freshly seeded user.
func seedTransferFixtureAccounts(t *testing.T, g *gorm.DB) (userID, accA, accB int64) {
	t.Helper()
	userID = seedTestUser(t, g)
	usdID := lookupUSDAssetID(t, g)
	a := &model.Account{UserID: userID, Name: "xfer-A", InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD", PrimaryQuoteAssetID: usdID}
	b := &model.Account{UserID: userID, Name: "xfer-B", InstitutionSlug: "fixture", AccountType: "savings", Currency: "USD", PrimaryQuoteAssetID: usdID}
	if err := g.Create(a).Error; err != nil {
		t.Fatalf("seed account A: %v", err)
	}
	if err := g.Create(b).Error; err != nil {
		t.Fatalf("seed account B: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Delete(&model.Account{}, a.ID)
		g.Unscoped().Delete(&model.Account{}, b.ID)
	})
	return userID, a.ID, b.ID
}

func seedFlowTxn(t *testing.T, g *gorm.DB, userID, accountID, assetID int64, amount string, date string) *model.Transaction {
	t.Helper()
	d, err := time.Parse("2006-01-02", date)
	if err != nil {
		t.Fatalf("parse date: %v", err)
	}
	tx := &model.Transaction{
		UserID: userID, AccountID: accountID, AssetID: assetID,
		Kind: model.KindFlow, Amount: decimal.RequireFromString(amount),
		TransactionDate: d, Source: "manual",
	}
	if err := g.Create(tx).Error; err != nil {
		t.Fatalf("seed flow txn: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Transaction{}, tx.ID) })
	return tx
}

func TestUnlinkTransferPair_RestoresBothLegs(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, accB := seedTransferFixtureAccounts(t, g)
	usdID := lookupUSDAssetID(t, g)

	a := seedFlowTxn(t, g, userID, accA, usdID, "-150", "2026-06-07")
	b := seedFlowTxn(t, g, userID, accB, usdID, "150", "2026-06-07")
	if err := g.Model(&model.Transaction{}).Where("id = ?", a.ID).
		Updates(map[string]any{"is_transfer": true, "transfer_pair_id": b.ID}).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Model(&model.Transaction{}).Where("id = ?", b.ID).
		Updates(map[string]any{"is_transfer": true, "transfer_pair_id": a.ID}).Error; err != nil {
		t.Fatal(err)
	}

	if err := repo.UnlinkTransferPair(ctx, userID, a.ID); err != nil {
		t.Fatalf("UnlinkTransferPair: %v", err)
	}
	for _, id := range []int64{a.ID, b.ID} {
		row, err := repo.GetByID(ctx, userID, id)
		if err != nil {
			t.Fatalf("GetByID %d after unlink: %v", id, err)
		}
		if row.IsTransfer || row.TransferPairID != nil {
			t.Fatalf("row %d still linked after unlink: %+v", id, row)
		}
	}
}

func TestUnlinkTransferPair_NotFoundWhenNotLinked(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, _ := seedTransferFixtureAccounts(t, g)
	usdID := lookupUSDAssetID(t, g)

	a := seedFlowTxn(t, g, userID, accA, usdID, "-10", "2026-06-07")

	if err := repo.UnlinkTransferPair(ctx, userID, a.ID); err != repository.ErrNotFound {
		t.Fatalf("UnlinkTransferPair on unlinked txn: got %v, want ErrNotFound", err)
	}
}

func TestUnlinkTransferPair_CrossTenantRejected(t *testing.T) {
	g := openTestDB(t)
	ctx := context.Background()
	repo := repository.NewTransactionRepository(g)
	userID, accA, _ := seedTransferFixtureAccounts(t, g)
	otherUserID, _, otherAccB := seedTransferFixtureAccounts(t, g)
	usdID := lookupUSDAssetID(t, g)

	a := seedFlowTxn(t, g, userID, accA, usdID, "-20", "2026-06-07")
	otherB := seedFlowTxn(t, g, otherUserID, otherAccB, usdID, "20", "2026-06-07")
	if err := g.Model(&model.Transaction{}).Where("id = ?", a.ID).
		Updates(map[string]any{"is_transfer": true, "transfer_pair_id": otherB.ID}).Error; err != nil {
		t.Fatal(err)
	}

	if err := repo.UnlinkTransferPair(ctx, otherUserID, a.ID); err != repository.ErrNotFound {
		t.Fatalf("cross-tenant UnlinkTransferPair: got %v, want ErrNotFound", err)
	}
	row, err := repo.GetByID(ctx, userID, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !row.IsTransfer || row.TransferPairID == nil {
		t.Fatalf("owner's row changed by another user's unlink: %+v", row)
	}
}
