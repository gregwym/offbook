package plaid_test

import (
	"crypto/sha256"
	"encoding/json"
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
	count := func(rows, receipts int64) {
		t.Helper()
		for table, want := range map[string]int64{"transactions": rows, "correction_receipts": receipts} {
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
		count(0, 0)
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
	count(1, 1)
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

	// Keep the original approved wire order when selectors gain new fields.
	const prior = `{"operation_id":"prior","digest":"preview","lines":[{"action":"offset","transaction_id":7,"account_id":1,"asset_id":1,"source_id":42,"date":"2026-12-05","updated_at":"2026-12-05T00:00:00Z","original_amount":"-11.250000000000000001","delta":"11.250000000000000001"}]}`
	var order plaid.CorrectionOrder
	if err := json.Unmarshal([]byte(prior), &order); err != nil {
		t.Fatal(err)
	}
	old, err := svc.Record(ctx, owner, order.OperationID, sha256.Sum256([]byte(prior)), 0, insert)
	if err != nil {
		t.Fatal(err)
	}
	if replay, err := svc.ApplyCorrection(ctx, owner, order, 0); err != nil || replay.ID != old.ID {
		t.Fatal("prior order replay", err)
	}
	order.Lines[0].SourceID++
	if _, err := svc.ApplyCorrection(ctx, owner, order, 0); !errors.Is(err, plaid.ErrCorrectionConflict) {
		t.Fatal("changed source", err)
	}
	count(2, 3)
}
