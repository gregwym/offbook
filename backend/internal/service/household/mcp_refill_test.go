package household_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/crypto"
	"github.com/gregwym/offbook/backend/internal/mcpserver/mcpservertest"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/repository/plaidsource"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/plaid"
)

func TestMCPRefillOriginals(t *testing.T) {
	for _, binding := range []string{"linked", "direct", "empty-currency"} {
		t.Run(binding, func(t *testing.T) {
			testMCPRefillOriginals(t, binding)
		})
	}
}

func testMCPRefillOriginals(t *testing.T, binding string) {
	ctx := t.Context()
	_, db := newAggregator(t)
	owner := seedUser(t, db, "refill")
	account := seedAccount(t, db, owner, "refill")
	foreign := seedAccount(t, db, seedUser(t, db, "foreign-refill"), "other")
	key := make([]byte, 32)
	box, err := crypto.NewSecretBox(key)
	if err != nil {
		t.Fatal(err)
	}
	token, err := box.Encrypt([]byte("fixture-token"))
	if err != nil {
		t.Fatal(err)
	}
	cursor := "unchanged"
	item := &model.PlaidItem{UserID: owner, PlaidItemID: "refill-item", AccessTokenEnc: token, Status: "active", Cursor: &cursor, LastSyncStatus: "ok"}
	if err := db.Create(item).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Unscoped().Delete(item) })
	kind := "checking"
	if binding == "direct" {
		kind = "credit_card"
	}
	if err := db.Model(account).Updates(map[string]any{"plaid_item_id": item.PlaidItemID, "plaid_account_id": "acct", "account_type": kind}).Error; err != nil {
		t.Fatal(err)
	}
	if binding != "direct" {
		currency := "USD"
		if binding == "empty-currency" {
			currency = ""
		}
		if err := db.Exec(`INSERT INTO plaid_account_links(user_id,plaid_item_id,external_id,account_id,institution,name,account_type,currency) VALUES(?,?,'acct',?,'fixture','fixture','checking',?)`, owner, item.ID, account.ID, currency).Error; err != nil {
			t.Fatal(err)
		}
	}
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	t.Cleanup(func() {
		db.Unscoped().Where("user_id = ?", owner).Delete(&model.Transaction{})
		db.Unscoped().Where("user_id = ?", owner).Delete(&model.Position{})
	})
	var booked []model.Transaction
	for _, id := range []string{"saved", "early", "changed", "missing"} {
		row := model.Transaction{UserID: owner, AccountID: account.ID, AssetID: account.PrimaryQuoteAssetID, TransactionDate: day, Amount: decimal.NewFromInt(-7), Source: "plaid", Kind: model.KindFlow, PlaidTransactionID: &id}
		if err := db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.First(&row, row.ID).Error; err != nil {
			t.Fatal(err)
		}
		booked = append(booked, row)
	}
	if err := db.First(item, item.ID).Error; err != nil {
		t.Fatal(err)
	}
	const original = `{"account_id":"acct","amount":7,"date":"2026-12-01","iso_currency_code":"USD","pending":false,"transaction_id":"saved"}`
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("["+original+",null]")))
	repo := plaidsource.New(db)
	if err := repo.Save(ctx, plaidsource.Row{UserID: owner, PlaidItemID: item.ID, AccountID: &account.ID, ProviderAccountID: "acct", ProviderID: "saved", Product: "bank", Event: "added", BookedDate: "2026-12-01", PayloadDigest: digest, FirstSeenAt: day, LastSeenAt: day, Outcome: "booked", TransactionID: &booked[0].ID}, original, ""); err != nil {
		t.Fatal(err)
	}
	var mode atomic.Value
	mode.Store("ok")
	var pages atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/item/get" {
			product, consent := "transactions", "transactions"
			if mode.Load() == "unbilled" {
				product = "investments"
			} else if mode.Load() == "denied" {
				consent = "investments"
			}
			fmt.Fprintf(w, `{"item":{"item_id":"refill-item","billed_products":[%q],"consented_products":[%q]},"request_id":"fixture"}`, product, consent)
			return
		}
		var in struct {
			Cursor  string `json:"cursor"`
			Options struct {
				Original bool `json:"include_original_description"`
			} `json:"options"`
		}
		if r.URL.Path != "/transactions/sync" || json.NewDecoder(r.Body).Decode(&in) != nil || !in.Options.Original {
			t.Error("unexpected request")
			http.Error(w, "bad request", 400)
			return
		}
		pages.Add(1)
		memo := "hidden-original"
		if mode.Load() == "different" {
			memo = "hidden-other"
		}
		row := func(id string) string {
			if mode.Load() == "changed-skip" && id == "absent" {
				id = "another"
			}
			if mode.Load() == "no-text" {
				return strings.Replace(original, "saved", id, 1)
			}
			return strings.Replace(original[:len(original)-1], "saved", id, 1) + `,"original_description":"` + memo + `"}`
		}
		if in.Cursor == cursor || strings.HasPrefix(in.Cursor, "daily-") {
			modified := row("early")
			switch mode.Load() {
			case "saved-omitted":
				modified = original
			case "different", "no-text":
			case "batch":
				modified = strings.Replace(modified, `"hidden-original"`, `"another"`, 1) + "," + strings.Replace(modified, `"hidden-original"`, "null", 1)
			case "null":
				modified = strings.Replace(modified, `"hidden-original"`, "null", 1)
			case "amount":
				modified = strings.Replace(modified, `"amount":7`, `"amount":9`, 1)
			default:
				t.Error("unexpected incremental sync")
			}
			fmt.Fprintf(w, `{"added":[],"modified":[%s],"removed":[],"has_more":false,"next_cursor":%q,"request_id":"increment"}`, modified, "daily-"+mode.Load().(string))
			return
		}
		if in.Cursor == "" {
			fmt.Fprintf(w, `{"added":[%s],"modified":[],"removed":[],"has_more":true,"next_cursor":"page2","request_id":"one"}`, row("saved"))
			return
		}
		if in.Cursor != "page2" {
			t.Error("unexpected history cursor")
			http.Error(w, "bad request", 400)
			return
		}
		if mode.Load() == "fail" {
			http.Error(w, "interrupted", 500)
			return
		}
		fmt.Fprintf(w, `{"added":[%s,%s,%s],"modified":[],"removed":[],"has_more":false,"next_cursor":"done","request_id":"two"}`, row("early"), row("absent"), strings.Replace(row("changed"), "amount\":7", "amount\":9", 1))
	}))
	t.Cleanup(server.Close)
	issued, err := auth.NewMCPKeyService(repository.NewMCPKeyRepository(db), testSecret).IssueUserKey(ctx, model.MCPUnified, owner)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{SessionSecret: testSecret, FrontendURL: "http://localhost", PlaidClientID: "fixture", PlaidSecret: "fixture", PlaidTokenKey: key, PlaidEnv: server.URL}
	app := httptest.NewServer(router.New(cfg, db))
	t.Cleanup(app.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "refill-check", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: app.URL + "/api/v1/mcp", HTTPClient: &http.Client{Transport: mcpBearer(issued)}, MaxRetries: -1}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	call := func(id int64, preview string, fail bool) plaid.OriginalRefill {
		t.Helper()
		res, err := session.CallTool(ctx, mcpservertest.Action("refill_plaid_originals", map[string]any{"account_id": id, "preview": preview}))
		if err != nil || res.IsError != fail {
			t.Fatalf("refill: %v %+v", err, res)
		}
		raw, err := json.Marshal(res)
		if err != nil || strings.Contains(string(raw), "hidden-") {
			t.Fatal("private output")
		}
		var body struct{ Data plaid.OriginalRefill }
		raw, err = json.Marshal(res.StructuredContent)
		if err != nil || json.Unmarshal(raw, &body) != nil {
			t.Fatal("invalid result")
		}
		return body.Data
	}
	call(foreign.ID, "", true)
	if binding == "linked" {
		for _, change := range []map[string]any{
			{"currency": "EUR"}, {"retired": true}, {"relinked_at": day}, {"account_id": nil}, {"external_id": "other"},
		} {
			if err := db.Table("plaid_account_links").Where("plaid_item_id = ?", item.ID).Updates(change).Error; err != nil {
				t.Fatal(err)
			}
			call(account.ID, "", true)
			if err := db.Exec(`UPDATE plaid_account_links SET currency = 'USD', retired = false, relinked_at = NULL, account_id = ?, external_id = 'acct' WHERE plaid_item_id = ?`, account.ID, item.ID).Error; err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, state := range []struct {
		status string
		cursor string
	}{
		{"syncing", cursor},
		{"reauth_required", cursor},
		{"ok", ""},
	} {
		if err := db.Model(item).UpdateColumns(map[string]any{"last_sync_status": state.status, "cursor": state.cursor}).Error; err != nil {
			t.Fatal(err)
		}
		call(account.ID, "", true)
	}
	if err := db.Model(item).UpdateColumn("cursor", cursor).Error; err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"unbilled", "denied"} {
		mode.Store(m)
		call(account.ID, "", true)
	}
	if pages.Load() != 0 {
		t.Fatal("unverified account requested transactions")
	}
	// Verify that a withdrawal approved before enrichment still applies.
	_, correction := correctionClients(t, db)
	type args = map[string]any
	order := func(action string, id any) args {
		t.Helper()
		p := correction(session, "read_correction_preview", args{"items": []args{{"action": action, "transaction_id": id}}}, false)
		return args{"operation_id": action, "digest": p["digest"], "lines": p["lines"]}
	}
	receipt := correction(session, "apply_correction", order("offset", booked[0].ID), false)
	adjustment := receipt["changes"].([]any)[0].(args)["transaction_id"]
	withdraw := order("withdraw_adjustment", adjustment)
	mode.Store("no-text")
	if empty := call(account.ID, "", false); empty.NoDescription != 2 || empty.Descriptions != 0 || empty.Originals != 1 {
		t.Fatalf("unexpected coverage without descriptions: %+v", empty)
	}
	mode.Store("ok")
	plan := call(account.ID, "", false)
	if plan.Preview == "" || plan.Descriptions != 1 || plan.Originals != 1 || plan.Missing != 1 || plan.Changed != 1 || plan.Unmatched != 1 || plan.Applied {
		t.Fatalf("preview: %+v", plan)
	}
	for _, m := range []string{"different", "fail", "changed-skip"} {
		mode.Store(m)
		call(account.ID, plan.Preview, true)
	}
	check := func(count int64) plaidsource.Detail {
		t.Helper()
		rows, n, err := repo.List(ctx, owner, account.ID, plaidsource.Filter{Limit: 10})
		if err != nil || n != count {
			t.Fatalf("got %d originals: %v", n, err)
		}
		for _, row := range rows {
			if row.ProviderID == "saved" {
				detail, err := repo.Find(ctx, owner, account.ID, row.ID)
				if err != nil || detail.Payload != original || detail.PayloadDigest != digest || !detail.LastSeenAt.Equal(day) {
					t.Fatal("original changed")
				}
				return detail
			}
		}
		t.Fatal("missing original")
		return plaidsource.Detail{}
	}
	check(1)
	mode.Store("ok")
	if !call(account.ID, plan.Preview, false).Applied {
		t.Fatal("not applied")
	}
	t.Cleanup(func() {
		db.Unscoped().Where("user_id = ?", owner).Delete(&model.ClassificationWorkItem{})
	})
	var refillWork int64
	if err := db.Model(&model.ClassificationWorkItem{}).Where("user_id = ? AND account_id = ?", owner, account.ID).Count(&refillWork).Error; err != nil || refillWork == 0 {
		t.Fatalf("refill did not enqueue classification work: %d err=%v", refillWork, err)
	}
	call(account.ID, plan.Preview, true)
	for _, m := range []string{"ok", "different"} {
		mode.Store(m)
		if again := call(account.ID, "", false); again.Preview != "" || again.Complete != 2 {
			t.Fatalf("repeat %s: %+v", m, again)
		}
	}
	replay, err := repo.Replay(ctx, owner, account.ID, "2026-12-01", "2026-12-01")
	if err != nil || len(replay) != 1 || replay[0].ProviderID != "saved" {
		t.Fatal("later archive changed the replay set")
	}
	detail := check(2)
	var ownerCookie *http.Cookie
	for _, reader := range []int64{owner, foreign.UserID} {
		sessionToken, err := auth.NewToken()
		if err != nil {
			t.Fatal(err)
		}
		web := &model.Session{UserID: reader, TokenHash: auth.HashToken(sessionToken, testSecret), ExpiresAt: time.Now().Add(time.Hour)}
		if err := db.Create(web).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Delete(web) })
		req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/accounts/%d/plaid-sources/%d", account.ID, detail.ID), nil)
		req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: sessionToken})
		res := httptest.NewRecorder()
		app.Config.Handler.ServeHTTP(res, req)
		if reader != owner {
			if res.Code != http.StatusNotFound || strings.Contains(res.Body.String(), "hidden-") {
				t.Fatalf("foreign source detail: %d", res.Code)
			}
			continue
		}
		ownerCookie = req.Cookies()[0]
		var body struct {
			Data struct {
				Payload     string
				Description *plaidsource.BankDescription `json:"supplemental_description"`
			}
		}
		if res.Code != http.StatusOK || res.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(res.Body.Bytes(), &body) != nil {
			t.Fatalf("owner source detail: %d", res.Code)
		}
		supplement := body.Data.Description
		if supplement == nil || supplement.Text != "hidden-original" || supplement.ReceivedAt.IsZero() || body.Data.Payload != original {
			t.Fatal("missing or altered bank detail")
		}
	}
	access := plaid.NewSourceService(db)
	for _, row := range []model.Transaction{booked[0], booked[1]} {
		saved, n, err := repo.List(ctx, owner, account.ID, plaidsource.Filter{TransactionID: row.ID, Limit: 10})
		if err != nil || n != 1 {
			t.Fatal("expected one linked original")
		}
		projected, err := access.DebugFind(ctx, owner, account.ID, saved[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(projected)
		if err != nil || strings.Contains(string(raw), "hidden-") {
			t.Fatal("debug read exposed the bank description")
		}
	}
	fields, err := repository.NewPIIRepository(db).GetAll(ctx, "plaid_source_row", detail.ID)
	if err != nil || fields["original_description"] != "hidden-original" {
		t.Fatal("description missing")
	}
	var after model.PlaidItem
	if err := db.First(&after, item.ID).Error; err != nil || after.Cursor == nil || *after.Cursor != cursor || !after.UpdatedAt.Equal(item.UpdatedAt) {
		t.Fatalf("sync state changed: %v to %v", item.UpdatedAt, after.UpdatedAt)
	}
	if order("withdraw_adjustment", adjustment)["digest"] != withdraw["digest"] {
		t.Fatal("refill changed withdrawal evidence")
	}
	syncDaily := func(t *testing.T, change string) {
		t.Helper()
		mode.Store(change)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/plaid/items/refill-item/sync-transactions", nil)
		req.AddCookie(ownerCookie)
		res := httptest.NewRecorder()
		app.Config.Handler.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("sync: %d %s", res.Code, res.Body)
		}
	}
	undo := args{"undo_of": receipt["receipt_id"]}
	before := correction(session, "read_correction_preview", undo, false)
	syncDaily(t, "saved-omitted")
	var saved model.Transaction
	if err := db.First(&saved, booked[0].ID).Error; err != nil || !saved.UpdatedAt.Equal(booked[0].UpdatedAt) || !saved.Amount.Equal(booked[0].Amount) {
		t.Errorf("exact redelivery changed the booking: %v, amount %s", err, saved.Amount)
	}
	current, err := repo.Find(ctx, owner, account.ID, detail.ID)
	if err != nil || current.Event != "added" || current.SupplementalDescription == nil || current.SupplementalDescription.Text != "hidden-original" {
		t.Errorf("exact redelivery changed the source: %v, event %s", err, current.Event)
	}
	if order("withdraw_adjustment", adjustment)["digest"] != withdraw["digest"] {
		t.Error("exact redelivery changed withdrawal evidence")
	}
	if correction(session, "read_correction_preview", undo, false)["digest"] != before["digest"] {
		t.Fatal("exact redelivery changed receipt undo evidence")
	}
	check(2)
	correction(session, "withdraw_adjustments", withdraw, false)
	var ledger []model.Transaction
	if err := db.Where("user_id = ? AND account_id = ?", owner, account.ID).Order("id").Find(&ledger).Error; err != nil || len(ledger) != len(booked) {
		t.Fatal("ledger changed")
	}
	for i, row := range ledger {
		if row.ID != booked[i].ID || !row.Amount.Equal(booked[i].Amount) || !row.UpdatedAt.Equal(booked[i].UpdatedAt) {
			t.Fatal("entry changed")
		}
	}

	if raw, err := repo.BankPayload(ctx, foreign.UserID, detail.ID); err == nil || raw != "" {
		t.Fatal("foreign bank payload returned")
	}
	early := booked[1]
	offset := args{"items": []args{{"action": "offset", "transaction_id": early.ID}}}
	correction(session, "read_correction_preview", offset, true)
	for _, change := range []string{"different", "null", "no-text", "batch", "amount"} {
		t.Run(change, func(t *testing.T) {
			syncDaily(t, change)
			var entry model.Transaction
			if err := db.First(&entry, early.ID).Error; err != nil {
				t.Fatal(err)
			}
			rows, n, err := repo.List(ctx, owner, account.ID, plaidsource.Filter{TransactionID: early.ID, Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			if change == "amount" {
				if n != 2 || !entry.Amount.Equal(decimal.NewFromInt(-9)) {
					t.Fatalf("real correction: %d sources, amount %s", n, entry.Amount)
				}
				return
			}
			if n != 1 || len(rows) != 1 || rows[0].Reason != plaidsource.HistoryCapture || !entry.UpdatedAt.Equal(early.UpdatedAt) || !entry.Amount.Equal(early.Amount) {
				t.Fatalf("memo only: %d sources, timestamp changed: %t, amount %s", n, !entry.UpdatedAt.Equal(early.UpdatedAt), entry.Amount)
			}
			detail, err := repo.Find(ctx, owner, account.ID, rows[0].ID)
			if err != nil || !strings.Contains(detail.Payload, "hidden-original") || detail.SupplementalDescription != nil {
				t.Error("existing description was replaced")
			}
			result, err := session.CallTool(ctx, mcpservertest.Action("read_correction_preview", offset))
			if err != nil || !result.IsError {
				t.Fatalf("later archive became offset evidence: %v", err)
			}
		})
	}
}
