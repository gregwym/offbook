package records_test

import (
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// A fixed asset can be created through the records path without an
// institution, a loan can point at it, an older settings save keeps the link,
// and deleting the asset hands its loans back to "not added here" in the same
// receipt, which undo restores together.
func TestFixedAsset_RecordsCreateLinkDeleteAndUndo(t *testing.T) {
	b := newBook(t)
	usd := testutil.LookupUSDAssetID(t, b.db)

	home := b.change(edit("accounts", "create", 0, fields{
		"name": "Home", "account_type": "fixed_asset", "opening_balance": "500000",
	})).IDs[0]
	b.has("accounts", home, fields{"account_type": "fixed_asset", "institution_slug": ""})

	loan := b.change(edit("accounts", "create", 0, fields{
		"name": "Mortgage", "institution_slug": "manual", "account_type": "loan", "opening_balance": "-300000",
		"fixed_asset_account_id": home, "unsecured": false,
	})).IDs[0]
	var stored model.Account
	b.ok(b.db.First(&stored, loan).Error)
	if stored.FixedAssetAccountID == nil || *stored.FixedAssetAccountID != home || stored.Unsecured {
		t.Fatalf("created loan link=%v unsecured=%v, want %d/false", stored.FixedAssetAccountID, stored.Unsecured, home)
	}

	// An older page knows only unsecured and sends it without the link field.
	// The existing link stays, and a stale true does not clear it.
	b.change(edit("accounts", "update", loan, fields{"unsecured": true}))
	b.ok(b.db.First(&stored, loan).Error)
	if stored.FixedAssetAccountID == nil || *stored.FixedAssetAccountID != home || stored.Unsecured {
		t.Fatalf("old page save cleared link: link=%v unsecured=%v", stored.FixedAssetAccountID, stored.Unsecured)
	}

	// Moving the link to another asset changes it; an old page save after that
	// still leaves the new link alone.
	car := b.account("fixed_asset", "20000")
	b.change(edit("accounts", "update", loan, fields{"fixed_asset_account_id": car}))
	b.ok(b.db.First(&stored, loan).Error)
	if stored.FixedAssetAccountID == nil || *stored.FixedAssetAccountID != car {
		t.Fatalf("relinked loan = %v, want %d", stored.FixedAssetAccountID, car)
	}

	// Delete the car: the loan returns to no link while staying secured.
	deleted := b.change(edit("accounts", "delete", car, nil))
	b.ok(b.db.First(&stored, loan).Error)
	if stored.FixedAssetAccountID != nil || stored.Unsecured {
		t.Fatalf("loan after asset delete link=%v unsecured=%v, want nil/false", stored.FixedAssetAccountID, stored.Unsecured)
	}
	var asset model.Account
	if err := b.db.Unscoped().First(&asset, car).Error; err != nil || !asset.DeletedAt.Valid {
		t.Fatalf("deleted asset = %+v, %v", asset, err)
	}
	seenLoan, seenAsset := false, false
	for _, c := range deleted.Changes {
		if c.Table == "accounts" && c.ID == loan {
			seenLoan = true
		}
		if c.Table == "accounts" && c.ID == car {
			seenAsset = true
		}
	}
	if !seenLoan || !seenAsset {
		t.Fatalf("delete receipt changes = %+v, want both asset and loan rows", deleted.Changes)
	}

	// Undo restores both the asset and the loan's link from that one receipt.
	b.undo(deleted)
	b.ok(b.db.First(&stored, loan).Error)
	if stored.FixedAssetAccountID == nil || *stored.FixedAssetAccountID != car || stored.Unsecured {
		t.Fatalf("loan after undo link=%v unsecured=%v, want %d/false", stored.FixedAssetAccountID, stored.Unsecured, car)
	}
	var restored model.Account
	if err := b.db.Unscoped().First(&restored, car).Error; err != nil || restored.DeletedAt.Valid {
		t.Fatalf("asset after undo = %+v, %v", restored, err)
	}

	// Explicit null clears the link; linking clears unsecured.
	b.change(edit("accounts", "update", loan, fields{"fixed_asset_account_id": nil, "unsecured": true}))
	b.ok(b.db.First(&stored, loan).Error)
	if stored.FixedAssetAccountID != nil || !stored.Unsecured {
		t.Fatalf("cleared loan link=%v unsecured=%v, want nil/true", stored.FixedAssetAccountID, stored.Unsecured)
	}
	b.change(edit("accounts", "update", loan, fields{"fixed_asset_account_id": home}))
	b.ok(b.db.First(&stored, loan).Error)
	if stored.FixedAssetAccountID == nil || *stored.FixedAssetAccountID != home || stored.Unsecured {
		t.Fatalf("re-linked loan link=%v unsecured=%v, want %d/false", stored.FixedAssetAccountID, stored.Unsecured, home)
	}

	// Changing the asset's type clears the loan pointer in the same receipt,
	// and undo restores both rows.
	retyped := b.change(edit("accounts", "update", home, fields{"account_type": "checking", "institution_slug": "fixture"}))
	b.ok(b.db.First(&stored, loan).Error)
	if stored.FixedAssetAccountID != nil || stored.Unsecured {
		t.Fatalf("loan after asset type change link=%v unsecured=%v, want nil/false", stored.FixedAssetAccountID, stored.Unsecured)
	}
	b.undo(retyped)
	b.ok(b.db.First(&stored, loan).Error)
	if stored.FixedAssetAccountID == nil || *stored.FixedAssetAccountID != home || stored.Unsecured {
		t.Fatalf("loan after undo type change link=%v unsecured=%v, want %d/false", stored.FixedAssetAccountID, stored.Unsecured, home)
	}
	b.has("accounts", home, fields{"account_type": "fixed_asset"})

	_ = usd
}

// The records path returns input errors for the same bad links the web app
// refuses: another owner's asset, a non-asset target and a non-loan source.
func TestFixedAsset_RecordsRejectInvalidLinks(t *testing.T) {
	b := newBook(t)
	other := b.withUser(false)
	home := b.account("fixed_asset", "500000")
	checking := b.account("checking", "1000")
	loan := b.account("loan", "-1000")
	theirs := other.account("fixed_asset", "1")

	b.rejects("one of your fixed asset accounts", edit("accounts", "update", loan, fields{"fixed_asset_account_id": theirs}))
	b.rejects("one of your fixed asset accounts", edit("accounts", "update", loan, fields{"fixed_asset_account_id": checking}))
	b.rejects("only a loan can point", edit("accounts", "update", checking, fields{"fixed_asset_account_id": home}))
	b.rejects("only a loan can point", edit("accounts", "update", home, fields{"fixed_asset_account_id": home}))
	b.rejects("only a loan can point", edit("accounts", "create", 0, fields{
		"name": "Bad asset", "account_type": "fixed_asset", "fixed_asset_account_id": home,
	}))
	b.rejects("cannot point to a fixed asset", edit("accounts", "update", loan, fields{"fixed_asset_account_id": home, "unsecured": true}))
}
