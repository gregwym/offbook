package records_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
)

func fixedAssetsCategory(b *book) int64 {
	b.Helper()
	var id int64
	b.ok(b.db.Raw(`SELECT id FROM categories WHERE slug = 'fixed-assets' AND deleted_at IS NULL`).Scan(&id).Error)
	if id == 0 {
		b.Fatal("fixed-assets category missing")
	}
	return id
}

func (b *book) splits(transactionID int64) []model.TransactionSplit {
	b.Helper()
	var rows []model.TransactionSplit
	b.ok(b.db.Where("transaction_id = ?", transactionID).Order("id").Find(&rows).Error)
	return rows
}

// The records path reads and changes the asset link on a payment and on each
// split line. A stale client that leaves the field out keeps the link, null
// clears it, and moving the category away clears it too.
func TestAssetPayments_RecordsTransactionAndSplitLinks(t *testing.T) {
	b := newBook(t)
	other := b.withUser(false)
	fixedCat := fixedAssetsCategory(b)
	checking := b.account("checking", "1000")
	home := b.account("fixed_asset", "500000")
	car := b.account("fixed_asset", "20000")
	theirs := other.account("fixed_asset", "1")

	entry := b.create("transactions", fields{
		"account_id": checking, "amount": "-10000", "transaction_date": "2026-02-03",
		"category_id": fixedCat, "fixed_asset_account_id": home,
	})
	b.has("transactions", entry, fields{"fixed_asset_account_id": home})

	// Moving the link to another asset changes it; leaving the field out keeps it.
	b.change(edit("transactions", "update", entry, fields{"fixed_asset_account_id": car}))
	b.has("transactions", entry, fields{"fixed_asset_account_id": car})
	b.change(edit("transactions", "update", entry, fields{"notes": "deposit"}))
	b.has("transactions", entry, fields{"fixed_asset_account_id": car, "notes": "deposit"})

	// An explicit null clears it; another asset sets it again.
	b.change(edit("transactions", "update", entry, fields{"fixed_asset_account_id": nil}))
	b.has("transactions", entry, fields{"fixed_asset_account_id": nil})
	b.change(edit("transactions", "update", entry, fields{"fixed_asset_account_id": home}))
	b.has("transactions", entry, fields{"fixed_asset_account_id": home})

	// Moving the payment to another category clears the link. Coming back to
	// Fixed assets leaves it unassigned instead of restoring the old asset.
	food := b.category("Food")
	b.change(edit("transactions", "update", entry, fields{"category_id": food}))
	b.has("transactions", entry, fields{"fixed_asset_account_id": nil, "category_id": food})
	b.change(edit("transactions", "update", entry, fields{"category_id": fixedCat}))
	b.has("transactions", entry, fields{"fixed_asset_account_id": nil})

	// Bad links are refused as input errors, not failures.
	b.rejects("one of your fixed asset accounts", edit("transactions", "update", entry, fields{"fixed_asset_account_id": theirs}))
	b.rejects("one of your fixed asset accounts", edit("transactions", "update", entry, fields{"fixed_asset_account_id": checking}))
	b.rejects("one of your fixed asset accounts", edit("transactions", "create", 0, fields{
		"account_id": checking, "amount": "-1", "transaction_date": "2026-02-03",
		"category_id": fixedCat, "fixed_asset_account_id": theirs,
	}))

	// Splits each carry their own link.
	splitEntry := b.create("transactions", fields{
		"account_id": checking, "amount": "-10000", "transaction_date": "2026-02-04",
		"category_id": fixedCat,
		"splits": []fields{
			{"category_id": fixedCat, "amount": "-6000", "fixed_asset_account_id": home},
			{"category_id": fixedCat, "amount": "-4000", "fixed_asset_account_id": car},
		},
	})
	rows := b.splits(splitEntry)
	if len(rows) != 2 || rows[0].FixedAssetAccountID == nil || *rows[0].FixedAssetAccountID != home ||
		rows[1].FixedAssetAccountID == nil || *rows[1].FixedAssetAccountID != car {
		t.Fatalf("created split links = %+v, want %d/%d", rows, home, car)
	}
	row := b.row("transactions", splitEntry)
	if got := fmt.Sprintf("%s", row["splits"]); !strings.Contains(got, `"fixed_asset_account_id"`) {
		t.Errorf("split row json = %s, want fixed_asset_account_id per line", got)
	}
	// An old page saving notes without the field keeps both links.
	b.change(edit("transactions", "update", splitEntry, fields{"splits": []fields{
		{"category_id": fixedCat, "amount": "-6000", "note": "house"},
		{"category_id": fixedCat, "amount": "-4000", "note": "car"},
	}}))
	rows = b.splits(splitEntry)
	if len(rows) != 2 || rows[0].FixedAssetAccountID == nil || *rows[0].FixedAssetAccountID != home ||
		rows[1].FixedAssetAccountID == nil || *rows[1].FixedAssetAccountID != car {
		t.Fatalf("stale split save lost links: %+v", rows)
	}
	// Explicit null clears one line; moving the other line's category away
	// clears its link without needing the field.
	b.change(edit("transactions", "update", splitEntry, fields{"splits": []fields{
		{"category_id": fixedCat, "amount": "-6000", "fixed_asset_account_id": nil},
		{"category_id": food, "amount": "-4000"},
	}}))
	rows = b.splits(splitEntry)
	if rows[0].FixedAssetAccountID != nil || rows[1].FixedAssetAccountID != nil {
		t.Fatalf("split links after clear/move = %+v, want both nil", rows)
	}
	// A bad split link is the existing input error.
	for _, bad := range []int64{theirs, checking} {
		b.rejects("one of your fixed asset accounts", edit("transactions", "update", splitEntry, fields{"splits": []fields{
			{"category_id": fixedCat, "amount": "-6000", "fixed_asset_account_id": bad},
			{"category_id": food, "amount": "-4000"},
		}}))
	}
}

// Deleting a fixed asset clears payment and split links in the same receipt;
// undo brings the asset and the links back together.
func TestAssetPayments_RecordsDeleteAssetAndUndoRestoresPayments(t *testing.T) {
	b := newBook(t)
	fixedCat := fixedAssetsCategory(b)
	checking := b.account("checking", "1000")
	food := b.category("Food")
	car := b.account("fixed_asset", "20000")

	payment := b.create("transactions", fields{
		"account_id": checking, "amount": "-5000", "transaction_date": "2026-02-05",
		"category_id": fixedCat, "fixed_asset_account_id": car,
	})
	splitEntry := b.create("transactions", fields{
		"account_id": checking, "amount": "-3000", "transaction_date": "2026-02-06",
		"category_id": fixedCat,
		"splits": []fields{
			{"category_id": fixedCat, "amount": "-1800", "fixed_asset_account_id": car},
			{"category_id": food, "amount": "-1200"},
		},
	})
	// The loan link is also cleared, as the batch 2 test checks; here we
	// focus on the two payment pointers.
	deleted := b.change(edit("accounts", "delete", car, nil))
	b.has("transactions", payment, fields{"fixed_asset_account_id": nil})
	rows := b.splits(splitEntry)
	if rows[0].FixedAssetAccountID != nil {
		t.Fatalf("split link after asset delete = %v, want nil", rows[0].FixedAssetAccountID)
	}

	b.undo(deleted)
	b.has("transactions", payment, fields{"fixed_asset_account_id": car})
	rows = b.splits(splitEntry)
	if rows[0].FixedAssetAccountID == nil || *rows[0].FixedAssetAccountID != car {
		t.Fatalf("split link after undo = %v, want %d", rows[0].FixedAssetAccountID, car)
	}

	// Changing the asset's type clears the payment pointers too, and undo
	// restores them.
	changed := b.change(edit("accounts", "update", car, fields{"account_type": "checking", "institution_slug": "fixture"}))
	b.has("transactions", payment, fields{"fixed_asset_account_id": nil})
	b.undo(changed)
	b.has("transactions", payment, fields{"fixed_asset_account_id": car})
}
