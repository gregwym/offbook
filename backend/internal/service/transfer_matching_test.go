package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

// newTransferFixture seeds a user with two same-currency accounts and
// returns the service under test plus both account ids.
func newTransferFixture(t *testing.T) (svc *service.TransferMatchingService, userID, accA, accB int64, g *gorm.DB) {
	t.Helper()
	g = openTestDB(t)
	userID = seedTestUser(t, g)
	accAModel := &model.Account{UserID: userID, Name: "Xfer-A-" + time.Now().Format("150405.000000"), InstitutionSlug: "fixture", AccountType: "checking", Currency: "USD"}
	accBModel := &model.Account{UserID: userID, Name: "Xfer-B-" + time.Now().Format("150405.000000"), InstitutionSlug: "fixture", AccountType: "savings", Currency: "USD"}
	if err := g.Create(accAModel).Error; err != nil {
		t.Fatalf("seed account A: %v", err)
	}
	if err := g.Create(accBModel).Error; err != nil {
		t.Fatalf("seed account B: %v", err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("account_id IN (?, ?)", accAModel.ID, accBModel.ID).Delete(&model.Transaction{})
		g.Unscoped().Delete(&model.Account{}, accAModel.ID)
		g.Unscoped().Delete(&model.Account{}, accBModel.ID)
	})
	svc = service.NewTransferMatchingService(repository.NewTransactionRepository(g))
	return svc, userID, accAModel.ID, accBModel.ID, g
}

func seedTransferTxn(t *testing.T, g *gorm.DB, userID, accountID int64, kind, amount string) *model.Transaction {
	t.Helper()
	if kind == "" {
		kind = model.KindFlow
	}
	tx := &model.Transaction{
		UserID: userID, AccountID: accountID, Kind: kind,
		Amount:          decimal.RequireFromString(amount),
		TransactionDate: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), Source: "manual",
	}
	if err := g.Create(tx).Error; err != nil {
		t.Fatalf("seed txn: %v", err)
	}
	return tx
}

// linkTransferDirect sets an existing reciprocal pair the way older data and
// investment trade legs store it: both rows point at each other.
func linkTransferDirect(t *testing.T, g *gorm.DB, a, b *model.Transaction) {
	t.Helper()
	if err := g.Model(&model.Transaction{}).Where("id = ?", a.ID).
		Updates(map[string]any{"is_transfer": true, "transfer_pair_id": b.ID}).Error; err != nil {
		t.Fatalf("link %d: %v", a.ID, err)
	}
	if err := g.Model(&model.Transaction{}).Where("id = ?", b.ID).
		Updates(map[string]any{"is_transfer": true, "transfer_pair_id": a.ID}).Error; err != nil {
		t.Fatalf("link %d: %v", b.ID, err)
	}
}

func TestTransferMatchingService_Unlink_RestoresBothLegs(t *testing.T) {
	svc, userID, accA, accB, g := newTransferFixture(t)
	ctx := context.Background()
	a := seedTransferTxn(t, g, userID, accA, "", "-80")
	b := seedTransferTxn(t, g, userID, accB, "", "80")
	linkTransferDirect(t, g, a, b)

	if err := svc.Unlink(ctx, userID, a.ID); err != nil {
		t.Fatalf("Unlink: %v", err)
	}

	txRepo := repository.NewTransactionRepository(g)
	reA, err := txRepo.GetByID(ctx, userID, a.ID)
	if err != nil {
		t.Fatalf("GetByID a: %v", err)
	}
	if reA.IsTransfer || reA.TransferPairID != nil {
		t.Fatalf("leg A still linked after Unlink: %+v", reA)
	}
	reB, err := txRepo.GetByID(ctx, userID, b.ID)
	if err != nil {
		t.Fatalf("GetByID b: %v", err)
	}
	if reB.IsTransfer || reB.TransferPairID != nil {
		t.Fatalf("leg B still linked after Unlink: %+v", reB)
	}
}

func TestTransferMatchingService_Unlink_UnknownTransaction(t *testing.T) {
	svc, userID, _, _, _ := newTransferFixture(t)
	if err := svc.Unlink(context.Background(), userID, 9_999_999_999); err != service.ErrTransactionNotFound {
		t.Fatalf("Unlink unknown: got %v, want ErrTransactionNotFound", err)
	}
}
