package service_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
)

func TestTransactionService_ReconciliationCategory(t *testing.T) {
	svc, userID, accountID, _, db := newTxSvc(t)
	ctx := t.Context()
	categories := repository.NewCategoryRepository(db)
	transactions := repository.NewTransactionRepository(db)

	// Simulate a private category the user created before the shared seed.
	personal := &model.Category{UserID: &userID, Name: "Legacy reconciliation", Slug: fmt.Sprintf("legacy-reconciliation-%d", time.Now().UnixNano())}
	if err := categories.Create(ctx, personal); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(personal) })
	systemID, err := categories.ReconciliationID(ctx)
	if err != nil || systemID == personal.ID {
		t.Fatalf("find built-in category distinct from %d: got %d, %v", personal.ID, systemID, err)
	}

	create := func(kind, source string, categoryID *int64, legacy bool) *model.Transaction {
		t.Helper()
		row := &model.Transaction{
			UserID: userID, AccountID: accountID, Kind: kind, Source: source,
			Amount: decimal.NewFromInt(7), TransactionDate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			CategoryID: categoryID,
		}
		var err error
		if legacy {
			err = db.WithContext(ctx).Create(row).Error
		} else {
			err = transactions.Create(ctx, row)
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Unscoped().Delete(row) })
		return row
	}
	legacy := create(model.KindOpeningBalance, "system", nil, true)
	adjustment := create(model.KindAdjustment, "system", nil, false)
	manual := create(model.KindAdjustment, "system", &personal.ID, true)
	flow := create(model.KindFlow, "manual", nil, false)
	stored, err := transactions.GetByID(ctx, userID, adjustment.ID)
	if err != nil || stored.CategoryID == nil || *stored.CategoryID != systemID {
		t.Fatalf("new adjustment should store the built-in category, got %+v, %v", stored, err)
	}

	assertFilter := func(filter repository.TransactionFilter, total int64, expected ...int64) {
		t.Helper()
		rows, n, err := svc.List(ctx, userID, filter)
		if err != nil || n != total || len(rows) != len(expected) {
			t.Fatalf("filter %+v: got %d of %d rows, %v, want %v (%d total)", filter, len(rows), n, err, expected, total)
		}
		for i, id := range expected {
			if rows[i].ID != id {
				t.Fatalf("filter %+v: row %d = %d, want %d", filter, i, rows[i].ID, id)
			}
			if filter.CategoryID != nil && (rows[i].CategoryID == nil || *rows[i].CategoryID != *filter.CategoryID) {
				t.Fatalf("transaction %d category does not match its filter", id)
			}
		}
	}
	assertFilter(repository.TransactionFilter{CategoryID: &systemID, Limit: 1}, 2, adjustment.ID)
	assertFilter(repository.TransactionFilter{CategoryID: &systemID, Offset: 1}, 2, legacy.ID)
	assertFilter(repository.TransactionFilter{CategoryID: &personal.ID}, 1, manual.ID)
	assertFilter(repository.TransactionFilter{UncategorizedOnly: true}, 1, flow.ID)
	assertFilter(repository.TransactionFilter{CategoryID: &systemID, Spending: true}, 0)

	note := "keep the entry's original category state"
	updated, err := svc.Update(ctx, userID, legacy.ID, service.UpdateTransactionInput{Notes: &note})
	if err != nil || updated.CategoryID == nil || *updated.CategoryID != systemID {
		t.Fatalf("editing a legacy note should return the default category, got %+v, %v", updated, err)
	}
	stored, err = transactions.GetByID(ctx, userID, legacy.ID)
	if err != nil || stored.CategoryID != nil {
		t.Fatalf("editing a legacy note should leave its stored category empty, got %+v, %v", stored, err)
	}
}
