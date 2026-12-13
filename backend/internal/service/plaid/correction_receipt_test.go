package plaid_test

import (
	"crypto/sha256"
	"errors"
	"sync"
	"testing"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

func TestCorrectionReceipts(t *testing.T) {
	db := openPlaidTestDB(t)
	owner, other := seedPlaidTestUser(t, db), seedPlaidTestUser(t, db)
	acct := model.Account{UserID: owner, Name: "Synthetic", AccountType: "checking", Currency: "USD", IsActive: true}
	if err := db.Create(&acct).Error; err != nil {
		t.Fatal(err)
	}
	svc := plaid.NewCorrectionReceipts(db)
	ctx := t.Context()
	digest := sha256.Sum256([]byte("request"))
	amount := decimal.RequireFromString("11.250000000000000001")
	insert := func(tx *gorm.DB) ([]plaid.CorrectionChange, error) {
		row := model.Transaction{UserID: owner, AccountID: acct.ID, AssetID: acct.PrimaryQuoteAssetID, Source: "system", Kind: model.KindAdjustment, Amount: amount}
		if err := tx.Create(&row).Error; err != nil {
			return nil, err
		}
		return []plaid.CorrectionChange{{
			Action: "offset", AccountID: acct.ID, AssetID: row.AssetID,
			TransactionID: row.ID, OriginalID: 7,
			After: &plaid.CorrectionValue{Date: "2026-12-05", Amount: &amount},
		}}, nil
	}
	count := func(want int64) {
		t.Helper()
		for _, table := range []string{"transactions", "correction_receipts"} {
			var n int64
			if err := db.Table(table).Where("user_id=?", owner).Count(&n).Error; err != nil || n != want {
				t.Fatalf("%s count=%d want %d: %v", table, n, want, err)
			}
		}
	}
	for _, bad := range []string{"abort", "bad amount", "bad action"} {
		_, err := svc.Record(ctx, owner, "key", digest, 0, func(tx *gorm.DB) ([]plaid.CorrectionChange, error) {
			changes, err := insert(tx)
			if err != nil {
				return nil, err
			}
			switch bad {
			case "abort":
				return nil, errors.New("rollback")
			case "bad amount":
				v := decimal.RequireFromString("0.0000000000000000001")
				changes[0].After.Amount = &v
			case "bad action":
				changes[0].Action = "private"
			}
			return changes, nil
		})
		if err == nil {
			t.Fatal("accepted", bad)
		}
		count(0)
	}
	var receipts [2]plaid.CorrectionReceipt
	var errs [2]error
	var wg sync.WaitGroup
	for i := range receipts {
		wg.Go(func() { receipts[i], errs[i] = svc.Record(ctx, owner, "key", digest, 0, insert) })
	}
	wg.Wait()
	first := receipts[0]
	if errs[0] != nil || errs[1] != nil || first.ID == 0 || receipts[1].ID != first.ID || !first.Changes[0].After.Amount.Equal(amount) {
		t.Fatal("replay", errs, receipts)
	}
	if first.CreatedAt.IsZero() || !first.CreatedAt.Equal(receipts[1].CreatedAt) {
		t.Fatal("replay timestamp changed")
	}
	count(1)
	never := func(*gorm.DB) ([]plaid.CorrectionChange, error) { t.Fatal("executed again"); return nil, nil }
	if _, err := svc.Record(ctx, owner, "key", sha256.Sum256(nil), 0, never); !errors.Is(err, plaid.ErrCorrectionConflict) {
		t.Fatal("different request", err)
	}
	if _, err := svc.Record(ctx, owner, "key", digest, first.ID, never); !errors.Is(err, plaid.ErrCorrectionConflict) {
		t.Fatal("different target", err)
	}
	if _, err := svc.Record(ctx, other, "undo", digest, first.ID, never); !errors.Is(err, repository.ErrNotFound) {
		t.Fatal("foreign undo", err)
	}
	undo, err := svc.Record(ctx, owner, "undo", digest, first.ID, func(tx *gorm.DB) ([]plaid.CorrectionChange, error) {
		change := first.Changes[0]
		change.Before, change.After = change.After, nil
		return []plaid.CorrectionChange{change}, tx.Where("user_id=?", owner).Delete(&model.Transaction{}, change.TransactionID).Error
	})
	if err != nil || undo.UndoOf == nil || *undo.UndoOf != first.ID {
		t.Fatal("undo", err, undo)
	}
	for _, id := range []int64{first.ID, undo.ID} {
		if _, err := svc.Record(ctx, owner, "again", digest, id, never); !errors.Is(err, plaid.ErrCorrectionConflict) {
			t.Fatal("invalid undo", id, err)
		}
	}
	if replay, err := svc.Record(ctx, owner, "undo", digest, first.ID, never); err != nil || replay.ID != undo.ID {
		t.Fatal("undo replay", err)
	}
	if replay, err := svc.Record(ctx, owner, "key", digest, 0, never); err != nil || replay.UndoneBy == nil || *replay.UndoneBy != undo.ID {
		t.Fatal("replay after undo", err)
	}
}
