package service_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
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

func TestTransferMatchingService_Confirm_Succeeds(t *testing.T) {
	svc, userID, accA, accB, g := newTransferFixture(t)
	ctx := context.Background()
	a := seedTransferTxn(t, g, userID, accA, "", "-100")
	b := seedTransferTxn(t, g, userID, accB, "", "100")

	linkedA, linkedB, err := svc.Confirm(ctx, userID, a.ID, b.ID)
	if err != nil {
		t.Fatalf("Confirm: %v", err)
	}
	if !linkedA.IsTransfer || !linkedB.IsTransfer {
		t.Fatalf("expected both legs linked")
	}
}

func TestTransferMatchingService_Confirm_RejectsSameAccount(t *testing.T) {
	svc, userID, accA, _, g := newTransferFixture(t)
	ctx := context.Background()
	a := seedTransferTxn(t, g, userID, accA, "", "-50")
	b := seedTransferTxn(t, g, userID, accA, "", "50")

	if _, _, err := svc.Confirm(ctx, userID, a.ID, b.ID); !errors.Is(err, service.ErrTransferSameAccount) {
		t.Fatalf("Confirm same-account pair: got %v, want ErrTransferSameAccount", err)
	}
}

func TestTransferMatchingService_Confirm_RejectsNonFlowKind(t *testing.T) {
	svc, userID, accA, accB, g := newTransferFixture(t)
	ctx := context.Background()
	a := seedTransferTxn(t, g, userID, accA, model.KindAdjustment, "-50")
	b := seedTransferTxn(t, g, userID, accB, "", "50")

	if _, _, err := svc.Confirm(ctx, userID, a.ID, b.ID); !errors.Is(err, service.ErrTransferNotFlow) {
		t.Fatalf("Confirm with a non-flow leg: got %v, want ErrTransferNotFlow", err)
	}
}

func TestTransferMatchingService_Confirm_RejectsAmountMismatch(t *testing.T) {
	svc, userID, accA, accB, g := newTransferFixture(t)
	ctx := context.Background()
	a := seedTransferTxn(t, g, userID, accA, "", "-50")
	b := seedTransferTxn(t, g, userID, accB, "", "40")

	if _, _, err := svc.Confirm(ctx, userID, a.ID, b.ID); !errors.Is(err, service.ErrTransferAmountMismatch) {
		t.Fatalf("Confirm with mismatched amounts: got %v, want ErrTransferAmountMismatch", err)
	}
}

func TestTransferMatchingService_Confirm_RejectsAlreadyLinked(t *testing.T) {
	svc, userID, accA, accB, g := newTransferFixture(t)
	ctx := context.Background()
	a := seedTransferTxn(t, g, userID, accA, "", "-50")
	b := seedTransferTxn(t, g, userID, accB, "", "50")
	c := seedTransferTxn(t, g, userID, accB, "", "-50")

	if _, _, err := svc.Confirm(ctx, userID, a.ID, b.ID); err != nil {
		t.Fatalf("first Confirm: %v", err)
	}
	if _, _, err := svc.Confirm(ctx, userID, a.ID, c.ID); !errors.Is(err, service.ErrTransferAlreadyLinked) {
		t.Fatalf("Confirm an already-linked leg: got %v, want ErrTransferAlreadyLinked", err)
	}
}

func TestTransferMatchingService_Confirm_RejectsUnknownTransaction(t *testing.T) {
	svc, userID, accA, _, g := newTransferFixture(t)
	ctx := context.Background()
	a := seedTransferTxn(t, g, userID, accA, "", "-50")

	if _, _, err := svc.Confirm(ctx, userID, a.ID, 9_999_999_999); !errors.Is(err, service.ErrTransactionNotFound) {
		t.Fatalf("Confirm against a nonexistent id: got %v, want ErrTransactionNotFound", err)
	}
}

func TestTransferMatchingService_Unlink_RestoresBothLegs(t *testing.T) {
	svc, userID, accA, accB, g := newTransferFixture(t)
	ctx := context.Background()
	a := seedTransferTxn(t, g, userID, accA, "", "-80")
	b := seedTransferTxn(t, g, userID, accB, "", "80")
	if _, _, err := svc.Confirm(ctx, userID, a.ID, b.ID); err != nil {
		t.Fatalf("Confirm: %v", err)
	}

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

func TestTransferMatchingService_ProposeMatches_TenantIsolation(t *testing.T) {
	svc, userID, accA, accB, g := newTransferFixture(t)
	_, otherUserID, otherAccA, otherAccB, _ := newTransferFixture(t)
	ctx := context.Background()

	seedTransferTxn(t, g, userID, accA, "", "-60")
	seedTransferTxn(t, g, userID, accB, "", "60")
	seedTransferTxn(t, g, otherUserID, otherAccA, "", "-60")
	seedTransferTxn(t, g, otherUserID, otherAccB, "", "60")

	candidates, err := svc.ProposeMatches(ctx, userID)
	if err != nil {
		t.Fatalf("ProposeMatches: %v", err)
	}
	if len(candidates) != 1 {
		t.Fatalf("got %d candidates, want 1 (other user's matching pair must not leak)", len(candidates))
	}
	if candidates[0].A.UserID != userID || candidates[0].B.UserID != userID {
		t.Fatalf("candidate pair references a different user: %+v", candidates[0])
	}
}

// Pause a confirmation at the repository boundary so a competing write
// commits first, without timing assumptions.
type competingPair struct {
	repository.TransactionRepository
	beforeLink func()
}

func (r competingPair) LinkTransferPair(ctx context.Context, uid, a, b int64) (*model.Transaction, *model.Transaction, error) {
	r.beforeLink()
	return r.TransactionRepository.LinkTransferPair(ctx, uid, a, b)
}

func TestTransferMatchingService_CompetingPair(t *testing.T) {
	first, u, from, to, db := newTransferFixture(t)
	a := seedTransferTxn(t, db, u, from, "", "-1")
	b := seedTransferTxn(t, db, u, to, "", "1")
	c := seedTransferTxn(t, db, u, to, "", "1")
	ctx := t.Context()
	repo := repository.NewTransactionRepository(db)
	second := service.NewTransferMatchingService(competingPair{repo, func() {
		left, right, err := first.Confirm(ctx, u, b.ID, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if left.ID != b.ID || right.ID != a.ID {
			t.Fatal("confirmed pair returned in a different order")
		}
	}})
	_, _, err := second.Confirm(ctx, u, a.ID, c.ID)
	if !errors.Is(err, service.ErrTransferAlreadyLinked) {
		t.Errorf("second confirmation: got %v, want already linked", err)
	}
	for id, want := range map[int64]int64{a.ID: b.ID, b.ID: a.ID, c.ID: 0} {
		row, e := repo.GetByID(ctx, u, id)
		if e != nil {
			t.Fatal(e)
		}
		var got int64
		if row.TransferPairID != nil {
			got = *row.TransferPairID
		}
		if got != want || row.IsTransfer != (want != 0) {
			t.Errorf("row %d points to %d, want %d", id, got, want)
		}
	}
}

func TestTransferMatchingService_Confirm_RechecksUnits(t *testing.T) {
	for _, tc := range []struct {
		name, column string
	}{{"edited amount", "amount"}, {"different currency", "asset_id"}} {
		t.Run(tc.name, func(t *testing.T) {
			_, u, from, to, db := newTransferFixture(t)
			a := seedTransferTxn(t, db, u, from, "", "-1")
			b := seedTransferTxn(t, db, u, to, "", "1")
			repo := repository.NewTransactionRepository(db)
			svc := service.NewTransferMatchingService(competingPair{repo, func() {
				var value any = "1.000000000000000001"
				if tc.column == "asset_id" {
					value = testutil.LookupAssetID(t, db, "EUR", "fiat")
				}
				if err := db.Model(b).Update(tc.column, value).Error; err != nil {
					t.Fatal(err)
				}
			}})
			if _, _, err := svc.Confirm(t.Context(), u, a.ID, b.ID); !errors.Is(err, service.ErrTransferAmountMismatch) {
				t.Errorf("stale pair: got %v, want amount mismatch", err)
			}
			for _, id := range []int64{a.ID, b.ID} {
				row, err := repo.GetByID(t.Context(), u, id)
				if err != nil {
					t.Fatal(err)
				}
				if row.IsTransfer || row.TransferPairID != nil {
					t.Errorf("row %d was linked", id)
				}
			}
		})
	}
}
