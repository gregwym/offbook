package router_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
)

func TestReconciliationOwnerConfirmation(t *testing.T) {
	db := openTestDB(t).Begin()
	t.Cleanup(func() { db.Rollback() })
	app := router.New(config.Config{SessionSecret: "synthetic-session"}, db)
	var session *http.Cookie
	call := func(method, path, body string, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if session != nil {
			req.AddCookie(session)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("%s %s: %d want %d: %s", method, path, w.Code, code, w.Body)
		}
		return w
	}
	hash, err := auth.HashPassword("synthetic-owner-fixture")
	if err != nil {
		t.Fatal(err)
	}
	login := func() *http.Cookie {
		t.Helper()
		u := model.User{Email: fmt.Sprintf("review-%d@example.test", time.Now().UnixNano()), PasswordHash: hash, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
		if err := db.Create(&u).Error; err != nil {
			t.Fatal(err)
		}
		session = nil
		return call("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":"synthetic-owner-fixture"}`, u.Email), 200).Result().Cookies()[0]
	}
	session = login()
	var acct struct{ Data service.AccountResponse }
	created := call("POST", "/accounts", `{"name":"Everyday","institution_slug":"fixture","account_type":"checking","currency":"USD","balance":"1200"}`, 201)
	if err := json.Unmarshal(created.Body.Bytes(), &acct); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("/accounts/%d", acct.Data.ID)
	report := func() service.ReconciliationReport {
		t.Helper()
		var res struct{ Data service.ReconciliationReport }
		if err := json.Unmarshal(call("GET", path+"/reconciliation", "", 200).Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res.Data
	}
	preview := func() string {
		t.Helper()
		call("POST", path+"/balance", `{"balance":"1210"}`, 200)
		r := report()
		cp := r.Checkpoints[0]
		if !r.NeedsAttention || !cp.Latest || !cp.CanConfirm || cp.Current.String() != "1200" || cp.After.String() != "1210" || cp.Difference.String() != "10" {
			t.Fatalf("preview: %+v", cp)
		}
		raw, err := json.Marshal(service.DifferencePreview{AssetID: cp.AssetID, ObservationID: cp.ObservationID, Current: &cp.Current, Difference: &cp.Difference})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	stale, current := preview(), preview()
	target := path + "/reconciliation/adjustment"
	owner := session
	session = login()
	call("POST", target, current, 404)
	session = owner
	call("POST", target, stale, 409)
	call("POST", target, current, 201)
	call("POST", target, current, 409)
	r := report()
	if r.NeedsAttention || !r.Checkpoints[0].Difference.IsZero() || !r.Checkpoints[0].Acknowledged || r.Checkpoints[0].Kind != model.KindAdjustment {
		t.Fatalf("confirmed: %+v", r)
	}

	// The bank's live figure for a linked card is history only, so a preview
	// of it cannot be posted.
	call("POST", path+"/balance", `{"balance":"1215"}`, 200)
	cp := report().Checkpoints[0]
	next, err := json.Marshal(service.DifferencePreview{AssetID: cp.AssetID, ObservationID: cp.ObservationID, Current: &cp.Current, Difference: &cp.Difference})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.Account{}).Where("id = ?", acct.Data.ID).Updates(map[string]any{
		"account_type": "credit_card", "plaid_item_id": "fixture-linked", "plaid_account_id": "fixture-card",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.AccountBalanceObservation{}).Where("id = ?", cp.ObservationID).Update("source", "plaid").Error; err != nil {
		t.Fatal(err)
	}
	r = report()
	if r.NeedsAttention || len(r.Checkpoints) == 0 || r.Checkpoints[0].Latest || r.Checkpoints[0].CanConfirm || r.Checkpoints[0].Difference.String() != "5" {
		t.Fatalf("live card should be history only: %+v", r)
	}
	for _, endpoint := range []string{path, path + "/reconciliation", "/accounts"} {
		body := call("GET", endpoint, "", 200).Body.String()
		if !strings.Contains(body, `"statement_status":"unverified"`) || strings.Contains(body, `"needs_attention":true`) {
			t.Fatalf("%s: %s", endpoint, body)
		}
	}
	call("POST", target, string(next), 409)
	if len(report().Checkpoints) != len(r.Checkpoints) {
		t.Fatal("rejected adjustment changed card history")
	}

	statement := path + "/reconciliation/statement"
	day := time.Now().UTC().Format(time.DateOnly)
	type input = service.CardStatementInput
	submit := func(req input, code int) service.CardStatementPreview {
		t.Helper()
		data, e := json.Marshal(req)
		if e != nil {
			t.Fatal(e)
		}
		res := call("POST", statement, string(data), code)
		var out struct{ Data service.CardStatementPreview }
		if e := json.Unmarshal(res.Body.Bytes(), &out); e != nil {
			t.Fatal(e)
		}
		return out.Data
	}
	for _, action := range []string{"opening", "adjustment", "match"} {
		t.Run(action, func(t *testing.T) {
			if err := db.SavePoint("before_statement").Error; err != nil {
				t.Fatal(err)
			}
			defer db.RollbackTo("before_statement")
			req := input{Day: day, Balance: "1205"}
			if action == "match" {
				req.Balance = "1210"
			}
			session = login()
			submit(req, 404)
			session = owner
			p := submit(req, 200)
			if p.Ledger.String() != "1210" || p.Opening.String() != "1200" || p.Version == "" {
				t.Fatalf("preview %+v", p)
			}
			req.Action, req.Version = action, p.Version
			stale := req
			stale.Balance = "99"
			submit(stale, 409)
			submit(req, 200)
			submit(req, 409)
			var opening model.Transaction
			if err := db.Where("account_id=? AND kind=?", acct.Data.ID, model.KindOpeningBalance).First(&opening).Error; err != nil {
				t.Fatal(err)
			}
			expected := "1200"
			if action == "opening" {
				expected = "1195"
			}
			if opening.Amount.String() != expected {
				t.Fatalf("unexpected opening %+v", opening)
			}
			var updated struct{ Data service.AccountResponse }
			if e := json.Unmarshal(call("GET", path, "", 200).Body.Bytes(), &updated); e != nil {
				t.Fatal(e)
			}
			if updated.Data.Balance.String() != req.Balance || updated.Data.Card == nil || updated.Data.Card.Posted == nil || updated.Data.Card.Posted.String() != req.Balance {
				t.Fatalf("account %+v", updated.Data)
			}
			for _, point := range report().Checkpoints {
				if point.Resolution != nil && point.Resolution.Action == action && point.Difference.IsZero() && !point.CanConfirm {
					return
				}
			}
			t.Fatal("missing closed statement decision")
		})
	}
}
