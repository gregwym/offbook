package router_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

// A fixed asset is created through the HTTP API with its current value on a
// chosen date, and an old account settings page that only sends unsecured
// keeps the loan's chosen asset. Bad links are 400 INVALID_ACCOUNT.
func TestFixedAsset_HTTPCreateLinkAndOldPage(t *testing.T) {
	s := newShelf(t)
	create := func(as *model.User, body string, want int) map[string]any {
		s.Helper()
		res := s.do(as, http.MethodPost, "/accounts", body)
		if res.Code != want {
			s.Fatalf("POST /accounts %s: %d %s", body, res.Code, res.Body)
		}
		var out struct {
			Data map[string]any `json:"data"`
		}
		if res.Code == http.StatusCreated {
			s.ok(json.Unmarshal(res.Body.Bytes(), &out))
		}
		return out.Data
	}
	patch := func(as *model.User, id int64, body string, want int) map[string]any {
		s.Helper()
		res := s.do(as, http.MethodPatch, fmt.Sprintf("/accounts/%d", id), body)
		if res.Code != want {
			s.Fatalf("PATCH /accounts/%d %s: %d %s", id, body, res.Code, res.Body)
		}
		var out struct {
			Data map[string]any `json:"data"`
		}
		s.ok(json.Unmarshal(res.Body.Bytes(), &out))
		return out.Data
	}
	get := func(id int64) map[string]any {
		s.Helper()
		res := s.do(s.owner, http.MethodGet, fmt.Sprintf("/accounts/%d", id), "")
		if res.Code != http.StatusOK {
			s.Fatalf("GET /accounts/%d: %d %s", id, res.Code, res.Body)
		}
		var out struct {
			Data map[string]any `json:"data"`
		}
		s.ok(json.Unmarshal(res.Body.Bytes(), &out))
		return out.Data
	}

	// Institution is optional for a fixed asset, and the value is dated.
	home := create(s.owner, `{"name":"Home","account_type":"fixed_asset","currency":"USD","balance":"500000","balance_as_of":"2026-06-15"}`, http.StatusCreated)
	homeID := int64(home["id"].(float64))
	if home["account_type"] != "fixed_asset" || home["institution_slug"] != "" {
		s.Fatalf("created home = %v", home)
	}
	detail := get(homeID)
	if detail["balance"] != "500000" {
		s.Fatalf("home balance = %v", detail["balance"])
	}
	summary, _ := detail["fixed_asset"].(map[string]any)
	if summary == nil || summary["equity"] != "500000" || summary["owed"] != "0" {
		s.Fatalf("home summary = %v", detail["fixed_asset"])
	}
	points, _ := summary["value_history"].([]any)
	if len(points) != 1 || points[0].(map[string]any)["date"] != "2026-06-15" || points[0].(map[string]any)["value"] != "500000" {
		s.Fatalf("value history = %v", summary["value_history"])
	}
	// A bad or future date is refused before anything is created.
	create(s.owner, `{"name":"Bad","account_type":"fixed_asset","currency":"USD","balance":"1","balance_as_of":"06/15/2026"}`, http.StatusBadRequest)
	create(s.owner, `{"name":"Future","account_type":"fixed_asset","currency":"USD","balance":"1","balance_as_of":"2999-01-01"}`, http.StatusBadRequest)

	loan := create(s.owner, `{"name":"Mortgage","institution_slug":"manual","account_type":"loan","currency":"USD","balance":"-300000"}`, http.StatusCreated)
	loanID := int64(loan["id"].(float64))
	if loan["fixed_asset_account_id"] != nil {
		s.Fatalf("new loan link = %v", loan["fixed_asset_account_id"])
	}

	// "No asset" plus a link is a settings error; linking clears unsecured.
	patch(s.owner, loanID, fmt.Sprintf(`{"fixed_asset_account_id":%d,"unsecured":true}`, homeID), http.StatusBadRequest)
	linked := patch(s.owner, loanID, fmt.Sprintf(`{"fixed_asset_account_id":%d}`, homeID), http.StatusOK)
	if linked["fixed_asset_account_id"] != float64(homeID) || linked["unsecured"] != false {
		s.Fatalf("linked loan = %v", linked)
	}
	// An old page knows only unsecured and sends it without the link field.
	old := patch(s.owner, loanID, `{"unsecured":true}`, http.StatusOK)
	if old["fixed_asset_account_id"] != float64(homeID) || old["unsecured"] != false {
		s.Fatalf("old page cleared the link: %v", old)
	}
	// Explicit null means "No asset".
	cleared := patch(s.owner, loanID, `{"fixed_asset_account_id":null,"unsecured":true}`, http.StatusOK)
	if cleared["fixed_asset_account_id"] != nil || cleared["unsecured"] != true {
		s.Fatalf("cleared loan = %v", cleared)
	}

	// Another owner's asset and a non-asset account are input errors.
	theirs := create(s.member, `{"name":"Their home","account_type":"fixed_asset","currency":"USD","balance":"1"}`, http.StatusCreated)
	theirsID := int64(theirs["id"].(float64))
	res := s.do(s.owner, http.MethodPatch, fmt.Sprintf("/accounts/%d", loanID), fmt.Sprintf(`{"fixed_asset_account_id":%d}`, theirsID))
	if res.Code != http.StatusBadRequest || !strings.Contains(res.Body.String(), `"INVALID_ACCOUNT"`) {
		s.Fatalf("foreign link: %d %s", res.Code, res.Body)
	}
	patch(s.owner, loanID, fmt.Sprintf(`{"fixed_asset_account_id":%d}`, s.id("checking")), http.StatusBadRequest)
	patch(s.owner, s.id("checking"), fmt.Sprintf(`{"fixed_asset_account_id":%d}`, homeID), http.StatusBadRequest)
}

// A page with 20 fixed assets and 20 loans issues the same number of SQL
// statements as one with a single asset and a single loan.
func TestFixedAsset_QueryCountDoesNotGrow(t *testing.T) {
	build := func(nLoans, nAssets int) (*shelf, int64, int64, *testutil.SQLRecorder) {
		rec := testutil.NewSQLRecorder()
		s := newShelf(t, rec)
		create := func(body string) int64 {
			s.Helper()
			res := s.do(s.owner, http.MethodPost, "/accounts", body)
			if res.Code != http.StatusCreated {
				t.Fatalf("POST /accounts: %d %s", res.Code, res.Body)
			}
			var out struct {
				Data struct {
					ID int64 `json:"id"`
				} `json:"data"`
			}
			s.ok(json.Unmarshal(res.Body.Bytes(), &out))
			return out.Data.ID
		}
		home := create(`{"name":"Home","account_type":"fixed_asset","currency":"USD","balance":"500000"}`)
		var firstLoan int64
		for i := range nLoans {
			loan := create(fmt.Sprintf(`{"name":"Mortgage %d","institution_slug":"manual","account_type":"loan","currency":"USD","balance":"-10000"}`, i))
			if i == 0 {
				firstLoan = loan
			}
			res := s.do(s.owner, http.MethodPatch, fmt.Sprintf("/accounts/%d", loan), fmt.Sprintf(`{"fixed_asset_account_id":%d}`, home))
			if res.Code != http.StatusOK {
				t.Fatalf("link loan: %d %s", res.Code, res.Body)
			}
		}
		for i := 1; i < nAssets; i++ {
			create(fmt.Sprintf(`{"name":"Asset %d","account_type":"fixed_asset","currency":"USD","balance":"1000"}`, i))
		}
		return s, home, firstLoan, rec
	}
	pages := func(s *shelf, home, loan int64) []string {
		year, _ := s.ids["year"].(string)
		lastMonth, _ := s.ids["lastmonth"].(string)
		return []string{
			"/accounts",
			fmt.Sprintf("/accounts/%d", home),
			fmt.Sprintf("/accounts/%d", loan),
			fmt.Sprintf("/accounts/%d/loan", loan),
			"/dashboard/summary",
			"/dashboard/allocation",
			"/dashboard/accounts",
			"/dashboard/net-worth" + year,
			"/dashboard/history",
			"/dashboard/account-changes?from=" + lastMonth,
			"/reports/summary" + year,
			"/dashboard/cash-flow" + year,
		}
	}
	base, baseHome, baseLoan, baseRec := build(1, 1)
	many, manyHome, manyLoan, manyRec := build(20, 20)
	basePaths, manyPaths := pages(base, baseHome, baseLoan), pages(many, manyHome, manyLoan)
	for i := range basePaths {
		baseRec.Reset()
		res := base.do(base.owner, http.MethodGet, basePaths[i], "")
		if res.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", basePaths[i], res.Code, res.Body)
		}
		one := baseRec.Count()
		manyRec.Reset()
		res = many.do(many.owner, http.MethodGet, manyPaths[i], "")
		if res.Code != http.StatusOK {
			t.Fatalf("GET %s (20 assets): %d %s", manyPaths[i], res.Code, res.Body)
		}
		got := manyRec.Count()
		if got != one {
			t.Errorf("%s: %d statements with 1 asset/loan, %d with 20", basePaths[i], one, got)
			for _, q := range manyRec.Statements() {
				if !strings.Contains(q, "SELECT") || strings.Contains(q, "FROM") {
					t.Logf("  %s", strings.Split(strings.TrimSpace(q), "\n")[0])
				}
			}
		}
	}
}
