package router_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/handler"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/shopspring/decimal"
)

type statementFixture struct{ data *ingestion.Extraction }

func (f statementFixture) For(context.Context, int64) (ingestion.Extractor, error) { return f, nil }
func (f statementFixture) Extract(context.Context, ingestion.Document) (*ingestion.Extraction, error) {
	return f.data, nil
}
func (f statementFixture) Name() string        { return "fixture" }
func (f statementFixture) Handles(string) bool { return true }

func TestReconcileSources_HTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := openTestDB(t).Begin()
	t.Cleanup(func() { db.Rollback() })
	var rowsLater, firstProvider, fileFirst atomic.Bool
	itemID, acctID := "probe-item", "probe-id"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		item := map[string]any{"item_id": itemID, "products": []string{"transactions"}}
		card := map[string]any{"account_id": acctID, "name": "Probe", "type": "credit", "subtype": "credit card", "mask": "4321", "balances": map[string]any{"current": -11, "iso_currency_code": "USD"}}
		out := map[string]any{"request_id": "synthetic", "item": item, "accounts": []any{card}}
		switch req.URL.Path {
		case "/item/public_token/exchange":
			out["item_id"], out["access_token"] = itemID, "fake"
		case "/accounts/get", "/item/get":
		case "/transactions/sync":
			added := []any{}
			if rowsLater.Load() {
				for i, amount := range []float64{4.50, 4.50, -20} {
					label := "Coffee"
					if amount < 0 {
						label = "Refund"
					}
					added = append(added, map[string]any{"transaction_id": fmt.Sprintf("fixture-%d", i), "account_id": acctID, "amount": amount, "iso_currency_code": "USD", "date": "2025-03-10", "name": label, "pending": false})
				}
			}
			if fileFirst.Load() {
				for _, id := range []string{"same", "changed"} {
					added = append(added, map[string]any{"transaction_id": id, "account_id": acctID, "amount": 14, "iso_currency_code": "USD", "date": "2026-10-12", "name": "File first", "pending": false})
				}
			}
			if firstProvider.Load() {
				added = append(added, map[string]any{"transaction_id": "original-id", "account_id": acctID, "amount": 12, "iso_currency_code": "USD", "date": "2025-03-12", "name": "Original", "pending": false})
			}
			out["added"], out["modified"], out["removed"] = added, []any{}, []any{}
			out["next_cursor"], out["has_more"], out["transactions_update_status"] = fmt.Sprint("cursor", rowsLater.Load()), false, "HISTORICAL_UPDATE_COMPLETE"
		default:
			t.Errorf("unknown route %s", req.URL.Path)
			w.WriteHeader(404)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer upstream.Close()
	app := router.New(config.Config{SessionSecret: "synthetic-session", PlaidClientID: "fixture", PlaidSecret: "fixture", PlaidEnv: upstream.URL, PlaidTokenKey: make([]byte, 32)}, db)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	hash, err := auth.HashPassword("synthetic-owner-fixture")
	check(err)
	u := model.User{Email: "probe897@example.test", PasswordHash: hash, LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
	check(db.Create(&u).Error)
	var session *http.Cookie
	call := func(srv http.Handler, method, path string, b *bytes.Buffer, ct string, want int, out any) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1"+path, b)
		req.Header.Set("Content-Type", ct)
		if session != nil {
			req.AddCookie(session)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s status=%d want=%d: %s", method, path, rec.Code, want, rec.Body)
		}
		if out != nil {
			check(json.Unmarshal(rec.Body.Bytes(), &struct {
				Data any `json:"data"`
			}{out}))
		}
		return rec
	}
	do := func(method, path, body string, want int, out any) *httptest.ResponseRecorder {
		t.Helper()
		return call(app, method, path, bytes.NewBufferString(body), "application/json", want, out)
	}
	session = do("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":"synthetic-owner-fixture"}`, u.Email), 200, nil).Result().Cookies()[0]
	newAccount := func(kind, balance string) model.Account {
		t.Helper()
		var a model.Account
		do("POST", "/accounts", fmt.Sprintf(`{"name":"Test %s %s","account_type":%q,"currency":"USD","balance":%q,"institution_slug":"fixture"}`, kind, balance, kind, balance), 201, &a)
		return a
	}
	path := func(a model.Account) string { return fmt.Sprintf("/accounts/%d", a.ID) }
	balance := func(a model.Account) string {
		var r service.AccountResponse
		do("GET", path(a), "", 200, &r)
		return r.Balance.String()
	}
	wantUpload := 200
	review := ""
	rowCategories := ""
	upload := func(a model.Account, file, data string, commit bool, ext *ingestion.Extraction) service.ImportResult {
		t.Helper()
		var srv http.Handler = app
		route := path(a) + "/transactions/import"
		if ext != nil {
			// Use the same registered HTTP import handlers and database, substituting only document recognition.
			groupEngine := gin.New()
			group := groupEngine.Group("/api/v1")
			group.Use(func(c *gin.Context) {
				c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), u.ID))
				c.Next()
			})
			svc := service.NewTransactionService(repository.NewTransactionRepository(db), repository.NewAccountRepository(db), repository.NewCategoryRepository(db)).WithJobRepo(repository.NewIngestionJobRepository(db)).WithStatementPositions(db, repository.NewAssetRepository(db))
			handler.NewTransactionHandler(svc).WithExtractorResolver(statementFixture{ext}).Register(group)
			srv = groupEngine
			route += "/extract"
		}
		var body bytes.Buffer
		w := multipart.NewWriter(&body)
		f, err := w.CreateFormFile("file", file)
		check(err)
		_, err = f.Write([]byte(data))
		check(err)
		check(w.WriteField("commit", fmt.Sprint(commit)))
		check(w.WriteField("review", review))
		if rowCategories != "" {
			check(w.WriteField("row_categories", rowCategories))
		}
		check(w.WriteField("consent", "true"))
		check(w.Close())
		var res service.ImportResult
		call(srv, "POST", route, &body, w.FormDataContentType(), wantUpload, &res)
		return res
	}

	bank := newAccount("checking", "1000")
	check(db.Exec("UPDATE account_balance_observations SET as_of='2026-04-01' WHERE account_id=?", bank.ID).Error)
	check(db.Exec("UPDATE transactions SET transaction_date='2026-04-01' WHERE account_id=?", bank.ID).Error)
	early := "Date,Description,Amount\n2026-03-01,Salary,500\n2026-03-03,Rent,-200\n2026-04-09,Normal,-50\n"
	opening := func(day, amount, current string) {
		t.Helper()
		var row model.Transaction
		check(db.First(&row, "account_id=? AND kind='opening_balance'", bank.ID).Error)
		if row.Amount.String() != amount || row.TransactionDate.Format("2006-01-02") != day || balance(bank) != current {
			t.Fatalf("opening = %s on %s, current = %s; want %s on %s and %s", row.Amount, row.TransactionDate, balance(bank), amount, day, current)
		}
	}
	save := func(a model.Account, data string) service.ImportResult {
		t.Helper()
		r := upload(a, "activity.csv", data, false, nil)
		review = fmt.Sprintf("{\"version\":%q}", r.Version)
		rowCategories = ""
		for _, row := range r.Rows {
			if row.Status == service.ImportNew && row.CardCredit != nil && row.CardCredit.NeedsCategory {
				var shopping int64
				check(db.Raw("SELECT id FROM categories WHERE slug='shopping' AND user_id IS NULL").Scan(&shopping).Error)
				raw, err := json.Marshal(map[string]int64{row.CardCredit.RowKey: shopping})
				check(err)
				rowCategories = string(raw)
				break
			}
		}
		defer func() { review, rowCategories = "", "" }()
		return upload(a, "activity.csv", data, true, nil)
	}
	undo := func(a model.Account, id int64) {
		t.Helper()
		url := fmt.Sprintf("%s/imports/%d/undo", path(a), id)
		var prev service.ImportHistoryEntry
		do("POST", url, "{\"preview\":true}", 200, &prev)
		do("POST", url, fmt.Sprintf("{\"version\":%q}", prev.Version), 200, nil)
	}
	// A quote currency/precision mismatch is a visible skipped row.
	bad := upload(bank, "mismatch.csv", "Date,Description,Amount,Currency\n2026-05-01,Other currency,10,EUR\n2026-05-02,Precision,1.0000000000000000009,USD\n", false, nil)
	if bad.ErrorCount != 2 {
		t.Fatal(bad)
	}
	first := save(bank, early)
	opening("2026-03-01", "700", "950")
	if replay := upload(bank, "other.csv", early, false, nil); replay.DuplicateCount != 3 {
		t.Fatalf("replay=%+v", replay)
	}
	second := save(bank, "Date,Description,Amount\n2026-02-01,Bonus,60\n")
	opening("2026-02-01", "640", "950")
	ex, err := ingestion.CSVExtractor{}.Extract(context.Background(), ingestion.Document{Data: []byte(early)})
	check(err)
	ex.Source = "pdf"
	pdf := upload(bank, "statement.pdf", "%PDF fixture", false, ex)
	if pdf.NewCount != 0 || pdf.DuplicateCount != 3 || len(pdf.Rows[0].Candidates) != 1 {
		t.Fatalf("overlap %+v", pdf)
	}
	for _, r := range pdf.Rows {
		if r.Status != service.ImportDuplicate || r.Match == 0 || len(r.Candidates) != 1 {
			t.Fatalf("overlap row was not linked automatically: %+v", r)
		}
	}
	url := fmt.Sprintf("/transactions/import/jobs/%d/commit", *pdf.JobID)
	var checked service.ImportResult
	do("POST", url, `{"preview":true}`, 200, &checked)
	do("POST", url, fmt.Sprintf(`{"version":%q}`, checked.Version), 200, nil)
	undo(bank, *first.JobID)
	opening("2026-02-01", "640", "950")
	undo(bank, *pdf.JobID)
	opening("2026-02-01", "940", "1000")
	undo(bank, *second.JobID)
	opening("2026-04-01", "1000", "1000")
	// Whole-file retry after withdrawal restores the coverage only once.
	again := save(bank, early)
	opening("2026-03-01", "700", "950")
	initialProof := upload(bank, "proof.csv", "Date,Description,Activity,Amount\n2026-02-01,Opening,opening,700\n", false, nil)
	if len(initialProof.Changes) != 1 || initialProof.Changes[0].Blocked == "" {
		t.Fatal("unverified earlier opening")
	}
	// A later correction invalidates both confirmation and undo previews.
	url = fmt.Sprintf("%s/imports/%d/undo", path(bank), *again.JobID)
	var removal service.ImportHistoryEntry
	do("POST", url, `{"preview":true}`, 200, &removal)
	var changed model.Transaction
	check(db.First(&changed, "account_id=? AND import_job_id=? AND amount=-50", bank.ID, *again.JobID).Error)
	do("PATCH", fmt.Sprintf("/transactions/%d", changed.ID), `{"notes":"keep my correction","description":"Renamed"}`, 200, nil)
	do("POST", url, fmt.Sprintf(`{"version":%q}`, removal.Version), 409, nil)
	review = fmt.Sprintf(`{"version":%q}`, initialProof.Version)
	wantUpload = 409
	upload(bank, "proof.csv", "Date,Description,Activity,Amount\n2026-02-01,Opening,opening,700\n", true, nil)
	wantUpload = 200
	review = ""
	undo(bank, *again.JobID)
	opening("2026-04-01", "1000", "950")
	check(db.First(&changed, changed.ID).Error)
	if changed.Notes == nil || *changed.Notes != "keep my correction" {
		t.Fatal(changed)
	}
	do("POST", url, fmt.Sprintf(`{"version":%q}`, removal.Version), 409, nil)
	// A statement's closing number needs a complete, verified interval.
	history := newAccount("checking", "500")
	check(db.Exec("UPDATE transactions SET transaction_date='2026-04-01' WHERE account_id=?", history.ID).Error)
	statementFile := "Date,Description,Activity,Amount\n2026-04-06,Transport,cash,-20\n2026-04-30,Close,closing,490\n"
	review = `{"derive":true}`
	if x := upload(history, "close.csv", statementFile, false, nil); len(x.Changes) != 1 || x.Changes[0].Blocked == "" {
		t.Fatal("unchecked close changed opening")
	}
	review = `{"derive":true,"complete":true}`
	derived := upload(history, "close.csv", statementFile, false, nil)
	if len(derived.Changes) != 1 || derived.Changes[0].Blocked != "" || derived.Changes[0].After.String() != "510" {
		t.Fatal(derived)
	}
	review = fmt.Sprintf(`{"derive":true,"complete":true,"version":%q}`, derived.Version)
	applied := upload(history, "close.csv", statementFile, true, nil)
	review = ""
	if balance(history) != "490" {
		t.Fatal(balance(history))
	}
	undo(history, *applied.JobID)
	if balance(history) != "500" {
		t.Fatal(balance(history))
	}
	card := newAccount("credit_card", "0")
	do("POST", "/transactions", fmt.Sprintf("{\"account_id\":%d,\"transaction_date\":\"2025-03-05\",\"amount\":\"-17.99\",\"description\":\"Bakery\",\"notes\":\"keep\"}", card.ID), 201, nil)
	photo := upload(card, "card.jpg", "synthetic photo", false, &ingestion.Extraction{Source: "photo", Rows: []ingestion.ParsedRow{ingestion.NewRow(1, "2025-03-05", "-17.99", "Bakery", 1)}})
	if photo.NewCount != 0 || len(photo.Rows[0].Candidates) != 1 || photo.Rows[0].Status != service.ImportDuplicate {
		t.Fatal(photo)
	}
	photoID := photo.Rows[0].Candidates[0].ID
	if photo.Rows[0].Match != photoID {
		t.Fatalf("photo overlap was not linked automatically: %+v", photo.Rows[0])
	}
	url = fmt.Sprintf("/transactions/import/jobs/%d/commit", *photo.JobID)
	do("POST", url, `{"preview":true}`, 200, &checked)
	do("POST", url, fmt.Sprintf(`{"version":%q}`, checked.Version), 200, nil)
	undo(card, *photo.JobID)
	var kept model.Transaction
	check(db.First(&kept, photoID).Error)
	if kept.Notes == nil || *kept.Notes != "keep" {
		t.Fatal("lost manual note")
	}
	invest := newAccount("investment", "0")
	res := save(invest, "Date,Description,Asset,Quantity,Amount\n2025-03-04,Staking reward,SIM,0.0125,8.25\n")
	var reward model.Transaction
	check(db.First(&reward, "account_id=? AND import_job_id=?", invest.ID, *res.JobID).Error)
	if reward.AssetID == invest.PrimaryQuoteAssetID || reward.Amount.String() != "0.0125" {
		t.Fatal(reward)
	}
	trade := save(invest, "Date,Description,Activity,Asset,Asset Kind,Quantity,Amount\n2026-05-08,Buy,buy,SIM,crypto,2,-45\n")
	var count int64
	check(db.Model(&model.Transaction{}).Where("import_job_id=? AND kind=? AND transfer_pair_id IS NOT NULL", *trade.JobID, model.KindTradeLeg).Count(&count).Error)
	if count != 2 {
		t.Fatal("missing trade leg")
	}
	undo(invest, *trade.JobID)
	check(db.Model(&model.Transaction{}).Where("import_job_id=?", *trade.JobID).Count(&count).Error)
	if count != 0 {
		t.Fatal("stale trade leg")
	}
	do("POST", "/plaid/link/exchange", "{\"public_token\":\"fixture-public\"}", 201, nil)
	syncPath := "/plaid/items/" + itemID + "/sync"
	do("POST", syncPath, "", 204, nil)
	var linked model.Account
	check(db.First(&linked, "user_id=? AND plaid_account_id=?", u.ID, acctID).Error)
	file := save(linked, "Date,Description,Amount\n2025-03-10,Coffee,-4.50\n2025-03-10,Coffee,-4.50\n2025-03-10,Refund,20\n")
	rowsLater.Store(true)
	for range 2 {
		do("POST", syncPath, "", 204, nil)
	}
	checkCount := func() {
		var count int64
		check(db.Model(&model.Transaction{}).Where("account_id=? AND kind=?", linked.ID, model.KindFlow).Count(&count).Error)
		if count != 3 {
			t.Fatalf("got %d flows, expected two purchases and a credit", count)
		}
	}
	checkCount()
	var evidence []service.ActivityEvidence
	do("GET", path(linked)+"/transactions/evidence", "", 200, &evidence)
	used := map[int64]bool{}
	for _, e := range evidence {
		if e.Source != "plaid" {
			continue
		}
		if e.TransactionID == nil || e.Decision != "linked" {
			t.Fatalf("provider overlap was not linked automatically: %+v", e)
		}
		if used[*e.TransactionID] {
			t.Fatalf("two provider rows claimed ledger entry %d", *e.TransactionID)
		}
		used[*e.TransactionID] = true
	}
	if len(used) != 3 {
		t.Fatalf("wanted three separate links, got %v", used)
	}
	undo(linked, *file.JobID)
	do("POST", syncPath, "", 204, nil)
	checkCount()
	firstProvider.Store(true)
	do("POST", syncPath, "", 204, nil)
	// A revision with a known transaction ID is never another purchase.
	revised := "Date,Description,Amount,Transaction ID\n2025-03-12,Original,-13,original-id\n"
	revisedPreview := upload(linked, "revision.csv", revised, false, nil)
	if revisedPreview.NewCount != 0 || revisedPreview.Rows[0].Status != service.ImportReviewRow {
		t.Errorf("changed amount on a known provider ID was not held for review: %+v", revisedPreview.Rows[0])
	} else {
		saved := save(linked, revised)
		if saved.InsertedCount != 0 {
			t.Fatal("provider conflict became a second purchase")
		}
		var conflicts []service.ActivityEvidence
		do("GET", path(linked)+"/transactions/evidence", "", 200, &conflicts)
		found := false
		for _, e := range conflicts {
			if e.JobID == nil || *e.JobID != *saved.JobID {
				continue
			}
			if e.Decision != "conflict" || e.TransactionID != nil {
				t.Fatal("incorrect conflict state", e)
			}
			found = true
			do("POST", path(linked)+"/transactions/evidence", fmt.Sprintf(`{"id":%d,"match":-1,"version":%q}`, e.ID, e.Version), 409, nil)
		}
		if !found {
			t.Fatal("lost the conflicting version")
		}
		// An unlinked conflicting document must not invalidate the native
		// posting or prevent independent confirmation by a correct file.
		var original model.Transaction
		check(db.Where("account_id=? AND plaid_transaction_id=?", linked.ID, "original-id").Take(&original).Error)
		correct := "Date,Description,Amount,Transaction ID\n2025-03-12,Verified,-12,original-id\n"
		for _, removed := range []bool{false, true} {
			if removed {
				undo(linked, *saved.JobID)
			}
			for range 2 {
				do("POST", syncPath, "", 204, nil)
			}
			check(db.Model(&service.ActivityEvidence{}).Where("account_id=? AND source='plaid' AND source_key=? AND decision='conflict' AND withdrawn_at IS NULL", linked.ID, "original-id").Count(&count).Error)
			if count != 0 {
				t.Errorf("native replay became a conflict (document withdrawn=%t)", removed)
			}
			proof := upload(linked, "activity.csv", correct, false, nil)
			if proof.Rows[0].Match != original.ID || proof.DuplicateCount != 1 {
				t.Errorf("correct evidence lost its posting (document withdrawn=%t): %+v", removed, proof.Rows[0])
				continue
			}
			if !removed {
				receipt := save(linked, correct)
				if receipt.Rows[0].Match != original.ID || receipt.InsertedCount != 0 {
					t.Fatal("correct file did not support the original")
				}
				undo(linked, *receipt.JobID)
			}
		}
	}
	csv := "Date,Description,Amount,Transaction ID\n2025-03-12,Original,-12,original-id\n2026-10-01,Missing,-6,\n"
	matched := save(linked, csv)
	if matched.Rows[0].Match == 0 || matched.NewCount != 1 || matched.DuplicateCount != 1 {
		t.Fatal(matched)
	}
	do("POST", syncPath, "", 204, nil)
	check(db.Model(&service.ActivityEvidence{}).Where("account_id=? AND source_key=? AND decision='conflict' AND withdrawn_at IS NULL", linked.ID, "original-id").Count(&count).Error)
	if count != 0 {
		t.Fatal("replaying the same provider ID after matching a file produced a conflict")
	}
	alt := upload(linked, "both.pdf", "%PDF second fixture", false, &ingestion.Extraction{Source: "pdf", Rows: []ingestion.ParsedRow{ingestion.NewRow(1, "2025-03-12", "-12", "Original", 1), ingestion.NewRow(2, "2026-10-01", "-6", "Missing", 1)}})
	if alt.NewCount != 0 || len(alt.Rows[0].Candidates) != 1 || len(alt.Rows[1].Candidates) != 1 || alt.Rows[0].Status != service.ImportDuplicate || alt.Rows[1].Status != service.ImportDuplicate {
		t.Fatal(alt)
	}
	if alt.Rows[0].Match != alt.Rows[0].Candidates[0].ID || alt.Rows[1].Match != alt.Rows[1].Candidates[0].ID {
		t.Fatalf("PDF overlaps were not linked automatically: %+v", alt.Rows)
	}
	url = fmt.Sprintf("/transactions/import/jobs/%d/commit", *alt.JobID)
	do("POST", url, `{"preview":true}`, 200, &checked)
	do("POST", url, fmt.Sprintf(`{"version":%q}`, checked.Version), 200, nil)
	undo(linked, *matched.JobID)
	var keptWithSource model.Transaction
	check(db.First(&keptWithSource, alt.Rows[1].Candidates[0].ID).Error)
	undo(linked, *alt.JobID)
	check(db.Model(&model.Transaction{}).Where("account_id=? AND kind=?", linked.ID, model.KindFlow).Count(&count).Error)
	if count != 4 {
		t.Fatalf("provider lost after undo: %d", count)
	}

	{
		save(linked, "Date,Description,Amount,Transaction ID\n2026-10-12,First,-14,same\n2026-10-12,First revised,-15,changed\n")
		fileFirst.Store(true)
		for range 2 {
			do("POST", syncPath, "", 204, nil)
		}
		for id, want := range map[string]string{"same": "linked", "changed": "conflict"} {
			var e service.ActivityEvidence
			check(db.Where("account_id=? AND source='plaid' AND source_key=? AND withdrawn_at IS NULL", linked.ID, id).Take(&e).Error)
			if e.Decision != want || (e.TransactionID != nil) != (want == "linked") {
				t.Fatal(id, e)
			}
		}
		check(db.Model(&model.Transaction{}).Where("account_id=? AND kind=?", linked.ID, model.KindFlow).Count(&count).Error)
		if count != 6 {
			t.Fatal("file-first replay duplicated postings", count)
		}
	}
	{
		card := newAccount("credit_card", "-950")
		// Date a synthetic account and enable the same statement route as a linked card, with no external connection.
		check(db.Exec("UPDATE accounts SET plaid_account_id='probe-fake-linked-card' WHERE id=? AND user_id=?", card.ID, u.ID).Error)
		check(db.Exec("UPDATE account_balance_observations SET as_of='2026-03-01 00:00:00+00' WHERE account_id=? AND user_id=?", card.ID, u.ID).Error)
		check(db.Exec("UPDATE transactions SET transaction_date='2026-03-01' WHERE account_id=? AND user_id=? AND kind='opening_balance'", card.ID, u.ID).Error)
		statement := func(day, amount, action string, exclude []int64) {
			t.Helper()
			route := path(card) + "/reconciliation/statement"
			req := service.CardStatementInput{Day: day, Balance: amount, Excluded: exclude}
			body, err := json.Marshal(req)
			check(err)
			var p service.CardStatementPreview
			do("POST", route, string(body), 200, &p)
			req.Action, req.Version, req.Confirmed = action, p.Version, true
			body, err = json.Marshal(req)
			check(err)
			do("POST", route, string(body), 200, nil)
		}
		add := func(day, amount string) int64 {
			t.Helper()
			do("POST", "/transactions", fmt.Sprintf(`{"account_id":%d,"transaction_date":%q,"amount":%q,"description":"sample"}`, card.ID, day, amount), 201, nil)
			var r model.Transaction
			check(db.Last(&r, "account_id=? AND user_id=? AND kind='flow'", card.ID, u.ID).Error)
			return r.ID
		}
		statement("2026-03-31", "-1000", "opening", nil)
		excluded := add("2026-04-30", "-5")
		statement("2026-04-30", "-1100", "adjustment", []int64{excluded})
		add("2026-05-08", "-45")
		statement("2026-05-31", "-1150", "match", nil)
		add("2026-06-01", "-20")
		var opening, adjustment model.Transaction
		check(db.First(&opening, "account_id=? AND kind='opening_balance'", card.ID).Error)
		check(db.First(&adjustment, "account_id=? AND kind='adjustment'", card.ID).Error)

		initial := balance(card)
		if initial != "-1170" {
			t.Fatal(initial)
		}
		data := func(amount string) string {
			return "Date,Description,Activity,Amount\n2026-03-01,Start,opening," + amount + "\n"
		}
		for _, tc := range []struct {
			amount, choice, wantAdj, wantCurrent string
			blocked                              bool
		}{
			{"-1060", "", "-100", "-1230", true},
			{"-1150", "related", "-100", "-1320", true},
			{"-950", "related", "-100", "-1120", true},
			{"-1100", "independent", "-100", "-1270", false},
			{"-1060", "independent", "-100", "-1230", false},
			{"-1060", "related", "-40", "-1170", false},
			{"-1100", "related", "0", "-1170", false},
		} {
			opts := service.ImportReview{}
			switch tc.choice {
			case "related":
				opts.Related = []int64{adjustment.ID}
			case "independent":
				opts.Independent = []int64{adjustment.ID}
			}
			send := func(commit bool) service.ImportResult {
				body, err := json.Marshal(opts)
				check(err)
				review = string(body)
				defer func() { review = "" }()
				return upload(card, "proof.csv", data(tc.amount), commit, nil)
			}
			preview := send(false)
			if len(preview.Changes) != 1 || balance(card) != initial {
				t.Fatalf("unexpected preview %+v", preview)
			}
			v := preview.Changes[0]
			if tc.blocked && v.Blocked == "" {
				t.Errorf("unproven offset should be blocked: %s -> %s, opening %s", v.Adjustments[0].Before, v.Adjustments[0].After, tc.amount)
				continue
			}
			if (v.Blocked != "") != tc.blocked || v.Proposed.String() != tc.wantCurrent || len(v.Adjustments) != 1 || v.Adjustments[0].After.String() != tc.wantAdj || len(v.Effects) != 4 {
				t.Fatalf("wrong effect %+v case %+v", v, tc)
			}
			opts.Version = preview.Version
			if tc.blocked {
				saved := send(true)
				check(db.First(&adjustment, adjustment.ID).Error)
				if saved.InsertedCount != 0 || balance(card) != initial || adjustment.Amount.String() != "-100" {
					t.Fatal("blocked preview changed the account or its original adjustment")
				}
				undo(card, *saved.JobID)
				continue
			}
			if tc.choice == "related" && tc.wantAdj == "-40" {
				// Force a failure after the opening update in the isolated transaction.
				check(db.Exec("ALTER TABLE transactions ADD CONSTRAINT fixture_fail_revision CHECK (id <> " + fmt.Sprint(adjustment.ID) + " OR amount <> -40)").Error)
				wantUpload = 500
				send(true)
				wantUpload = 200
				check(db.Exec("ALTER TABLE transactions DROP CONSTRAINT fixture_fail_revision").Error)
				if balance(card) != initial || send(false).Version != preview.Version {
					t.Fatal("failed group left partial postings or evidence")
				}
			}
			saved := send(true)
			if balance(card) != tc.wantCurrent {
				t.Fatal(balance(card))
			}
			check(db.First(&adjustment, adjustment.ID).Error)
			if adjustment.Amount.String() != tc.wantAdj {
				t.Fatal(adjustment)
			}
			if repeat := send(false); repeat.DuplicateCount != 1 || len(repeat.Changes) != 0 {
				t.Fatal(repeat)
			}
			undo(card, *saved.JobID)
			if balance(card) != initial {
				t.Fatal("undo", balance(card))
			}
			check(db.First(&adjustment, adjustment.ID).Error)
			if adjustment.Amount.String() != "-100" {
				t.Fatal(adjustment)
			}
		}
	}

	t.Run("manual_backfill", func(t *testing.T) {
		money := func(s string) decimal.Decimal { return decimal.RequireFromString(s) }
		acct := newAccount("checking", "1422.60")
		// Keep the existing synthetic opening/observation day pattern.
		check(db.Exec("UPDATE account_balance_observations SET as_of='2026-04-30' WHERE account_id=?", acct.ID).Error)
		check(db.Exec("UPDATE transactions SET transaction_date='2026-04-30' WHERE account_id=?", acct.ID).Error)
		var observation model.AccountBalanceObservation
		check(db.Where("account_id=? AND source='manual'", acct.ID).First(&observation).Error)
		wantOpening := func(day, amount string) {
			t.Helper()
			var opening model.Transaction
			check(db.First(&opening, "account_id=? AND kind=?", acct.ID, model.KindOpeningBalance).Error)
			if opening.TransactionDate.Format("2006-01-02") != day || !opening.Amount.Equal(money(amount)) {
				t.Fatalf("opening = %s on %s, want %s on %s", opening.Amount, opening.TransactionDate.Format("2006-01-02"), amount, day)
			}
		}
		wantBalance := func(want string) {
			t.Helper()
			if got := balance(acct); got != want {
				t.Fatalf("balance = %s, want %s", got, want)
			}
		}
		flows := func() []model.Transaction {
			t.Helper()
			var rows []model.Transaction
			check(db.Where("account_id=? AND kind=?", acct.ID, model.KindFlow).Order("id").Find(&rows).Error)
			return rows
		}
		wantObservation := func() {
			t.Helper()
			var current model.AccountBalanceObservation
			check(db.First(&current, observation.ID).Error)
			if current.ID != observation.ID || current.Source != "manual" || !current.AsOf.Equal(observation.AsOf) || !current.ObservedQuantity.Equal(observation.ObservedQuantity) {
				t.Fatalf("original manual observation changed: %+v -> %+v", observation, current)
			}
			var detail service.AccountResponse
			do("GET", path(acct), "", 200, &detail)
			if detail.LastObservedAt == nil || !detail.LastObservedAt.Equal(observation.AsOf) || detail.LastObservedSource == nil || *detail.LastObservedSource != "manual" || detail.LastObservedBalance == nil || !detail.LastObservedBalance.Equal(observation.ObservedQuantity) {
				t.Fatalf("account does not keep the original manual observation: %+v", detail)
			}
		}
		var adjustments int64
		check(db.Model(&model.Transaction{}).Where("account_id=? AND kind=?", acct.ID, model.KindAdjustment).Count(&adjustments).Error)
		if adjustments != 0 {
			t.Fatalf("adjustments = %d, want 0", adjustments)
		}
		if observation.ObservedQuantity.String() != "1422.6" || observation.AsOf.UTC().Format("2006-01-02") != "2026-04-30" {
			t.Fatalf("seed observation = %+v", observation)
		}
		wantBalance("1422.6")
		wantOpening("2026-04-30", "1422.60")
		wantObservation()

		early := "Date,Description,Amount\n2026-04-01,Salary,2400\n2026-04-05,Groceries,-68.40\n2026-04-10,Coffee,-4.50\n2026-04-10,Coffee,-4.50\n2026-04-20,Rent,-900\n"
		preview := upload(acct, "activity.csv", early, false, nil)
		if preview.NewCount != 5 || preview.DuplicateCount != 0 || preview.ErrorCount != 0 || preview.ReviewCount != 0 {
			t.Fatalf("preview = %+v", preview)
		}
		for _, row := range preview.Rows {
			if row.Status != service.ImportNew {
				t.Fatalf("early row was not ready to import: %+v", row)
			}
		}
		wantBalance("1422.6")
		wantOpening("2026-04-30", "1422.60")
		wantObservation()
		if rows := flows(); len(rows) != 0 {
			t.Fatalf("preview posted %d flows", len(rows))
		}

		review = fmt.Sprintf("{\"version\":%q}", preview.Version)
		committed := upload(acct, "activity.csv", early, true, nil)
		review = ""
		if committed.JobID == nil || committed.InsertedCount != 5 || committed.NewCount != 5 || committed.DuplicateCount != 0 || committed.ReviewCount != 0 {
			t.Fatalf("commit = %+v", committed)
		}
		wantBalance("1422.6")
		wantOpening("2026-04-01", "0")
		wantObservation()
		rows := flows()
		if len(rows) != 5 {
			t.Fatalf("posted %d flows, want 5", len(rows))
		}
		wantFlows := map[string]int{
			"2026-04-01|Salary|2400":     1,
			"2026-04-05|Groceries|-68.4": 1,
			"2026-04-10|Coffee|-4.5":     2,
			"2026-04-20|Rent|-900":       1,
		}
		gotFlows := map[string]int{}
		for _, row := range rows {
			desc := ""
			if row.Description != nil {
				desc = *row.Description
			}
			gotFlows[fmt.Sprintf("%s|%s|%s", row.TransactionDate.Format("2006-01-02"), desc, row.Amount)]++
		}
		if fmt.Sprint(gotFlows) != fmt.Sprint(wantFlows) {
			t.Fatalf("flows = %v, want %v", gotFlows, wantFlows)
		}

		replay := upload(acct, "other.csv", early, false, nil)
		if replay.NewCount != 0 || replay.DuplicateCount != 5 || replay.ErrorCount != 0 || replay.ReviewCount != 0 {
			t.Fatalf("replay = %+v", replay)
		}
		wantBalance("1422.6")
		if len(flows()) != 5 {
			t.Fatalf("replay changed flows: %d", len(flows()))
		}
		wantObservation()

		laterFile := "Date,Description,Amount\n2026-05-02,Later,-10\n"
		laterPreview := upload(acct, "later.csv", laterFile, false, nil)
		if laterPreview.NewCount != 1 || laterPreview.DuplicateCount != 0 || laterPreview.ErrorCount != 0 || laterPreview.ReviewCount != 0 {
			t.Fatalf("later preview = %+v", laterPreview)
		}
		wantBalance("1422.6")
		review = fmt.Sprintf("{\"version\":%q}", laterPreview.Version)
		later := upload(acct, "later.csv", laterFile, true, nil)
		review = ""
		if later.JobID == nil || later.InsertedCount != 1 {
			t.Fatalf("later commit = %+v", later)
		}
		wantBalance("1412.6")
		wantOpening("2026-04-01", "0")
		wantObservation()
		if len(flows()) != 6 {
			t.Fatalf("later flow missing: %d", len(flows()))
		}
		var history []service.ImportHistoryEntry
		do("GET", path(acct)+"/imports", "", 200, &history)
		if len(history) != 2 || history[0].JobID != *later.JobID || history[1].JobID != *committed.JobID || history[0].UndoneAt != nil || history[1].UndoneAt != nil {
			t.Fatalf("history before undo = %+v", history)
		}

		// Undo newest first, the order the history offers while both stand.
		undo(acct, *later.JobID)
		wantBalance("1422.6")
		wantOpening("2026-04-01", "0")
		wantObservation()
		if len(flows()) != 5 {
			t.Fatalf("undo later left %d flows, want 5", len(flows()))
		}
		history = nil
		do("GET", path(acct)+"/imports", "", 200, &history)
		if len(history) != 2 || history[0].JobID != *later.JobID || history[0].UndoneAt == nil || history[1].JobID != *committed.JobID || history[1].UndoneAt != nil {
			t.Fatalf("history after later undo = %+v", history)
		}

		undo(acct, *committed.JobID)
		wantBalance("1422.6")
		wantOpening("2026-04-30", "1422.60")
		wantObservation()
		if len(flows()) != 0 {
			t.Fatalf("undo backfill left %d flows", len(flows()))
		}
		history = nil
		do("GET", path(acct)+"/imports", "", 200, &history)
		if len(history) != 2 || history[0].UndoneAt == nil || history[1].UndoneAt == nil {
			t.Fatalf("history after both undos = %+v", history)
		}
	})
}
