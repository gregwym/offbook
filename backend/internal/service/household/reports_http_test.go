package household_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
)

func decimalString(id int64) string { return strconv.FormatInt(id, 10) }

// TestReportsHTTP_HouseholdSummaryOptionsAndNoDetail drives the Reports routes
// through the HTTP handler for a household scope. The shared summary and
// options carry category aggregates only, forged account/merchant/tag or
// detail requests leak nothing, and lowering or ending a share removes the
// data from the next response at once.
func TestReportsHTTP_HouseholdSummaryOptionsAndNoDetail(t *testing.T) {
	a := newApp(t)
	db := a.db
	ctx := t.Context()
	owner, partner, stranger := seedUser(t, db, "http-owner"), seedUser(t, db, "http-partner"), seedUser(t, db, "http-stranger")
	home := a.family(t, owner, partner)
	a.family(t, stranger)
	food := seedCategory(t, db, "Shared food")
	travel := seedCategory(t, db, "Shared travel")
	salary := seedCategory(t, db, "Shared salary")
	savings := seedCategory(t, db, "Shared savings")
	var incomeID int64
	if err := db.Raw(`SELECT id FROM categories WHERE slug = 'income' AND deleted_at IS NULL`).Scan(&incomeID).Error; err != nil || incomeID == 0 {
		t.Fatalf("income category: id %d err %v", incomeID, err)
	}
	if err := db.Model(&model.Category{}).Where("id = ?", salary.ID).Update("parent_id", incomeID).Error; err != nil {
		t.Fatal(err)
	}
	secret := seedCategory(t, db, "SECRET category")
	checking := seedAccount(t, db, owner, "Joint checking")
	partnerCard := seedAccount(t, db, partner, "Partner card")
	reportsOnly := seedAccount(t, db, partner, "Reports-only savings")
	private := seedAccount(t, db, partner, "SECRET private")
	a.share(t, checking, model.VisibilityFullRead)
	a.share(t, partnerCard, model.VisibilityFullRead)
	a.share(t, reportsOnly, model.VisibilityReportsOnly)
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, time.UTC) }
	seedSharedTxn(t, db, checking, salary, "Tide Design", day(1), "3200")
	seedSharedTxn(t, db, checking, food, "Town Market", day(15), "-465")
	seedSharedTxn(t, db, partnerCard, salary, "Partner Studio", day(2), "8300")
	seedSharedTxn(t, db, partnerCard, travel, "Partner travel", day(12), "-3080")
	seedSharedTxn(t, db, reportsOnly, savings, "Savings shop", day(10), "-111")
	seedSharedTxn(t, db, private, secret, "SECRET private shop", day(10), "-222")
	hiddenEarly := seedSharedTxn(t, db, checking, food, "Hidden early", day(1), "-333")
	if err := db.Model(&model.Transaction{}).Where("id = ?", hiddenEarly.ID).Update("hidden_at", time.Now().UTC()).Error; err != nil {
		t.Fatal(err)
	}

	const rangeQ = "from=2026-12-01&to=2027-01-01&interval=month"
	t.Run("shared summary covers every shared account", func(t *testing.T) {
		for _, reader := range []int64{owner, partner} {
			var sum service.ReportSummary
			body := a.get(t, reader, "/reports/summary?"+rangeQ+"&scope=household", &sum)
			wantDecimal(t, "shared income", sum.Income, "11500")
			wantDecimal(t, "shared spending", sum.Spending, "3656")
			wantDecimal(t, "shared net", sum.Net, "7844")
			if sum.Count != 5 || len(sum.Missing) != 0 || len(sum.Groups) != 4 || sum.Trend[0].From != "2026-12-01" {
				t.Errorf("reader %d shared summary = %+v", reader, sum)
			}
			for _, forbidden := range []string{"SECRET", `"missing"`, `"222"`} {
				if strings.Contains(body, forbidden) {
					t.Errorf("reader %d shared summary leaks %q: %s", reader, forbidden, body)
				}
			}
		}
	})

	t.Run("shared options offer every shared account", func(t *testing.T) {
		var options service.ReportOptions
		body := a.get(t, partner, "/reports/options?scope=household", &options)
		if len(options.Categories) != 4 || options.Currency != "USD" {
			t.Errorf("shared options = %+v, want four shared categories", options)
		}
		if options.HistoryFrom == nil || *options.HistoryFrom != "2026-12-01" || options.FlowsFrom == nil || *options.FlowsFrom != "2026-12-01" {
			t.Errorf("shared options coverage = %v / %v, want 2026-12-01", options.HistoryFrom, options.FlowsFrom)
		}
		keys := map[string]bool{}
		for _, c := range options.Categories {
			keys[c.Key] = true
			if c.Name == "SECRET category" {
				t.Errorf("shared options name a private category")
			}
		}
		if !keys["category:"+decimalString(food.ID)] || !keys["category:"+decimalString(travel.ID)] || !keys["category:"+decimalString(salary.ID)] || !keys["category:"+decimalString(savings.ID)] {
			t.Errorf("shared option keys = %v", keys)
		}
		if len(options.Accounts) != 3 || len(options.Merchants) != 5 || !slices.Contains(options.Merchants, "Savings shop") {
			t.Errorf("shared options = %+v, want three accounts and five merchants", options)
		}
		for _, forbidden := range []string{"SECRET", "reports_only"} {
			if strings.Contains(body, forbidden) {
				t.Errorf("shared options leak %q: %s", forbidden, body)
			}
		}
	})

	t.Run("shared grouping and filters reach shared accounts only", func(t *testing.T) {
		for _, tc := range []struct {
			query  string
			groups int
		}{
			{"&group_by=merchant", 5},
			{"&group_by=account", 3},
			{"&group_by=merchant&account_id=" + decimalString(reportsOnly.ID), 1},
			{"&merchant=Savings+shop", 1},
			{"&account_id=" + decimalString(private.ID), 0},
			{"&merchant=SECRET+private+shop", 0},
			{"&tag=home", 0},
		} {
			var sum service.ReportSummary
			body := a.get(t, owner, "/reports/summary?"+rangeQ+"&scope=household"+tc.query, &sum)
			if len(sum.Groups) != tc.groups || strings.Contains(body, "SECRET") {
				t.Errorf("%s: groups = %+v, want %d and nothing private", tc.query, sum.Groups, tc.groups)
			}
		}
	})

	t.Run("shared detail lists readable rows and totals the rest", func(t *testing.T) {
		const spending = "/reports/transactions?from=2026-12-01&to=2027-01-01&direction=spending&scope=household"
		read := func(reader int64, query string) service.ReportDetails {
			t.Helper()
			res := a.send(t, reader, http.MethodGet, spending+query, "")
			var out service.ReportDetails
			if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &out) != nil {
				t.Fatalf("GET %s: HTTP %d %s", query, res.Code, res.Body)
			}
			if strings.Contains(res.Body.String(), "SECRET") {
				t.Errorf("reader %d, %s leaks a private row: %s", reader, query, res.Body)
			}
			return out
		}
		// The account is the partner's and in reports only: the partner reads its
		// rows like any other, the owner gets their amount without a row.
		for _, tc := range []struct {
			query, total   string
			owner, partner int64
			unlisted       string
		}{
			{"", "3656", 2, 3, "111"},
			{"&group_key=category:" + decimalString(savings.ID), "111", 0, 1, "111"},
			{"&group_by=merchant&group_key=merchant:Savings+shop", "111", 0, 1, "111"},
			{"&group_by=account&group_key=account:" + decimalString(reportsOnly.ID), "111", 0, 1, "111"},
			{"&account_id=" + decimalString(reportsOnly.ID), "111", 0, 1, "111"},
			{"&group_by=merchant", "3656", 2, 3, "111"},
			{"&group_by=merchant&group_key=merchant:Partner+travel", "3080", 1, 1, ""},
			{"&account_id=" + decimalString(private.ID), "0", 0, 0, ""},
		} {
			theirs := read(owner, tc.query)
			if theirs.Total != tc.owner || len(theirs.Data) != int(tc.owner) || theirs.AmountTotal != tc.total ||
				(theirs.ReportsOnlyAmount == nil) != (tc.unlisted == "") || theirs.ReportsOnlyAmount != nil && *theirs.ReportsOnlyAmount != tc.unlisted {
				t.Errorf("owner, %q = %+v, want %d rows of %s with %q unlisted", tc.query, theirs, tc.owner, tc.total, tc.unlisted)
			}
			own := read(partner, tc.query)
			if own.Total != tc.partner || len(own.Data) != int(tc.partner) || own.AmountTotal != tc.total || own.ReportsOnlyAmount != nil {
				t.Errorf("partner, %q = %+v, want %d rows of %s and nothing unlisted", tc.query, own, tc.partner, tc.total)
			}
		}
		// The unlisted amount stays on every page.
		page := read(owner, "&limit=1&offset=0")
		if page.Total != 2 || len(page.Data) != 1 || page.AmountTotal != "3656" || page.ReportsOnlyAmount == nil || *page.ReportsOnlyAmount != "111" {
			t.Errorf("paged shared detail = %+v", page)
		}
		if res := a.send(t, owner, http.MethodGet, spending+"&group_key=category:01", ""); res.Code != http.StatusBadRequest {
			t.Errorf("malformed group key: HTTP %d %s, want 400", res.Code, res.Body)
		}
	})

	t.Run("personal detail works with forged unknown selection empty", func(t *testing.T) {
		readDetail := func(path string) service.ReportDetails {
			t.Helper()
			res := a.send(t, owner, http.MethodGet, path, "")
			if res.Code != http.StatusOK {
				t.Fatalf("GET %s: HTTP %d %s", path, res.Code, res.Body)
			}
			var out service.ReportDetails
			if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
				t.Fatalf("GET %s: decode: %v: %s", path, err, res.Body)
			}
			return out
		}
		details := readDetail("/reports/transactions?from=2026-12-01&to=2027-01-01&direction=spending")
		if details.Total != 1 || len(details.Data) != 1 || details.Data[0].Merchant != "Town Market" || details.Data[0].Amount != "465" || details.AmountTotal != "465" {
			t.Errorf("owner personal spending detail = %+v", details)
		}
		empty := readDetail("/reports/transactions?from=2026-12-01&to=2027-01-01&direction=spending&account_id=" + decimalString(private.ID))
		if empty.Total != 0 || len(empty.Data) != 0 || empty.AmountTotal != "0" {
			t.Errorf("private account id in personal detail = %+v, want empty", empty)
		}
		page := readDetail("/reports/transactions?from=2026-12-01&to=2027-01-01&direction=net&group_by=category&group_key=category:" + decimalString(salary.ID) + "&limit=1&offset=0")
		if page.Total != 1 || page.Limit != 1 || page.Offset != 0 || len(page.Data) != 1 || page.Data[0].Amount != "3200" || page.Data[0].Categories[0] != "Shared salary" {
			t.Errorf("owner personal salary net detail = %+v", page)
		}
		// The partner's personal summary covers all of the partner's own
		// accounts and never the owner's shared account.
		var own service.ReportSummary
		a.get(t, partner, "/reports/summary?"+rangeQ, &own)
		wantDecimal(t, "partner personal spending", own.Spending, "3413") // 3080 + 111 + 222
		wantDecimal(t, "partner personal income", own.Income, "8300")
	})

	t.Run("long range day coarsens to week keeping full dates and totals", func(t *testing.T) {
		for _, scope := range []string{"", "&scope=household"} {
			var fallback service.ReportSummary
			body := a.get(t, owner, "/reports/summary?from=2015-01-01&to=2027-01-01&interval=day"+scope, &fallback)
			if fallback.From != "2015-01-01" || fallback.To != "2027-01-01" || fallback.Every != service.EveryWeek {
				t.Fatalf("scope %q long range header = %s..%s every %s, want full range every week", scope, fallback.From, fallback.To, fallback.Every)
			}
			if len(fallback.Trend) == 0 || len(fallback.Trend) > 4000 {
				t.Fatalf("scope %q long trend has %d buckets", scope, len(fallback.Trend))
			}
			if fallback.Trend[0].From != "2015-01-01" || fallback.Trend[len(fallback.Trend)-1].To != "2027-01-01" {
				t.Errorf("scope %q long trend covers %s..%s, want full 2015-01-01..2027-01-01", scope, fallback.Trend[0].From, fallback.Trend[len(fallback.Trend)-1].To)
			}
			if scope == "&scope=household" {
				wantDecimal(t, "shared long income", fallback.Income, "11500")
				wantDecimal(t, "shared long spending", fallback.Spending, "3656")
				wantDecimal(t, "shared long net", fallback.Net, "7844")
				if fallback.Count != 5 || len(fallback.Missing) != 0 || len(fallback.Groups) != 4 {
					t.Errorf("shared long summary = %+v", fallback)
				}
				for _, forbidden := range []string{"SECRET"} {
					if strings.Contains(body, forbidden) {
						t.Errorf("shared long summary leaks %q: %s", forbidden, body)
					}
				}
			} else {
				wantDecimal(t, "personal long income", fallback.Income, "3200")
				wantDecimal(t, "personal long spending", fallback.Spending, "465")
				wantDecimal(t, "personal long net", fallback.Net, "2735")
			}
			var direct service.ReportSummary
			a.get(t, owner, "/reports/summary?from=2015-01-01&to=2027-01-01&interval=week"+scope, &direct)
			if fallback.Every != direct.Every || fallback.From != direct.From || fallback.To != direct.To ||
				fallback.Income != direct.Income || fallback.Spending != direct.Spending || len(fallback.Trend) != len(direct.Trend) {
				t.Errorf("scope %q fallback = %+v, direct weekly = %+v", scope, fallback, direct)
			}
			for i := range fallback.Trend {
				if !reflect.DeepEqual(fallback.Trend[i], direct.Trend[i]) {
					t.Errorf("scope %q bucket %d fallback %+v differs from direct weekly %+v", scope, i, fallback.Trend[i], direct.Trend[i])
					break
				}
			}
		}
		// A household category filter stays applied with the coarser interval
		// and the full chosen range.
		var filtered service.ReportSummary
		a.get(t, owner, "/reports/summary?from=2015-01-01&to=2027-01-01&interval=day&scope=household&category_id="+decimalString(food.ID), &filtered)
		if filtered.From != "2015-01-01" || filtered.To != "2027-01-01" || filtered.Every != service.EveryWeek || len(filtered.Groups) != 1 {
			t.Errorf("filtered shared long range = %s..%s every %s groups %+v", filtered.From, filtered.To, filtered.Every, filtered.Groups)
		}
		wantDecimal(t, "filtered shared long income", filtered.Income, "0")
		wantDecimal(t, "filtered shared long spending", filtered.Spending, "465")
	})

	t.Run("lowering a share to reports only keeps totals and merchants", func(t *testing.T) {
		if _, err := a.households.SetShare(ctx, partner, partnerCard.ID, home.ID, model.VisibilityReportsOnly); err != nil {
			t.Fatal(err)
		}
		var sum service.ReportSummary
		a.get(t, owner, "/reports/summary?"+rangeQ+"&scope=household", &sum)
		wantDecimal(t, "reports-only income", sum.Income, "11500")
		wantDecimal(t, "reports-only spending", sum.Spending, "3656")
		wantDecimal(t, "reports-only net", sum.Net, "7844")
		if len(sum.Groups) != 4 {
			t.Errorf("reports-only summary groups = %+v, want every shared category", sum.Groups)
		}
		var merchants []service.MerchantSpendItem
		a.get(t, owner, "/dashboard/top-merchants?scope=household&from=2026-12-01&to=2027-01-01", &merchants)
		if len(merchants) != 3 || merchants[0].Merchant != "Partner travel" || merchants[0].Amount != "3080" || merchants[2].Merchant != "Savings shop" {
			t.Errorf("merchant ranking = %+v, want Partner travel, Town Market and Savings shop", merchants)
		}
		// A category total is still offered because its numbers are still shared.
		var options service.ReportOptions
		a.get(t, partner, "/reports/options?scope=household", &options)
		found := false
		for _, c := range options.Categories {
			found = found || c.Name == "Shared travel"
		}
		if !found {
			t.Errorf("reports-only category no longer offered: %+v", options.Categories)
		}
		// Making it private removes it from every total and option at once.
		if _, err := a.households.SetShare(ctx, partner, partnerCard.ID, home.ID, model.VisibilityPrivate); err != nil {
			t.Fatal(err)
		}
		body := a.get(t, owner, "/reports/summary?"+rangeQ+"&scope=household", &sum)
		wantDecimal(t, "private income", sum.Income, "3200")
		wantDecimal(t, "private spending", sum.Spending, "576")
		wantDecimal(t, "private net", sum.Net, "2624")
		if strings.Contains(body, "8300") || strings.Contains(body, "3080") || strings.Contains(body, "Partner") || strings.Contains(body, "Shared travel") {
			t.Errorf("private share summary still has partner data: %s", body)
		}
		var fromPartner service.ReportSummary
		a.get(t, partner, "/reports/summary?"+rangeQ+"&scope=household", &fromPartner)
		wantDecimal(t, "partner sees private shared income", fromPartner.Income, "3200")
		optionsBody := a.get(t, partner, "/reports/options?scope=household", &options)
		for _, c := range options.Categories {
			if c.Name == "Shared travel" {
				t.Errorf("private account category still offered: %+v", options.Categories)
			}
		}
		if strings.Contains(optionsBody, "Shared travel") {
			t.Errorf("private share options still have travel category: %s", optionsBody)
		}
	})

	t.Run("revoked membership loses household reports at once", func(t *testing.T) {
		if err := a.households.RemoveMember(ctx, owner, partner); err != nil {
			t.Fatal(err)
		}
		for _, path := range []string{
			"/reports/summary?" + rangeQ + "&scope=household",
			"/reports/options?scope=household",
			"/reports/transactions?from=2026-12-01&to=2027-01-01&direction=spending&scope=household",
		} {
			res := a.send(t, partner, http.MethodGet, path, "")
			if res.Code != http.StatusForbidden || codeOfJSON(t, res.Body.Bytes()) != "NO_HOUSEHOLD" {
				t.Errorf("revoked partner %s: HTTP %d %s, want 403 NO_HOUSEHOLD", path, res.Code, res.Body)
			}
			for _, forbidden := range []string{"Tide Design", "Town Market", "3200", "465", "Shared food"} {
				if strings.Contains(res.Body.String(), forbidden) {
					t.Errorf("revoked partner %s leaks %q: %s", path, forbidden, res.Body)
				}
			}
		}
		// The owner's household book is now empty of shared flows; balance
		// only and private accounts still contribute nothing.
		var sum service.ReportSummary
		body := a.get(t, owner, "/reports/summary?"+rangeQ+"&scope=household", &sum)
		wantDecimal(t, "owner household income after removal", sum.Income, "3200")
		wantDecimal(t, "owner household spending after removal", sum.Spending, "465")
		if strings.Contains(body, "Partner") || strings.Contains(body, "SECRET") || strings.Contains(body, "3080") {
			t.Errorf("owner household summary after removal leaks: %s", body)
		}
		res := a.send(t, partner, http.MethodGet, "/reports/transactions?from=2026-12-01&to=2027-01-01&direction=spending", "")
		if res.Code != http.StatusOK {
			t.Fatalf("partner personal detail after removal: HTTP %d %s", res.Code, res.Body)
		}
	})
}

func codeOfJSON(t *testing.T, body []byte) string {
	t.Helper()
	var out struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("response is not JSON: %s", body)
	}
	return out.Code
}
