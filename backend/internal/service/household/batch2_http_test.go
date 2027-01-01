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
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

func readJSON(t *testing.T, a *app, userID int64, path string, out any) string {
	t.Helper()
	res := a.send(t, userID, http.MethodGet, path, "")
	if res.Code != http.StatusOK {
		t.Fatalf("GET %s: HTTP %d %s", path, res.Code, res.Body)
	}
	if out != nil {
		if err := json.Unmarshal(res.Body.Bytes(), out); err != nil {
			t.Fatalf("GET %s: decode: %v: %s", path, err, res.Body)
		}
	}
	return res.Body.String()
}

func TestHouseholdBatch2_AccountSharesTable(t *testing.T) {
	a := newApp(t)
	db := a.db
	owner, partner, outsider := seedUser(t, db, "b2-shares-owner"), seedUser(t, db, "b2-shares-partner"), seedUser(t, db, "b2-shares-outsider")
	a.family(t, owner, partner)

	ownerShared := seedAccount(t, db, owner, "Owner Groceries Card")
	ownerReports := seedAccount(t, db, owner, "Owner Reports Savings")
	ownerPrivate := seedAccount(t, db, owner, "Owner Private Cash")
	partnerShared := seedAccount(t, db, partner, "Partner Dining Card")
	partnerPrivate := seedAccount(t, db, partner, "Partner Private")
	a.share(t, ownerShared, model.VisibilityFullRead)
	a.share(t, ownerReports, model.VisibilityReportsOnly)
	a.share(t, partnerShared, model.VisibilityFullRead)

	type rows struct {
		Data []struct {
			AccountID   int64  `json:"account_id"`
			Name        string `json:"name"`
			AccountType string `json:"account_type"`
			Currency    string `json:"currency"`
			Visibility  string `json:"visibility"`
		} `json:"data"`
		Total int64 `json:"total"`
	}
	read := func(userID int64) (map[int64]string, string) {
		t.Helper()
		var out rows
		body := readJSON(t, a, userID, "/household/account-shares", &out)
		got := map[int64]string{}
		for _, row := range out.Data {
			got[row.AccountID] = row.Visibility
			if row.Name == "" || row.AccountType != "checking" || row.Currency != "USD" {
				t.Errorf("row %+v missing account fields", row)
			}
		}
		if int(out.Total) != len(out.Data) {
			t.Errorf("total %d != rows %d", out.Total, len(out.Data))
		}
		return got, body
	}

	gotOwner, ownerBody := read(owner)
	if len(gotOwner) != 3 || gotOwner[ownerShared.ID] != model.VisibilityFullRead ||
		gotOwner[ownerReports.ID] != model.VisibilityReportsOnly || gotOwner[ownerPrivate.ID] != "private" {
		t.Errorf("owner account shares = %v (body %s)", gotOwner, ownerBody)
	}
	for _, foreign := range []string{partnerShared.Name, partnerPrivate.Name} {
		if strings.Contains(ownerBody, foreign) {
			t.Errorf("owner share table lists another member's account %q: %s", foreign, ownerBody)
		}
	}

	gotPartner, partnerBody := read(partner)
	if len(gotPartner) != 2 || gotPartner[partnerShared.ID] != model.VisibilityFullRead || gotPartner[partnerPrivate.ID] != "private" {
		t.Errorf("partner account shares = %v (body %s)", gotPartner, partnerBody)
	}
	if strings.Contains(partnerBody, ownerPrivate.Name) {
		t.Errorf("partner share table lists another member's account: %s", partnerBody)
	}

	// Changing one row is visible on the next read at once.
	if res := a.send(t, owner, http.MethodPut, fmt.Sprintf("/accounts/%d/shares", ownerPrivate.ID),
		fmt.Sprintf(`{"household_id":%d,"visibility":"reports_only"}`, a.householdID(t, owner))); res.Code != http.StatusOK {
		t.Fatalf("share private: HTTP %d %s", res.Code, res.Body)
	}
	gotOwner, _ = read(owner)
	if gotOwner[ownerPrivate.ID] != model.VisibilityReportsOnly {
		t.Errorf("after sharing, owner row shows %q", gotOwner[ownerPrivate.ID])
	}

	if res := a.send(t, outsider, http.MethodGet, "/household/account-shares", ""); res.Code != http.StatusNotFound {
		t.Errorf("outsider share table: HTTP %d %s, want 404", res.Code, res.Body)
	}
}

func (a *app) householdID(t *testing.T, userID int64) int64 {
	t.Helper()
	home, err := a.households.Get(t.Context(), userID)
	if err != nil {
		t.Fatal(err)
	}
	return home.Household.ID
}

func TestHouseholdBatch2_AccountLedgerReadsAllKindsReadOnly(t *testing.T) {
	a := newApp(t)
	db := a.db
	ctx := t.Context()
	owner, partner, outsider := seedUser(t, db, "b2-ledger-owner"), seedUser(t, db, "b2-ledger-partner"), seedUser(t, db, "b2-ledger-outsider")
	home := a.family(t, owner, partner)
	a.family(t, outsider)
	dining := seedCategory(t, db, "Dining")
	usd := testutil.LookupUSDAssetID(t, db)

	full := seedAccount(t, db, owner, "Owner Full Card")
	reportsOnly := seedAccount(t, db, owner, "Owner Reports Card")
	private := seedAccount(t, db, owner, "Owner Private Card")
	a.share(t, full, model.VisibilityFullRead)
	a.share(t, reportsOnly, model.VisibilityReportsOnly)
	secretJob := &model.IngestionJob{UserID: owner, Source: "pdf", Status: "completed", FileName: new("private-statement.pdf")}
	create(t, db, secretJob)
	note := "private acknowledgment note"
	rule := &model.CategorizationRule{UserID: owner, Pattern: "cafe", MatchType: "contains", CategoryID: &dining.ID, IsActive: true}
	create(t, db, rule)
	day := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	// Eight live rows of different kinds: opening, flows, hidden flow,
	// transfer, loan payment parts and adjustment, plus one deleted row.
	rows := []*model.Transaction{
		{UserID: owner, AccountID: full.ID, AssetID: usd, Kind: model.KindOpeningBalance, Source: "system", Amount: decimal.RequireFromString("1000"), TransactionDate: day,
			MerchantName: new("Opening"), AcknowledgedAt: &day, AcknowledgedNote: &note},
		{UserID: owner, AccountID: full.ID, AssetID: usd, CategoryID: &dining.ID, Kind: model.KindFlow, Source: "manual", Amount: decimal.RequireFromString("-40"), TransactionDate: day.AddDate(0, 0, 1), MerchantName: new("Morning Cafe")},
		{UserID: owner, AccountID: full.ID, AssetID: usd, CategoryID: &dining.ID, Kind: model.KindFlow, Source: "manual", Amount: decimal.RequireFromString("-25"), TransactionDate: day.AddDate(0, 0, 2), MerchantName: new("Hidden Tea"), HiddenAt: new(day)},
		{UserID: owner, AccountID: full.ID, AssetID: usd, Kind: model.KindFlow, Source: "manual", Amount: decimal.RequireFromString("-100"), TransactionDate: day.AddDate(0, 0, 3), MerchantName: new("Card payment")},
		{UserID: owner, AccountID: full.ID, AssetID: usd, Kind: model.KindFlow, Source: "manual", Amount: decimal.RequireFromString("-300"), TransactionDate: day.AddDate(0, 0, 4), MerchantName: new("Loan payment · interest"), LoanPaymentPart: new("interest")},
		{UserID: owner, AccountID: full.ID, AssetID: usd, Kind: model.KindAdjustment, Source: "system", Amount: decimal.RequireFromString("5"), TransactionDate: day.AddDate(0, 0, 5), MerchantName: new("Adjustment")},
		{UserID: owner, AccountID: full.ID, AssetID: usd, Kind: model.KindFlow, Source: "csv", Amount: decimal.RequireFromString("-12"), TransactionDate: day.AddDate(0, 0, 6), MerchantName: new("CSV Lunch"), ImportJobID: &secretJob.ID, CategorizationRuleID: &rule.ID},
		{UserID: owner, AccountID: full.ID, AssetID: usd, Kind: model.KindFlow, Source: "manual", Amount: decimal.RequireFromString("-8"), TransactionDate: day.AddDate(0, 0, 7), MerchantName: new("Latest Snack")},
	}
	for _, row := range rows {
		create(t, db, row)
		t.Cleanup(func() { db.Unscoped().Delete(row) })
	}
	deleted := &model.Transaction{UserID: owner, AccountID: full.ID, AssetID: usd, Kind: model.KindFlow, Source: "manual", Amount: decimal.RequireFromString("-99"), TransactionDate: day.AddDate(0, 0, 8), MerchantName: new("Deleted Row")}
	create(t, db, deleted)
	db.Delete(deleted)
	// Transfer pair marker on the card payment.
	db.Model(&model.Transaction{}).Where("id = ?", rows[3].ID).Update("transfer_pair_id", rows[4].ID)
	seedSharedTxn(t, db, reportsOnly, dining, "Reports-Only Bistro", day, "-111")
	seedSharedTxn(t, db, private, dining, "Private Bistro", day, "-222")

	type page struct {
		Data   []map[string]any `json:"data"`
		Total  int64            `json:"total"`
		Limit  int              `json:"limit"`
		Offset int              `json:"offset"`
	}
	get := func(userID int64, accountID int64, query string) (page, string, int) {
		t.Helper()
		res := a.send(t, userID, http.MethodGet, fmt.Sprintf("/household/accounts/%d/transactions%s", accountID, query), "")
		if res.Code != http.StatusOK {
			return page{}, res.Body.String(), res.Code
		}
		var out page
		if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode ledger: %v: %s", err, res.Body)
		}
		return out, res.Body.String(), res.Code
	}

	for _, reader := range []int64{owner, partner} {
		all, body, code := get(reader, full.ID, "")
		if code != http.StatusOK || all.Total != 8 || len(all.Data) != 8 || all.Limit != 50 || all.Offset != 0 {
			t.Fatalf("reader %d full ledger: HTTP %d %+v body %s", reader, code, all, body)
		}
		merchants := make([]string, 0, len(all.Data))
		for _, row := range all.Data {
			merchants = append(merchants, row["merchant_name"].(string))
		}
		if !strings.HasPrefix(merchants[0], "Latest Snack") || !strings.HasPrefix(merchants[len(merchants)-1], "Opening") {
			t.Errorf("reader %d ledger order = %v, want newest first", reader, merchants)
		}
		for _, want := range []string{"Hidden Tea", "Card payment", "Loan payment · interest", "Adjustment", "CSV Lunch"} {
			if !strings.Contains(strings.Join(merchants, "|"), want) {
				t.Errorf("reader %d ledger misses %q: %v", reader, want, merchants)
			}
		}
		if strings.Contains(strings.Join(merchants, "|"), "Deleted Row") || strings.Contains(strings.Join(merchants, "|"), "Reports-Only Bistro") {
			t.Errorf("reader %d ledger includes a deleted or reports-only row: %v", reader, merchants)
		}
		for _, forbidden := range []string{"import_job_id", "private-statement", "acknowledged_note", "private acknowledgment note", "categorization_rule_id", "reports_only"} {
			if strings.Contains(body, forbidden) {
				t.Errorf("reader %d ledger leaks %q: %s", reader, forbidden, body)
			}
		}
		// Pages walk the same rows without overlap.
		first, _, _ := get(reader, full.ID, "?limit=3&offset=0")
		second, _, _ := get(reader, full.ID, "?limit=3&offset=3")
		third, _, _ := get(reader, full.ID, "?limit=3&offset=6")
		if first.Total != 8 || len(first.Data) != 3 || len(second.Data) != 3 || len(third.Data) != 2 {
			t.Errorf("reader %d pages: %d/%d/%d of %d", reader, len(first.Data), len(second.Data), len(third.Data), first.Total)
		}
		seen := map[float64]bool{}
		for _, p := range []page{first, second, third} {
			for _, row := range p.Data {
				id := row["id"].(float64)
				if seen[id] {
					t.Errorf("reader %d ledger page repeats row %v", reader, id)
				}
				seen[id] = true
			}
		}
		if len(seen) != 8 {
			t.Errorf("reader %d pages cover %d rows, want 8", reader, len(seen))
		}
	}

	// Reports-only, private, hidden, nonexistent and other-household
	// accounts all read as the same not found, and never mention a name.
	_ = home
	missingBody := a.send(t, partner, http.MethodGet, "/household/accounts/987654321/transactions", "").Body.String()
	for _, accountID := range []int64{reportsOnly.ID, private.ID, 987654321} {
		res := a.send(t, partner, http.MethodGet, fmt.Sprintf("/household/accounts/%d/transactions", accountID), "")
		if res.Code != http.StatusNotFound || res.Body.String() != missingBody {
			t.Errorf("account %d ledger: HTTP %d %s, want 404 identical to missing", accountID, res.Code, res.Body)
		}
		if strings.Contains(res.Body.String(), "Bistro") || strings.Contains(res.Body.String(), "Reports") || strings.Contains(res.Body.String(), "Private") {
			t.Errorf("account %d refused ledger leaks a name: %s", accountID, res.Body)
		}
	}
	if res := a.send(t, outsider, http.MethodGet, fmt.Sprintf("/household/accounts/%d/transactions", full.ID), ""); res.Code != http.StatusNotFound {
		t.Errorf("outsider ledger: HTTP %d %s, want 404", res.Code, res.Body)
	}
	if res := a.send(t, partner, http.MethodGet, fmt.Sprintf("/household/accounts/%d/transactions?limit=-1", full.ID), ""); res.Code != http.StatusBadRequest {
		t.Errorf("negative limit: HTTP %d %s, want 400", res.Code, res.Body)
	}

	// The owner opens their own reports-only account in the household too.
	if own, _, code := get(owner, reportsOnly.ID, ""); code != http.StatusOK || own.Total != 1 {
		t.Errorf("own reports-only ledger: HTTP %d %+v, want its one row", code, own)
	}

	// Lowering the level, unsharing, hiding and leaving take effect on the
	// very next read. Raising it again brings the ledger back.
	a.share(t, full, model.VisibilityReportsOnly)
	if _, _, code := get(partner, full.ID, ""); code != http.StatusNotFound {
		t.Errorf("after lowering to reports_only ledger: HTTP %d, want 404", code)
	}
	a.share(t, full, model.VisibilityFullRead)
	if _, _, code := get(partner, full.ID, ""); code != http.StatusOK {
		t.Errorf("after restoring full_read ledger: HTTP %d, want 200", code)
	}
	if err := db.Model(&model.Account{}).Where("id = ?", full.ID).Update("is_active", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, code := get(partner, full.ID, ""); code != http.StatusNotFound {
		t.Errorf("hidden account ledger: HTTP %d, want 404", code)
	}
	if err := db.Model(&model.Account{}).Where("id = ?", full.ID).Update("is_active", true).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.households.RemoveMember(ctx, owner, partner); err != nil {
		t.Fatal(err)
	}
	if _, _, code := get(partner, full.ID, ""); code != http.StatusNotFound {
		t.Errorf("removed member ledger: HTTP %d, want 404", code)
	}
}

func TestHouseholdBatch2_DetailTotalsMatchSummaryWithFXAndRefund(t *testing.T) {
	a := newApp(t)
	db := a.db
	owner, partner := seedUser(t, db, "b2-fx-owner"), seedUser(t, db, "b2-fx-partner")
	a.family(t, owner, partner)
	usd := testutil.LookupUSDAssetID(t, db)
	jpy := testutil.LookupAssetID(t, db, "JPY", "fiat")
	dining := seedCategory(t, db, "Dining")
	from := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(1, 0, 0)
	day := from.AddDate(0, 0, 9)
	insertPrice(t, db, jpy, usd, "0.07", day.Add(-time.Hour))

	usdFull := seedAccount(t, db, owner, "Owner Full Dollars")
	yenReports := seedAccount(t, db, owner, "Owner Reports Yen")
	if err := db.Model(yenReports).Update("primary_quote_asset_id", jpy).Error; err != nil {
		t.Fatal(err)
	}
	a.share(t, usdFull, model.VisibilityFullRead)
	a.share(t, yenReports, model.VisibilityReportsOnly)
	seedSharedTxn(t, db, usdFull, dining, "Dining Place", day, "-600")
	seedSharedTxn(t, db, usdFull, dining, "Dining Place", day.AddDate(0, 0, 1), "50")
	yenTxn := seedSharedTxn(t, db, yenReports, dining, "Quiet Yen Bistro", day, "-1000")
	if err := db.Model(&model.Transaction{}).Where("id = ?", yenTxn.ID).Update("asset_id", jpy).Error; err != nil {
		t.Fatal(err)
	}

	rangeQ := fmt.Sprintf("from=%s&to=%s", from.Format(time.DateOnly), to.Format(time.DateOnly))
	var summaryResp struct {
		Data service.ReportSummary `json:"data"`
	}
	readJSON(t, a, partner, "/reports/summary?scope=household&interval=month&"+rangeQ, &summaryResp)
	summary := summaryResp.Data
	wantDecimal(t, "summary dining spending", summary.Spending, "620")
	diningGroup := householdGroups(&summary)[fmt.Sprintf("category:%d", dining.ID)]
	wantDecimal(t, "summary dining group", diningGroup.Spending, "620")

	var detail service.ReportDetails
	readJSON(t, a, partner, "/reports/transactions?scope=household&direction=spending&group_key=category:"+fmt.Sprint(dining.ID)+"&"+rangeQ, &detail)
	if detail.Total != 2 || len(detail.Data) != 2 {
		t.Fatalf("dining detail rows = %+v, want the two full-read rows", detail)
	}
	if detail.AmountTotal != summary.Spending {
		t.Errorf("dining detail amount_total = %s, want summary spending %s", detail.AmountTotal, summary.Spending)
	}
	if detail.ReportsOnlyAmount == nil || *detail.ReportsOnlyAmount != "70" {
		t.Errorf("dining detail reports_only_amount = %v, want 70", detail.ReportsOnlyAmount)
	}
	amounts := map[float64]bool{}
	for _, row := range detail.Data {
		if row.AccountID == yenReports.ID || row.Merchant == "Quiet Yen Bistro" {
			t.Errorf("dining detail names the reports-only account: %+v", row)
		}
		if row.Merchant == "Dining Place" {
			var v float64
			if _, err := fmt.Sscan(row.Amount, &v); err == nil {
				amounts[v] = true
			}
		}
		if row.Refund {
			wantDecimal(t, "refund row amount", row.Amount, "-50")
		}
	}
	if len(amounts) != 2 || !amounts[600] || !amounts[-50] {
		t.Errorf("dining detail amounts = %v, want 600 and -50 refund", amounts)
	}

	// A merchant drill-in matches the merchant's row of Insights.
	var merchantResp struct {
		Data []service.MerchantSpendItem `json:"data"`
	}
	readJSON(t, a, partner, "/dashboard/top-merchants?scope=household&limit=10&"+rangeQ, &merchantResp)
	merchants := merchantResp.Data
	var diningMerchant, quietMerchant string
	for _, m := range merchants {
		if m.Merchant == "Dining Place" {
			diningMerchant = m.Amount
		}
		if m.Merchant == "Quiet Yen Bistro" {
			quietMerchant = m.Amount
		}
	}
	wantDecimal(t, "top merchants dining", diningMerchant, "550")
	wantDecimal(t, "top merchants reports-only", quietMerchant, "70")
	var merchantDetail service.ReportDetails
	readJSON(t, a, partner, "/reports/transactions?scope=household&direction=spending&group_by=merchant&group_key=merchant:Dining+Place&"+rangeQ, &merchantDetail)
	if merchantDetail.AmountTotal != diningMerchant || merchantDetail.ReportsOnlyAmount != nil {
		t.Errorf("merchant detail = %+v, want amount_total %s and no reports-only total", merchantDetail, diningMerchant)
	}

	// The whole-range detail equals the summary total too.
	var whole service.ReportDetails
	readJSON(t, a, partner, "/reports/transactions?scope=household&direction=spending&"+rangeQ, &whole)
	if whole.AmountTotal != summary.Spending {
		t.Errorf("whole detail amount_total = %s, want %s", whole.AmountTotal, summary.Spending)
	}
}
