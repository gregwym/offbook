package router_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

type cardCreditHarness struct {
	t       *testing.T
	db      *gorm.DB
	app     http.Handler
	user    model.User
	session *http.Cookie
}

func newCardCreditHarness(t *testing.T) *cardCreditHarness {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := openTestDB(t).Begin()
	t.Cleanup(func() { db.Rollback() })
	app := router.New(config.Config{SessionSecret: "synthetic-card-credit-session"}, db)
	hash, err := auth.HashPassword("synthetic-card-credit-fixture")
	if err != nil {
		t.Fatal(err)
	}
	u := model.User{
		Email:                  fmt.Sprintf("card-credit-%d@example.test", time.Now().UnixNano()),
		PasswordHash:           hash,
		LastScope:              model.ScopePersonal,
		DefaultScope:           model.ScopePersonal,
		PrimaryCurrencyAssetID: testutil.LookupUSDAssetID(t, db),
	}
	if err := db.Create(&u).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	h := &cardCreditHarness{t: t, db: db, app: app, user: u}
	rec := h.do("POST", "/auth/signin", fmt.Sprintf(`{"email":%q,"password":"synthetic-card-credit-fixture"}`, u.Email), 200, nil)
	h.session = rec.Result().Cookies()[0]
	return h
}

func (h *cardCreditHarness) do(method, path, body string, want int, out any) *httptest.ResponseRecorder {
	h.t.Helper()
	req := httptest.NewRequest(method, "/api/v1"+path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if h.session != nil {
		req.AddCookie(h.session)
	}
	rec := httptest.NewRecorder()
	h.app.ServeHTTP(rec, req)
	if rec.Code != want {
		h.t.Fatalf("%s %s status=%d want=%d: %s", method, path, rec.Code, want, rec.Body)
	}
	if out != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), &struct {
			Data any `json:"data"`
		}{out}); err != nil {
			h.t.Fatalf("decode %s %s: %v (%s)", method, path, err, rec.Body)
		}
	}
	return rec
}

func (h *cardCreditHarness) newAccount(name, kind, balance string) model.Account {
	h.t.Helper()
	var a model.Account
	h.do("POST", "/accounts", fmt.Sprintf(`{"name":%q,"account_type":%q,"currency":"USD","balance":%q,"institution_slug":"fixture"}`, name, kind, balance), 201, &a)
	// Move the manual opening behind this month's statement rows so the
	// preview/commit test does not create backfill adjustments.
	old := time.Now().UTC().AddDate(0, 0, -40).Format("2006-01-02 15:04:05+00")
	if err := h.db.Exec("UPDATE account_balance_observations SET as_of=? WHERE account_id=?", old, a.ID).Error; err != nil {
		h.t.Fatal(err)
	}
	if err := h.db.Exec("UPDATE transactions SET transaction_date=? WHERE account_id=? AND kind='opening_balance'", old, a.ID).Error; err != nil {
		h.t.Fatal(err)
	}
	return a
}

func (h *cardCreditHarness) uploadReq(a model.Account, file, data string, commit bool, review string, choices map[string]int64, rawChoices string) *httptest.ResponseRecorder {
	h.t.Helper()
	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	f, err := w.CreateFormFile("file", file)
	if err != nil {
		h.t.Fatal(err)
	}
	if _, err := f.Write([]byte(data)); err != nil {
		h.t.Fatal(err)
	}
	if err := w.WriteField("commit", fmt.Sprint(commit)); err != nil {
		h.t.Fatal(err)
	}
	if err := w.WriteField("review", review); err != nil {
		h.t.Fatal(err)
	}
	if choices != nil {
		raw, err := json.Marshal(choices)
		if err != nil {
			h.t.Fatal(err)
		}
		rawChoices = string(raw)
	}
	if rawChoices != "" {
		if err := w.WriteField("row_categories", rawChoices); err != nil {
			h.t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		h.t.Fatal(err)
	}
	req := httptest.NewRequest("POST", fmt.Sprintf("/api/v1/accounts/%d/transactions/import", a.ID), &body)
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.AddCookie(h.session)
	rec := httptest.NewRecorder()
	h.app.ServeHTTP(rec, req)
	return rec
}

func (h *cardCreditHarness) upload(a model.Account, file, data string, commit bool, review string, choices map[string]int64) service.ImportResult {
	h.t.Helper()
	rec := h.uploadReq(a, file, data, commit, review, choices, "")
	if rec.Code != http.StatusOK {
		h.t.Fatalf("import %s commit=%t status=%d: %s", file, commit, rec.Code, rec.Body)
	}
	var out struct {
		Data service.ImportResult `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		h.t.Fatalf("decode import result: %v (%s)", err, rec.Body)
	}
	return out.Data
}

func (h *cardCreditHarness) file(a model.Account, data string) service.ImportResult {
	h.t.Helper()
	preview := h.upload(a, "statement.csv", data, false, "", nil)
	review, _ := json.Marshal(map[string]any{"version": preview.Version})
	return h.upload(a, "statement.csv", data, true, string(review), nil)
}

func (h *cardCreditHarness) balance(a model.Account) decimal.Decimal {
	h.t.Helper()
	var r service.AccountResponse
	h.do("GET", fmt.Sprintf("/accounts/%d", a.ID), "", 200, &r)
	return r.Balance
}

func (h *cardCreditHarness) summary() service.DashboardSummary {
	h.t.Helper()
	var s service.DashboardSummary
	h.do("GET", "/dashboard/summary?period=current_month", "", 200, &s)
	return s
}

func (h *cardCreditHarness) household() (string, string) {
	h.t.Helper()
	rec := h.do("GET", "/dashboard/summary?scope=household&period=current_month", "", 200, nil)
	var out struct {
		Data struct {
			Income   string `json:"income"`
			Spending string `json:"spending"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		h.t.Fatalf("decode household: %v (%s)", err, rec.Body)
	}
	return out.Data.Income, out.Data.Spending
}

func (h *cardCreditHarness) undo(a model.Account, jobID int64) {
	h.t.Helper()
	var prev service.ImportHistoryEntry
	h.do("POST", fmt.Sprintf("/accounts/%d/imports/%d/undo", a.ID, jobID), `{"preview":true}`, 200, &prev)
	h.do("POST", fmt.Sprintf("/accounts/%d/imports/%d/undo", a.ID, jobID), fmt.Sprintf(`{"version":%q}`, prev.Version), 200, nil)
}

func (h *cardCreditHarness) category(slug string) int64 {
	h.t.Helper()
	var id int64
	if err := h.db.Raw("SELECT id FROM categories WHERE user_id IS NULL AND slug = ?", slug).Scan(&id).Error; err != nil || id == 0 {
		h.t.Fatalf("category %s: id=%d err=%v", slug, id, err)
	}
	return id
}

func (h *cardCreditHarness) shareHousehold(accounts ...model.Account) {
	h.t.Helper()
	hh := model.Household{Name: fmt.Sprintf("card-credit-%d", time.Now().UnixNano())}
	if err := h.db.Create(&hh).Error; err != nil {
		h.t.Fatal(err)
	}
	if err := h.db.Create(&model.HouseholdMember{HouseholdID: hh.ID, UserID: h.user.ID, Role: model.RoleOwner, JoinedAt: time.Now()}).Error; err != nil {
		h.t.Fatal(err)
	}
	for _, a := range accounts {
		if err := h.db.Create(&model.AccountShare{HouseholdID: hh.ID, AccountID: a.ID, Visibility: model.VisibilityBalanceAndTxns}).Error; err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *cardCreditHarness) rowByLine(res service.ImportResult, line int) service.ImportRowResult {
	h.t.Helper()
	for _, r := range res.Rows {
		if r.Line == line {
			return r
		}
	}
	h.t.Fatalf("line %d missing from %+v", line, res.Rows)
	return service.ImportRowResult{}
}

func (h *cardCreditHarness) flows(a model.Account) []model.Transaction {
	h.t.Helper()
	var rows []model.Transaction
	if err := h.db.Where("account_id = ? AND kind = ?", a.ID, model.KindFlow).Order("id").Find(&rows).Error; err != nil {
		h.t.Fatal(err)
	}
	return rows
}

func decimalEqual(t *testing.T, got, want string) {
	t.Helper()
	g, err := decimal.NewFromString(got)
	if err != nil {
		t.Fatalf("parse %q: %v", got, err)
	}
	if !g.Equal(decimal.RequireFromString(want)) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestCardCreditImport(t *testing.T) {
	month := time.Now().UTC().Format("2006-01")
	dayA, dayB := month+"-05", month+"-06"

	t.Run("original", func(t *testing.T) {
		h := newCardCreditHarness(t)
		bank := h.newAccount("Checking", "checking", "0")
		card := h.newAccount("Visa", "credit_card", "0")
		h.shareHousehold(bank, card)

		salary := "Date,Description,Amount\n" + dayA + ",Salary,2400\n"
		savedBank := h.file(bank, salary)
		if savedBank.InsertedCount != 1 {
			t.Fatalf("salary insert = %+v", savedBank)
		}
		var transfers int64
		if err := h.db.Model(&model.Category{}).Where("slug = ? AND user_id IS NULL", "transfer").Count(&transfers).Error; err != nil || transfers != 1 {
			t.Fatalf("transfer category count=%d err=%v", transfers, err)
		}
		transfer := h.category("transfer")
		shopping := h.category("shopping")

		cardCSV := "Date,Description,Amount\n" +
			dayB + ",Coffee,-4.50\n" +
			dayB + ",Shop refund,20\n" +
			dayB + ",Payment received,500\n"
		beforeBalance := h.balance(card)
		preview := h.upload(card, "card.csv", cardCSV, false, "", nil)
		if preview.NewCount != 3 || preview.DuplicateCount != 0 || preview.ErrorCount != 0 || preview.InsertedCount != 0 || preview.RowSum != "515.5" {
			t.Fatalf("preview = %+v", preview)
		}
		if len(h.flows(card)) != 0 || !h.balance(card).Equal(beforeBalance) {
			t.Fatalf("preview changed card: balance %s flows %d", h.balance(card), len(h.flows(card)))
		}
		coffee, refund, payment := h.rowByLine(preview, 2), h.rowByLine(preview, 3), h.rowByLine(preview, 4)
		if coffee.CardCredit != nil {
			t.Fatalf("coffee preview = %+v", coffee.CardCredit)
		}
		for _, row := range []service.ImportRowResult{refund, payment} {
			if row.CardCredit == nil || !row.CardCredit.NeedsCategory || row.CardCredit.CategoryID != nil || !strings.Contains(row.CardCredit.Detail, "Not counted until") {
				t.Fatalf("%s preview = %+v", row.Description, row.CardCredit)
			}
		}

		// The choices are previewed and then committed.
		choices := map[string]int64{refund.CardCredit.RowKey: shopping, payment.CardCredit.RowKey: transfer}
		selected := h.upload(card, "card.csv", cardCSV, false, "", choices)
		if selected.Version != preview.Version {
			t.Fatalf("selection changed preview version: %q -> %q", preview.Version, selected.Version)
		}
		selectedRefund := h.rowByLine(selected, 3)
		if c := selectedRefund.CardCredit; c == nil || c.NeedsCategory || c.CategoryID == nil || *c.CategoryID != shopping || !strings.Contains(c.Detail, "reduces spending in Shopping") {
			t.Fatalf("selected refund preview = %+v", c)
		}
		if len(h.flows(card)) != 0 || !h.balance(card).Equal(beforeBalance) {
			t.Fatalf("selected preview wrote rows")
		}
		review, _ := json.Marshal(map[string]any{"version": selected.Version})
		committedRec := h.uploadReq(card, "card.csv", cardCSV, true, string(review), choices, "")
		if committedRec.Code != http.StatusOK {
			t.Fatalf("commit status=%d body=%s", committedRec.Code, committedRec.Body)
		}
		var committedWrap struct {
			Data service.ImportResult `json:"data"`
		}
		if err := json.Unmarshal(committedRec.Body.Bytes(), &committedWrap); err != nil {
			t.Fatal(err)
		}
		committed := committedWrap.Data
		if committed.InsertedCount != 3 || committed.NewCount != 3 || committed.JobID == nil || committed.RowSum != "515.5" {
			t.Fatalf("commit = %+v", committed)
		}
		stored := h.flows(card)
		if len(stored) != 3 {
			t.Fatalf("stored flows = %d, want 3", len(stored))
		}
		byDesc := map[string]model.Transaction{}
		signedSum := decimal.Zero
		for _, r := range stored {
			byDesc[*r.Description] = r
			signedSum = signedSum.Add(r.Amount)
		}
		if !signedSum.Equal(decimal.RequireFromString("515.50")) {
			t.Fatalf("signed sum = %s, want 515.50", signedSum)
		}
		if r := byDesc["Coffee"]; !r.Amount.Equal(decimal.RequireFromString("-4.50")) || r.CategoryID != nil {
			t.Fatalf("coffee stored = %+v", r)
		}
		if r := byDesc["Shop refund"]; !r.Amount.Equal(decimal.RequireFromString("20")) || r.CategoryID == nil || *r.CategoryID != shopping || r.CategorizationMethod == nil || *r.CategorizationMethod != "manual" {
			t.Fatalf("refund stored = %+v", r)
		}
		if r := byDesc["Payment received"]; !r.Amount.Equal(decimal.RequireFromString("500")) || r.CategoryID == nil || *r.CategoryID != transfer || r.CategorizationMethod == nil || *r.CategorizationMethod != "manual" || r.TransferPairID != nil {
			t.Fatalf("payment stored = %+v", r)
		}
		if got := h.balance(card); !got.Equal(decimal.RequireFromString("515.5")) {
			t.Fatalf("card balance = %s, want signed sum 515.5", got)
		}
		if !h.balance(card).Equal(signedSum) {
			t.Fatalf("card balance %s != signed row sum %s", h.balance(card), signedSum)
		}

		// Personal and shared household reports both agree.
		personal := h.summary()
		decimalEqual(t, personal.Income, "2400")
		decimalEqual(t, personal.Spending, "-15.5")
		hhIncome, hhSpending := h.household()
		decimalEqual(t, hhIncome, "2400")
		decimalEqual(t, hhSpending, "-15.5")

		// Re-upload has no new rows and does not ask for a refund category again.
		replay := h.upload(card, "card.csv", cardCSV, false, "", nil)
		if replay.NewCount != 0 || replay.DuplicateCount != 3 || replay.InsertedCount != 0 {
			t.Fatalf("replay preview = %+v", replay)
		}
		for _, r := range replay.Rows {
			if r.CardCredit != nil || r.Status != service.ImportDuplicate {
				t.Fatalf("duplicate row got credit/selection info: %+v", r)
			}
		}
		replayReview, _ := json.Marshal(map[string]any{"version": replay.Version})
		replayCommitted := h.upload(card, "card.csv", cardCSV, true, string(replayReview), nil)
		if replayCommitted.InsertedCount != 0 || replayCommitted.DuplicateCount != 3 || len(h.flows(card)) != 3 {
			t.Fatalf("replay commit = %+v flows=%d", replayCommitted, len(h.flows(card)))
		}

		// Undo restores the empty card (salary stays on checking).
		h.undo(card, *committed.JobID)
		if len(h.flows(card)) != 0 || !h.balance(card).Equal(beforeBalance) {
			t.Fatalf("undo left card balance=%s flows=%d", h.balance(card), len(h.flows(card)))
		}
		afterUndo := h.summary()
		decimalEqual(t, afterUndo.Income, "2400")
		decimalEqual(t, afterUndo.Spending, "0")
	})

	// Nobody knows yet whether these are repayments, refunds or rewards, so
	// they reach the balance and nothing else.
	for _, kind := range []string{"credit_card", "loan"} {
		t.Run("uncategorized "+kind, func(t *testing.T) {
			h := newCardCreditHarness(t)
			card := h.newAccount("Owed", kind, "0")
			h.file(card, "Date,Description,Amount\n"+dayB+",Cashback,5\n"+dayB+",Payment,9\n"+dayB+",Coffee,-4\n")
			personal := h.summary()
			decimalEqual(t, personal.Income, "0")
			decimalEqual(t, personal.Spending, "4")
			if got := h.balance(card); !got.Equal(decimal.NewFromInt(10)) {
				t.Fatalf("balance = %s, want 10", got)
			}
			for _, r := range h.flows(card) {
				if *r.Description == "Cashback" {
					h.do("PATCH", fmt.Sprintf("/transactions/%d", r.ID), fmt.Sprintf(`{"category_id":%d}`, h.category("income")), 200, nil)
				}
			}
			decimalEqual(t, h.summary().Income, "5")
		})
	}

	t.Run("scope", func(t *testing.T) {
		h := newCardCreditHarness(t)
		shopping := h.category("shopping")

		card := h.newAccount("Visa", "credit_card", "0")
		one := "Date,Description,Amount\n" + dayB + ",Shop refund,20\n"
		preview := h.upload(card, "one.csv", one, false, "", nil)
		refund := h.rowByLine(preview, 2)
		if refund.CardCredit == nil || refund.CardCredit.RowKey == "" {
			t.Fatalf("refund preview = %+v", refund)
		}

		// A shared category created earlier by another account is selectable,
		// while an unknown id is rejected without writing.
		foreign := model.User{Email: fmt.Sprintf("foreign-cat-%d@example.test", time.Now().UnixNano()), PasswordHash: "x", LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal}
		if err := h.db.Create(&foreign).Error; err != nil {
			t.Fatal(err)
		}
		slug := fmt.Sprintf("foreign-%d", time.Now().UnixNano())
		foreignCat := model.Category{UserID: &foreign.ID, Name: "Foreign category", Slug: slug}
		if err := h.db.Create(&foreignCat).Error; err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.db.Unscoped().Delete(&model.Category{}, foreignCat.ID) })
		review, _ := json.Marshal(map[string]any{"version": preview.Version})
		missingRec := h.uploadReq(card, "one.csv", one, true, string(review), map[string]int64{refund.CardCredit.RowKey: 987654321}, "")
		if missingRec.Code != http.StatusBadRequest || !strings.Contains(missingRec.Body.String(), "INVALID_CATEGORY") {
			t.Fatalf("missing category status=%d body=%s", missingRec.Code, missingRec.Body)
		}
		if len(h.flows(card)) != 0 {
			t.Fatalf("invalid category selection wrote rows")
		}
		sharedChoices := map[string]int64{refund.CardCredit.RowKey: foreignCat.ID}
		if rec := h.uploadReq(card, "one.csv", one, true, string(review), sharedChoices, ""); rec.Code != http.StatusOK {
			t.Fatalf("shared category status=%d body=%s", rec.Code, rec.Body)
		}
		stored := h.flows(card)
		if len(stored) != 1 || stored[0].CategoryID == nil || *stored[0].CategoryID != foreignCat.ID {
			t.Fatalf("shared category stored = %+v", stored)
		}

		// A selection for an already-duplicate row is rejected.
		repeat := h.upload(card, "one.csv", one, false, "", nil)
		if repeat.DuplicateCount != 1 || repeat.NewCount != 0 {
			t.Fatalf("repeat preview = %+v", repeat)
		}
		repeatReview, _ := json.Marshal(map[string]any{"version": repeat.Version})
		dupRec := h.uploadReq(card, "one.csv", one, true, string(repeatReview), map[string]int64{refund.CardCredit.RowKey: shopping}, "")
		if dupRec.Code != http.StatusConflict || !strings.Contains(dupRec.Body.String(), "REVIEW_CHANGED") {
			t.Fatalf("duplicate selection status=%d body=%s", dupRec.Code, dupRec.Body)
		}
		if len(h.flows(card)) != 1 {
			t.Fatalf("duplicate selection changed rows: %d", len(h.flows(card)))
		}
	})

	t.Run("stale", func(t *testing.T) {
		h := newCardCreditHarness(t)
		card := h.newAccount("Visa", "credit_card", "0")
		shopping := h.category("shopping")
		original := "Date,Description,Amount\n" + dayB + ",Shop refund,20\n"
		preview := h.upload(card, "a.csv", original, false, "", nil)
		refund := h.rowByLine(preview, 2)
		if refund.CardCredit == nil {
			t.Fatalf("preview = %+v", refund)
		}
		// Malformed row_categories JSON is a request error, not a write.
		bad := h.uploadReq(card, "a.csv", original, false, "", nil, "{not-json")
		if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "INVALID_REQUEST") {
			t.Fatalf("malformed choices status=%d body=%s", bad.Code, bad.Body)
		}

		// Same line position, different amount: the old row key is stale.
		changed := "Date,Description,Amount\n" + dayB + ",Shop refund,21\n"
		changedPreview := h.upload(card, "a.csv", changed, false, "", nil)
		changedKey := h.rowByLine(changedPreview, 2).CardCredit.RowKey
		if changedKey == refund.CardCredit.RowKey {
			t.Fatalf("row key did not change with the amount")
		}
		review, _ := json.Marshal(map[string]any{"version": changedPreview.Version})
		mismatch := h.uploadReq(card, "a.csv", changed, true, string(review), map[string]int64{refund.CardCredit.RowKey: shopping}, "")
		if mismatch.Code != http.StatusConflict || !strings.Contains(mismatch.Body.String(), "REVIEW_CHANGED") {
			t.Fatalf("stale key status=%d body=%s", mismatch.Code, mismatch.Body)
		}
		// An old preview version cannot commit the changed file.
		staleVersion := h.uploadReq(card, "a.csv", changed, true, string(mustJSON(t, map[string]any{"version": preview.Version})), map[string]int64{changedKey: shopping}, "")
		if staleVersion.Code != http.StatusConflict || !strings.Contains(staleVersion.Body.String(), "REVIEW_CHANGED") {
			t.Fatalf("stale version status=%d body=%s", staleVersion.Code, staleVersion.Body)
		}
		validReview, _ := json.Marshal(map[string]any{"version": changedPreview.Version})
		if len(h.flows(card)) != 0 {
			t.Fatalf("stale/mismatched requests wrote %d rows", len(h.flows(card)))
		}
		// Selecting on the changed row with its current key succeeds.
		if rec := h.uploadReq(card, "a.csv", changed, true, string(validReview), map[string]int64{changedKey: shopping}, ""); rec.Code != http.StatusOK {
			t.Fatalf("current key commit status=%d body=%s", rec.Code, rec.Body)
		}
	})

	t.Run("staged_job_http", func(t *testing.T) {
		h := newCardCreditHarness(t)
		card := h.newAccount("Visa", "credit_card", "0")
		shopping := h.category("shopping")
		ext := ingestion.Extraction{Source: "pdf", Rows: []ingestion.ParsedRow{
			ingestion.NewRow(1, dayB, "20", "Shop refund", 1),
			ingestion.NewRow(2, dayB, "500", "Payment received", 1),
		}}
		staged, err := json.Marshal(&ext)
		if err != nil {
			t.Fatal(err)
		}
		extractor, provider := "ai", "fixture"
		total := len(ext.Rows)
		job := model.IngestionJob{UserID: h.user.ID, Source: "pdf", Extractor: &extractor, Provider: &provider, AccountID: &card.ID, Status: "extracted", DispatchState: "received", RowsTotal: &total, Extraction: staged}
		if err := h.db.Create(&job).Error; err != nil {
			t.Fatalf("seed staged job: %v", err)
		}
		commitPath := fmt.Sprintf("/transactions/import/jobs/%d/commit", job.ID)
		var preview service.ImportResult
		h.do("POST", commitPath, `{"preview":true}`, 200, &preview)
		if preview.NewCount != 2 {
			t.Fatalf("staged preview = %+v", preview)
		}
		refund := h.rowByLine(preview, 1)
		if refund.CardCredit == nil || !refund.CardCredit.NeedsCategory {
			t.Fatalf("staged refund preview = %+v", refund.CardCredit)
		}
		// Handler JSON path: choices travel beside review fields, not inside ImportReview.
		body := fmt.Sprintf(`{"version":%q,"row_categories":{%q:%d}}`, preview.Version, refund.CardCredit.RowKey, shopping)
		var committed service.ImportResult
		h.do("POST", commitPath, body, 200, &committed)
		if committed.InsertedCount != 2 {
			t.Fatalf("staged commit = %+v", committed)
		}
		stored := h.flows(card)
		if len(stored) != 2 || stored[0].CategoryID == nil || *stored[0].CategoryID != shopping || stored[1].CategoryID != nil {
			t.Fatalf("staged stored = %+v", stored)
		}
		var storedJob model.IngestionJob
		if err := h.db.First(&storedJob, job.ID).Error; err != nil {
			t.Fatal(err)
		}
		for _, blob := range []string{string(storedJob.Extraction), string(storedJob.Reconciliation)} {
			if strings.Contains(blob, "row_categories") || strings.Contains(blob, refund.CardCredit.RowKey) {
				t.Fatalf("staged choice leaked into stored job: %s", blob)
			}
		}
	})
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
