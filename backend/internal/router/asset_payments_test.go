package router_test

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

// A payment in the Fixed assets category carries its chosen asset through the
// HTTP API. Old pages that leave the field out keep it; null or another
// category clears it. Bad links are the existing 400 errors.
func TestAssetPayments_HTTPTransactionAndSplitLinks(t *testing.T) {
	s := newShelf(t)
	var fixedCat int64
	s.ok(s.db.Raw(`SELECT id FROM categories WHERE slug = 'fixed-assets' AND deleted_at IS NULL`).Scan(&fixedCat).Error)
	create := func(as *model.User, body string, want int) map[string]any {
		s.Helper()
		res := s.do(as, http.MethodPost, "/transactions", body)
		if res.Code != want {
			s.Fatalf("POST /transactions %s: %d %s", body, res.Code, res.Body)
		}
		var out struct {
			Data map[string]any `json:"data"`
		}
		if want < 300 {
			s.ok(json.Unmarshal(res.Body.Bytes(), &out))
		}
		return out.Data
	}
	patch := func(body string, want int) map[string]any {
		s.Helper()
		res := s.do(s.owner, http.MethodPatch, fmt.Sprintf("/transactions/%d", s.id("payment")), body)
		if res.Code != want {
			s.Fatalf("PATCH transaction %s: %d %s", body, res.Code, res.Body)
		}
		var out struct {
			Data map[string]any `json:"data"`
		}
		if want < 300 {
			s.ok(json.Unmarshal(res.Body.Bytes(), &out))
		}
		return out.Data
	}
	home := s.account("homeAsset", "Home", "fixed_asset", false)
	car := s.account("carAsset", "Car", "fixed_asset", false)
	theirs := put(s, "", model.Account{UserID: s.member.ID, Name: "Their home", AccountType: "fixed_asset",
		PrimaryQuoteAssetID: s.id("usd"), IsActive: true})
	day := monthsAgo(0).Format(time.DateOnly)

	created := create(s.owner, fmt.Sprintf(`{"account_id":%d,"amount":"-50000","transaction_date":%q,"category_id":%d,"fixed_asset_account_id":%d}`,
		s.id("checking"), day, fixedCat, home.ID), http.StatusCreated)
	if int64(created["fixed_asset_account_id"].(float64)) != home.ID {
		s.Fatalf("created link = %v, want %d", created["fixed_asset_account_id"], home.ID)
	}
	paymentID := int64(created["id"].(float64))
	s.ids["payment"] = paymentID

	// An old page changing notes only keeps the link.
	kept := patch(`{"notes":"deposit"}`, http.StatusOK)
	if int64(kept["fixed_asset_account_id"].(float64)) != home.ID {
		s.Fatalf("old page cleared link: %v", kept["fixed_asset_account_id"])
	}
	// Moving to another asset changes it; an explicit null clears it.
	moved := patch(fmt.Sprintf(`{"fixed_asset_account_id":%d}`, car.ID), http.StatusOK)
	if int64(moved["fixed_asset_account_id"].(float64)) != car.ID {
		s.Fatalf("moved link = %v", moved["fixed_asset_account_id"])
	}
	cleared := patch(`{"fixed_asset_account_id":null}`, http.StatusOK)
	if cleared["fixed_asset_account_id"] != nil {
		s.Fatalf("explicit null left link: %v", cleared["fixed_asset_account_id"])
	}
	// Moving the category away also clears it.
	back := patch(fmt.Sprintf(`{"fixed_asset_account_id":%d}`, home.ID), http.StatusOK)
	if int64(back["fixed_asset_account_id"].(float64)) != home.ID {
		s.Fatalf("set link = %v", back["fixed_asset_account_id"])
	}
	away := patch(fmt.Sprintf(`{"category_id":%d}`, s.id("food")), http.StatusOK)
	if away["fixed_asset_account_id"] != nil {
		s.Fatalf("category move kept link: %v", away["fixed_asset_account_id"])
	}
	// Bad targets are the existing input errors.
	for _, bad := range []int64{theirs.ID, s.id("checking")} {
		res := s.do(s.owner, http.MethodPatch, fmt.Sprintf("/transactions/%d", paymentID),
			fmt.Sprintf(`{"fixed_asset_account_id":%d}`, bad))
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), `"INVALID_TRANSACTION"`) ||
			!strings.Contains(res.Body.String(), "one of your fixed asset accounts") {
			s.Fatalf("bad update link %d: %d %s", bad, res.Code, res.Body)
		}
		res = s.do(s.owner, http.MethodPost, "/transactions", fmt.Sprintf(
			`{"account_id":%d,"amount":"-1","transaction_date":%q,"category_id":%d,"fixed_asset_account_id":%d}`,
			s.id("checking"), day, fixedCat, bad))
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), `"INVALID_TRANSACTION"`) ||
			!strings.Contains(res.Body.String(), "one of your fixed asset accounts") {
			s.Fatalf("bad create link %d: %d %s", bad, res.Code, res.Body)
		}
		res = s.do(s.owner, http.MethodPost, "/transactions", fmt.Sprintf(
			`{"account_id":%d,"amount":"-1","transaction_date":%q,"category_id":%d,"fixed_asset_account_id":"abc"}`,
			s.id("checking"), day, fixedCat))
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), `"INVALID_TRANSACTION"`) {
			s.Fatalf("malformed link: %d %s", res.Code, res.Body)
		}
	}

	// Splits each carry their own link. The body is the splits PUT.
	splits := func(as *model.User, id int64, body string, want int) {
		s.Helper()
		res := s.do(as, http.MethodPut, fmt.Sprintf("/transactions/%d/splits", id), body)
		if res.Code != want {
			s.Fatalf("PUT splits %s: %d %s", body, res.Code, res.Body)
		}
	}
	splitEntry := create(s.owner, fmt.Sprintf(`{"account_id":%d,"amount":"-50000","transaction_date":%q,"category_id":%d}`,
		s.id("checking"), day, fixedCat), http.StatusCreated)
	splitID := int64(splitEntry["id"].(float64))
	splits(s.owner, splitID, fmt.Sprintf(`{"splits":[
		{"category_id":%d,"amount":"-30000","fixed_asset_account_id":%d},
		{"category_id":%d,"amount":"-15000","fixed_asset_account_id":%d},
		{"category_id":%d,"amount":"-5000","note":"Fees"}]}`,
		fixedCat, home.ID, fixedCat, car.ID, s.id("food")), http.StatusOK)
	var rows []model.TransactionSplit
	s.ok(s.db.Where("transaction_id = ?", splitID).Order("id").Find(&rows).Error)
	if len(rows) != 3 || rows[0].FixedAssetAccountID == nil || *rows[0].FixedAssetAccountID != home.ID ||
		rows[1].FixedAssetAccountID == nil || *rows[1].FixedAssetAccountID != car.ID || rows[2].FixedAssetAccountID != nil {
		s.Fatalf("created split links = %+v", rows)
	}
	// An old page saving the same lines without the field keeps both links.
	splits(s.owner, splitID, fmt.Sprintf(`{"splits":[
		{"category_id":%d,"amount":"-30000","note":"house"},
		{"category_id":%d,"amount":"-15000","note":"car"},
		{"category_id":%d,"amount":"-5000","note":"Fees"}]}`, fixedCat, fixedCat, s.id("food")), http.StatusOK)
	s.ok(s.db.Where("transaction_id = ?", splitID).Order("id").Find(&rows).Error)
	if rows[0].FixedAssetAccountID == nil || *rows[0].FixedAssetAccountID != home.ID ||
		rows[1].FixedAssetAccountID == nil || *rows[1].FixedAssetAccountID != car.ID {
		s.Fatalf("stale split save lost links: %+v", rows)
	}
	// Explicit null clears one line; moving the other line's category clears
	// its link.
	splits(s.owner, splitID, fmt.Sprintf(`{"splits":[
		{"category_id":%d,"amount":"-30000","fixed_asset_account_id":null},
		{"category_id":%d,"amount":"-15000"},
		{"category_id":%d,"amount":"-5000","note":"Fees"}]}`, fixedCat, s.id("food"), s.id("food")), http.StatusOK)
	s.ok(s.db.Where("transaction_id = ?", splitID).Order("id").Find(&rows).Error)
	if rows[0].FixedAssetAccountID != nil || rows[1].FixedAssetAccountID != nil {
		s.Fatalf("split links after clear/move = %+v, want both nil", rows)
	}
	// Bad split links are the existing INVALID_SPLITS error.
	for _, bad := range []int64{theirs.ID, s.id("checking")} {
		res := s.do(s.owner, http.MethodPut, fmt.Sprintf("/transactions/%d/splits", splitID), fmt.Sprintf(`{"splits":[
			{"category_id":%d,"amount":"-30000","fixed_asset_account_id":%d},
			{"category_id":%d,"amount":"-15000"},
			{"category_id":%d,"amount":"-5000","note":"Fees"}]}`,
			fixedCat, bad, s.id("food"), s.id("food")))
		if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), `"INVALID_SPLITS"`) ||
			!strings.Contains(res.Body.String(), "one of your fixed asset accounts") {
			s.Fatalf("bad split link %d: %d %s", bad, res.Code, res.Body)
		}
	}
	// Another user's transaction cannot be changed.
	splits(s.member, splitID, fmt.Sprintf(`{"splits":[
		{"category_id":%d,"amount":"-30000"},{"category_id":%d,"amount":"-20000"}]}`, fixedCat, s.id("food")), http.StatusNotFound)
}

// Report pages issue the same number of SQL statements with 20 assets, 20
// loans and 200 Fixed assets payments as with one of each.
func TestAssetPayments_QueryCountDoesNotGrow(t *testing.T) {
	build := func(many bool) (*shelf, *testutil.SQLRecorder) {
		rec := testutil.NewSQLRecorder()
		s := newShelf(t, rec)
		var fixedCat int64
		s.ok(s.db.Raw(`SELECT id FROM categories WHERE slug = 'fixed-assets' AND deleted_at IS NULL`).Scan(&fixedCat).Error)
		assets, loans, payments := 1, 1, 1
		if many {
			assets, loans, payments = 20, 20, 200
		}
		assetIDs := make([]int64, 0, assets)
		for i := 0; i < assets; i++ {
			name := "Home"
			if i > 0 {
				name = fmt.Sprintf("Asset %d", i)
			}
			asset := put(s, "", model.Account{UserID: s.owner.ID, Name: name, AccountType: "fixed_asset",
				PrimaryQuoteAssetID: s.id("usd"), IsActive: true})
			assetIDs = append(assetIDs, asset.ID)
		}
		for j := 0; j < loans; j++ {
			asset := assetIDs[j%len(assetIDs)]
			loan := put(s, "", model.Account{UserID: s.owner.ID, Name: fmt.Sprintf("Loan %d", j), AccountType: "loan",
				InstitutionSlug: "sample", PrimaryQuoteAssetID: s.id("usd"), IsActive: true, FixedAssetAccountID: &asset})
			principal := decimal.RequireFromString("100")
			total := decimal.RequireFromString("150")
			payment := put(s, "", model.LoanPayment{UserID: s.owner.ID, AccountID: loan.ID, PaymentDate: monthsAgo(0), Total: &total,
				Principal: &principal, Source: "statement"})
			part := model.LoanPartReceipt
			put(s, "", model.Transaction{UserID: s.owner.ID, AccountID: loan.ID, AssetID: s.id("usd"), CategoryID: &fixedCat,
				Kind: model.KindFlow, Source: "manual", Amount: principal, TransactionDate: monthsAgo(0),
				LoanPaymentID: &payment.ID, LoanPaymentPart: &part})
		}
		for i := 0; i < payments; i++ {
			asset := assetIDs[i%len(assetIDs)]
			amount := decimal.RequireFromString("-25")
			put(s, "", model.Transaction{UserID: s.owner.ID, AccountID: s.id("checking"), AssetID: s.id("usd"), CategoryID: &fixedCat,
				Kind: model.KindFlow, Source: "manual", Amount: amount, TransactionDate: monthsAgo(0), FixedAssetAccountID: &asset})
		}
		return s, rec
	}
	base, baseRec := build(false)
	many, manyRec := build(true)
	year, _ := base.ids["year"].(string)
	from := monthsAgo(12).Format(time.DateOnly)
	to := time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)
	paths := []string{
		"/dashboard/summary",
		fmt.Sprintf("/reports/summary?from=%s&to=%s&interval=month", from, to),
		fmt.Sprintf("/reports/transactions?from=%s&to=%s&direction=principal&group_key=fixed_assets", from, to),
		"/dashboard/cash-flow" + year,
		fmt.Sprintf("/dashboard/principal-paid?from=%s&to=%s", from, to),
	}
	for _, path := range paths {
		baseRec.Reset()
		res := base.do(base.owner, http.MethodGet, path, "")
		if res.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, res.Code, res.Body)
		}
		one := baseRec.Count()
		manyRec.Reset()
		res = many.do(many.owner, http.MethodGet, path, "")
		if res.Code != http.StatusOK {
			t.Fatalf("GET %s (many): %d %s", path, res.Code, res.Body)
		}
		got := manyRec.Count()
		if got != one {
			t.Errorf("%s: %d statements with 1 asset/loan/1 payment, %d with 20/20/200", path, one, got)
			for _, q := range manyRec.Statements() {
				if !strings.Contains(q, "SELECT") || strings.Contains(q, "FROM") {
					t.Logf("  %s", strings.Split(strings.TrimSpace(q), "\n")[0])
				}
			}
		}
	}
}

// Saving splits issues the same number of SQL statements with 2 lines and 20
// lines, even when every line names a category and an asset (#1243).
func TestAssetPayments_SplitSaveQueriesDoNotGrowWithLines(t *testing.T) {
	rec := testutil.NewSQLRecorder()
	s := newShelf(t, rec)
	var fixedCat int64
	s.ok(s.db.Raw(`SELECT id FROM categories WHERE slug = 'fixed-assets' AND deleted_at IS NULL`).Scan(&fixedCat).Error)
	home := s.account("splitHome", "Home", "fixed_asset", false)
	car := s.account("splitCar", "Car", "fixed_asset", false)
	day := monthsAgo(0)
	desc := "split query guard"
	newSplit := func() int64 {
		t.Helper()
		row := put(s, "", model.Transaction{UserID: s.owner.ID, AccountID: s.id("checking"), AssetID: s.id("usd"),
			CategoryID: &fixedCat, Kind: model.KindFlow, Source: "manual", Amount: decimal.RequireFromString("-100"),
			TransactionDate: day, Description: &desc})
		return row.ID
	}
	body := func(lines int) string {
		t.Helper()
		amount := decimal.RequireFromString("-100").Div(decimal.NewFromInt(int64(lines)))
		var b strings.Builder
		b.WriteString(`{"splits":[`)
		for i := 0; i < lines; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			asset := home.ID
			if i%2 == 1 {
				asset = car.ID
			}
			fmt.Fprintf(&b, `{"category_id":%d,"amount":%q,"fixed_asset_account_id":%d}`, fixedCat, amount.String(), asset)
		}
		b.WriteString(`]}`)
		return b.String()
	}
	save := func(id int64, lines int) int {
		t.Helper()
		rec.Reset()
		res := s.do(s.owner, http.MethodPut, fmt.Sprintf("/transactions/%d/splits", id), body(lines))
		if res.Code != http.StatusOK {
			t.Fatalf("save %d splits: %d %s", lines, res.Code, res.Body)
		}
		return rec.Count()
	}
	one := save(newSplit(), 2)
	many := save(newSplit(), 20)
	if many != one {
		t.Errorf("split save: %d statements with 2 lines, %d with 20 lines", one, many)
		for _, q := range rec.Statements() {
			t.Logf("  %s", strings.Split(strings.TrimSpace(q), "\n")[0])
		}
	}
}
