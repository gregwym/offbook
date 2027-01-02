package household_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func transactionAt(rows []model.Transaction, id int64) *model.Transaction {
	for i := range rows {
		if rows[i].ID == id {
			return &rows[i]
		}
	}
	return nil
}

// A household member reading another member's payment sees the fixed asset
// only when the book lists that asset. An unshared asset id is removed from
// both the payment and its split lines; a shared one stays. The owner's own
// personal list keeps every id.
func TestHouseholdTransactions_FixedAssetOnlyWhenListed(t *testing.T) {
	a, db := newApp(t), testutil.OpenTestDB(t)
	ctx := t.Context()
	owner, partner := seedUser(t, db, "fa-tx-owner"), seedUser(t, db, "fa-tx-partner")
	home := a.family(t, owner, partner)
	fixedCat := householdFixedCategory(t, a)
	usd := testutil.LookupUSDAssetID(t, db)

	partnerChecking := householdAccount(t, a, partner, "Partner Checking", "checking", nil, "10000")
	secretAsset := householdAccount(t, a, partner, "SECRET Jet", "fixed_asset", nil, "40000")
	sharedAsset := householdAccount(t, a, partner, "Shared Car", "fixed_asset", nil, "20000")
	ownerChecking := householdAccount(t, a, owner, "Owner Checking", "checking", nil, "10000")
	ownerSecretAsset := householdAccount(t, a, owner, "Owner Private Bikes", "fixed_asset", nil, "3000")
	a.share(t, partnerChecking, model.VisibilityFullRead)
	a.share(t, sharedAsset, model.VisibilityFullRead)
	a.share(t, ownerChecking, model.VisibilityFullRead)

	day := time.Now().UTC().Truncate(24*time.Hour).AddDate(0, 0, -6)
	direct := func(acct *model.Account, assetID *int64, amount, merchant string, offset int) *model.Transaction {
		t.Helper()
		row := &model.Transaction{
			UserID: acct.UserID, AccountID: acct.ID, AssetID: usd, CategoryID: &fixedCat,
			FixedAssetAccountID: assetID, Kind: model.KindFlow, Source: "manual",
			Amount: decimal.RequireFromString(amount), TransactionDate: day.AddDate(0, 0, offset),
			MerchantName: &merchant, Description: &merchant,
		}
		create(t, db, row)
		t.Cleanup(func() { db.Unscoped().Delete(&model.Transaction{}, row.ID) })
		return row
	}

	secretPay := direct(partnerChecking, &secretAsset.ID, "-100", "Secret Builder", 1)
	sharedPay := direct(partnerChecking, &sharedAsset.ID, "-200", "Shared Dealer", 2)
	ownerPay := direct(ownerChecking, &ownerSecretAsset.ID, "-300", "Owner Hidden Asset", 3)
	splitPay := direct(partnerChecking, nil, "-150", "Split Builder", 4)
	splits := []*model.TransactionSplit{
		{TransactionID: splitPay.ID, UserID: partner, CategoryID: &fixedCat, Amount: decimal.RequireFromString("-60"), FixedAssetAccountID: &secretAsset.ID},
		{TransactionID: splitPay.ID, UserID: partner, CategoryID: &fixedCat, Amount: decimal.RequireFromString("-90"), FixedAssetAccountID: &sharedAsset.ID},
	}
	for _, sp := range splits {
		create(t, db, sp)
	}
	t.Cleanup(func() { db.Unscoped().Where("transaction_id = ?", splitPay.ID).Delete(&model.TransactionSplit{}) })

	readHousehold := func(user int64) (string, txListResponse) {
		t.Helper()
		res := a.send(t, user, http.MethodGet, "/transactions?scope=household&limit=50", "")
		if res.Code != http.StatusOK {
			t.Fatalf("household list: HTTP %d %s", res.Code, res.Body)
		}
		var out txListResponse
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return res.Body.String(), out
	}

	body, household := readHousehold(owner)
	for _, forbidden := range []string{
		"SECRET Jet",
		`"fixed_asset_account_id":` + jsonNum(secretAsset.ID),
	} {
		if strings.Contains(body, forbidden) {
			t.Errorf("owner household response leaks unlisted fixed asset %q: %s", forbidden, body)
		}
	}
	if !strings.Contains(body, `"fixed_asset_account_id":`+jsonNum(sharedAsset.ID)) {
		t.Errorf("owner household response should keep shared fixed asset id %d: %s", sharedAsset.ID, body)
	}

	gotSecret := transactionAt(household.Data, secretPay.ID)
	if gotSecret == nil {
		t.Fatalf("owner household missing partner payment %d", secretPay.ID)
	}
	if gotSecret.FixedAssetAccountID != nil {
		t.Errorf("unshared asset payment fixed_asset_account_id = %d, want nil", *gotSecret.FixedAssetAccountID)
	}
	gotShared := transactionAt(household.Data, sharedPay.ID)
	if gotShared == nil || gotShared.FixedAssetAccountID == nil || *gotShared.FixedAssetAccountID != sharedAsset.ID {
		t.Errorf("shared asset payment fixed_asset_account_id = %+v, want %d", gotShared, sharedAsset.ID)
	}
	gotOwner := transactionAt(household.Data, ownerPay.ID)
	if gotOwner == nil {
		t.Fatalf("owner household missing own payment %d", ownerPay.ID)
	}
	if gotOwner.FixedAssetAccountID == nil || *gotOwner.FixedAssetAccountID != ownerSecretAsset.ID {
		t.Errorf("own payment in household view fixed_asset_account_id = %v, want unchanged %d", gotOwner.FixedAssetAccountID, ownerSecretAsset.ID)
	}
	gotSplit := transactionAt(household.Data, splitPay.ID)
	if gotSplit == nil || len(gotSplit.Splits) != 2 {
		t.Fatalf("split payment = %+v, want 2 split lines", gotSplit)
	}
	for _, sp := range gotSplit.Splits {
		switch sp.Amount.String() {
		case "-60":
			if sp.FixedAssetAccountID != nil {
				t.Errorf("split line to unshared asset kept id %d", *sp.FixedAssetAccountID)
			}
		case "-90":
			if sp.FixedAssetAccountID == nil || *sp.FixedAssetAccountID != sharedAsset.ID {
				t.Errorf("split line to shared asset fixed_asset_account_id = %v, want %d", sp.FixedAssetAccountID, sharedAsset.ID)
			}
		default:
			t.Errorf("unexpected split amount %s", sp.Amount)
		}
	}

	// The partner's personal list keeps every fixed asset link, including the
	// private one.
	personalRes := a.send(t, partner, http.MethodGet, "/transactions?limit=50", "")
	if personalRes.Code != http.StatusOK {
		t.Fatalf("partner personal list: HTTP %d %s", personalRes.Code, personalRes.Body)
	}
	var personal txListResponse
	if err := json.Unmarshal(personalRes.Body.Bytes(), &personal); err != nil {
		t.Fatal(err)
	}
	personalSecret := transactionAt(personal.Data, secretPay.ID)
	if personalSecret == nil || personalSecret.FixedAssetAccountID == nil || *personalSecret.FixedAssetAccountID != secretAsset.ID {
		t.Errorf("partner personal payment lost its asset id: %+v", personalSecret)
	}
	personalSplit := transactionAt(personal.Data, splitPay.ID)
	if personalSplit == nil || len(personalSplit.Splits) != 2 {
		t.Fatalf("partner personal split = %+v", personalSplit)
	}
	foundSecretSplit := false
	for _, sp := range personalSplit.Splits {
		if sp.Amount.String() == "-60" && sp.FixedAssetAccountID != nil && *sp.FixedAssetAccountID == secretAsset.ID {
			foundSecretSplit = true
		}
	}
	if !foundSecretSplit {
		t.Errorf("partner personal split lost its unshared asset id: %+v", personalSplit.Splits)
	}

	// Sharing the asset makes its id visible on the next household read; making
	// it private again removes it again.
	if _, err := a.households.SetShare(ctx, partner, secretAsset.ID, home.ID, model.VisibilityFullRead); err != nil {
		t.Fatal(err)
	}
	_, sharedAgain := readHousehold(owner)
	if got := transactionAt(sharedAgain.Data, secretPay.ID); got == nil || got.FixedAssetAccountID == nil || *got.FixedAssetAccountID != secretAsset.ID {
		t.Errorf("after sharing asset, payment fixed_asset_account_id = %+v, want %d", got, secretAsset.ID)
	}
	if _, err := a.households.SetShare(ctx, partner, secretAsset.ID, home.ID, model.VisibilityPrivate); err != nil {
		t.Fatal(err)
	}
	afterPrivateBody, afterPrivate := readHousehold(owner)
	if got := transactionAt(afterPrivate.Data, secretPay.ID); got == nil || got.FixedAssetAccountID != nil {
		t.Errorf("after unsharing asset, payment fixed_asset_account_id = %+v, want nil", got)
	}
	if strings.Contains(afterPrivateBody, `"fixed_asset_account_id":`+jsonNum(secretAsset.ID)) {
		t.Errorf("after unsharing asset, response leaks its id: %s", afterPrivateBody)
	}

	// The household account ledger follows the same rule: the partner reading
	// the owner's view of their fully visible account loses the unshared asset
	// id, while the partner's own view of their own account keeps it.
	ownerLedgerRes := a.send(t, owner, http.MethodGet, fmt.Sprintf("/household/accounts/%d/transactions?limit=50", partnerChecking.ID), "")
	if ownerLedgerRes.Code != http.StatusOK {
		t.Fatalf("owner reads partner ledger: HTTP %d %s", ownerLedgerRes.Code, ownerLedgerRes.Body)
	}
	if strings.Contains(ownerLedgerRes.Body.String(), `"fixed_asset_account_id":`+jsonNum(secretAsset.ID)) {
		t.Errorf("household account ledger leaks unshared fixed asset id: %s", ownerLedgerRes.Body)
	}
	if !strings.Contains(ownerLedgerRes.Body.String(), `"fixed_asset_account_id":`+jsonNum(sharedAsset.ID)) {
		t.Errorf("household account ledger should keep shared fixed asset id %d: %s", sharedAsset.ID, ownerLedgerRes.Body)
	}
	ownLedgerRes := a.send(t, partner, http.MethodGet, fmt.Sprintf("/household/accounts/%d/transactions?limit=50", partnerChecking.ID), "")
	if ownLedgerRes.Code != http.StatusOK {
		t.Fatalf("partner reads own ledger: HTTP %d %s", ownLedgerRes.Code, ownLedgerRes.Body)
	}
	if !strings.Contains(ownLedgerRes.Body.String(), `"fixed_asset_account_id":`+jsonNum(secretAsset.ID)) {
		t.Errorf("partner's own ledger should keep own asset id %d: %s", secretAsset.ID, ownLedgerRes.Body)
	}
}

func jsonNum(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}
