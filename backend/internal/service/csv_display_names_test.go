package service_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/config"
	"github.com/gregwym/offbook/backend/internal/mcpserver"
	"github.com/gregwym/offbook/backend/internal/merchant"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/router"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

type csvLedgerFields struct {
	Description          *string
	DescriptionClean     *string
	MerchantName         *string
	Amount               string
	CategoryID           *int64
	CategorizationMethod *string
	Source               string
	Kind                 string
	TransferPairID       *int64
	Tags                 model.Tags
	HiddenAt             *time.Time
}

func captureCSVLedger(t *testing.T, g *gorm.DB, uid int64) map[int64]csvLedgerFields {
	t.Helper()
	var rows []model.Transaction
	if err := g.Where("user_id = ? AND deleted_at IS NULL", uid).Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	out := map[int64]csvLedgerFields{}
	for _, r := range rows {
		out[r.ID] = csvLedgerFields{
			Description: r.Description, DescriptionClean: r.DescriptionClean, MerchantName: r.MerchantName,
			Amount: r.Amount.String(), CategoryID: r.CategoryID, CategorizationMethod: r.CategorizationMethod,
			Source: r.Source, Kind: r.Kind, TransferPairID: r.TransferPairID, Tags: r.Tags, HiddenAt: r.HiddenAt,
		}
	}
	return out
}

func balanceFacts(t *testing.T, g *gorm.DB, svc *service.TransactionService, accounts repository.AccountRepository, uid, accountID int64) (string, string, string) {
	t.Helper()
	ctx := context.Background()
	acct, err := accounts.GetByID(ctx, uid, accountID)
	if err != nil {
		t.Fatal(err)
	}
	fold, err := repository.NewTransactionRepository(g).FoldQuantity(ctx, uid, accountID, acct.PrimaryQuoteAssetID)
	if err != nil {
		t.Fatal(err)
	}
	var pos struct{ Quantity string }
	if err := g.Raw(`SELECT COALESCE(quantity, 0)::text AS quantity FROM positions WHERE user_id = ? AND account_id = ? AND asset_id = ?`,
		uid, accountID, acct.PrimaryQuoteAssetID).Scan(&pos).Error; err != nil {
		t.Fatal(err)
	}
	recon := service.NewReconciliationService(repository.NewTransactionRepository(g), repository.NewBalanceObservationRepository(g), accounts, 0.01).WithDB(g)
	report, err := recon.Report(ctx, uid, accountID)
	if err != nil {
		t.Fatal(err)
	}
	report.AsOf = time.Time{}
	raw, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	return fold.String(), pos.Quantity, string(raw)
}

func TestCSVDisplayNamesPreserveLedger(t *testing.T) {
	svc, userID, accountID, g := newImportSvc(t)
	ctx := context.Background()
	csv := "Date,Description,Amount\n" +
		"2026-05-01,ONLINE TRANSFER TO SAVINGS 123456789 REF 873412 INTERNET BANKING,-500.00\n" +
		"2026-05-02,DEPOSIT FROM NORTHWIND PAYROLL TRACE 789654,2000.00\n" +
		"2026-05-03,INTEREST PAID FROM 01/01/2026 TO 01/31/2026,1.25\n" +
		"2026-05-04,CARD TRANSFER 555000001,-40.00\n" +
		"2026-05-04,CARD TRANSFER 555000002,40.00\n"
	first, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, csvDoc("may.csv", csv), mustExtract(t, csv), true, nil)
	if err != nil || first.JobID == nil || first.InsertedCount != 5 {
		t.Fatalf("import: %+v, %v", first, err)
	}
	// Entries of other sources with a similar shape.
	for _, src := range []string{"manual", "plaid", "pdf"} {
		desc := src + " CARD PAYMENT OTHER SOURCE 999001"
		if _, err := svc.Create(ctx, userID, service.CreateTransactionInput{
			AccountID: accountID, Amount: decimal.RequireFromString("-12.34"), Description: &desc, TransactionDate: time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC), Source: src,
		}); err != nil {
			t.Fatalf("create %s: %v", src, err)
		}
	}

	allRows := func() []model.Transaction {
		var rows []model.Transaction
		if err := g.Where("user_id = ? AND deleted_at IS NULL", userID).Order("id").Find(&rows).Error; err != nil {
			t.Fatal(err)
		}
		return rows
	}
	byDesc := func(part string) model.Transaction {
		for _, r := range allRows() {
			if r.Description != nil && strings.Contains(*r.Description, part) {
				return r
			}
		}
		t.Fatalf("no transaction containing %q", part)
		return model.Transaction{}
	}
	// Historical classification already on an older CSV row stays as it is.
	var cat model.Category
	if err := g.Order("id").First(&cat).Error; err != nil {
		t.Fatal(err)
	}
	histDesc := "OLD CSV DEPOSIT FROM NORTHWIND PAYROLL TRACE 111222"
	hist, err := svc.Create(ctx, userID, service.CreateTransactionInput{
		AccountID: accountID, Amount: decimal.RequireFromString("100.00"), Description: &histDesc,
		TransactionDate: time.Date(2025, 1, 9, 0, 0, 0, 0, time.UTC), Source: "csv", CategoryID: &cat.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	histID := hist.ID

	accountsRepo := repository.NewAccountRepository(g)
	ledgerBefore := captureCSVLedger(t, g, userID)
	balanceBefore, posBefore, reconBefore := balanceFacts(t, g, svc, accountsRepo, userID, accountID)

	// Recompute the cache and add the names the model would have answered.
	if _, err := repository.EnsureCSVDisplayNames(ctx, g); err != nil {
		t.Fatal(err)
	}
	txRepo := repository.NewTransactionRepository(g)
	assign := func(part, name string) int64 {
		tx := byDesc(part)
		if tx.Source != "csv" {
			t.Fatalf("%q is not csv", part)
		}
		key := merchant.CSVDisplayKey(*tx.Description, tx.Amount.IsNegative())
		if err := repository.SaveCSVDisplayName(ctx, g, userID, key, name); err != nil {
			t.Fatal(err)
		}
		return tx.ID
	}
	onlineID := assign("123456789", "Savings transfer")
	payrollID := assign("789654", "Payroll from Northwind")
	interestID := assign("01/31/2026", "Interest paid")
	transferOutID := assign("555000001", "Transfer out")
	transferInID := assign("555000002", "Transfer in")
	histNameID := assign("OLD CSV DEPOSIT", "Historical payroll")
	if histNameID != histID {
		t.Fatalf("historical id mismatch")
	}

	// Raw ledger fields, classification, balances, positions and
	// reconciliation are untouched by the cache.
	if after := captureCSVLedger(t, g, userID); !reflect.DeepEqual(ledgerBefore, after) {
		t.Errorf("ledger fields changed:\nbefore %+v\nafter  %+v", ledgerBefore, after)
	}
	balanceAfter, posAfter, reconAfter := balanceFacts(t, g, svc, accountsRepo, userID, accountID)
	if balanceAfter != balanceBefore || posAfter != posBefore || reconAfter != reconBefore {
		t.Errorf("ledger facts changed: balance %s->%s pos %s->%s recon equal=%v",
			balanceBefore, balanceAfter, posBefore, posAfter, reconAfter == reconBefore)
	}

	// Every bank text gets a name. What was typed by hand stays as it is.
	for src, want := range map[string]string{"manual": "", "plaid": "plaid CARD PAYMENT OTHER SOURCE", "pdf": "pdf CARD PAYMENT OTHER SOURCE"} {
		tx := byDesc(src + " CARD PAYMENT")
		var names []string
		if err := g.Model(&model.CSVDisplayName{}).Where("user_id = ? AND transaction_id = ?", userID, tx.ID).Pluck("display_name", &names).Error; err != nil || strings.Join(names, "|") != want {
			t.Errorf("%s row is called %q, want %q: %v", src, names, want, err)
		}
	}

	list := func(f repository.TransactionFilter) ([]model.Transaction, int64) {
		rows, total, err := svc.List(ctx, userID, f)
		if err != nil {
			t.Fatalf("list %+v: %v", f, err)
		}
		return rows, total
	}
	nameOf := func(id int64) string {
		row, err := svc.Get(ctx, userID, id)
		if err != nil {
			t.Fatalf("get %d: %v", id, err)
		}
		if row.CSVDisplayName == nil {
			return ""
		}
		return *row.CSVDisplayName
	}
	for id, want := range map[int64]string{
		onlineID: "Savings transfer", payrollID: "Payroll from Northwind", interestID: "Interest paid",
		transferOutID: "Transfer out", transferInID: "Transfer in", histID: "Historical payroll",
	} {
		if got := nameOf(id); got != want {
			t.Errorf("name %d = %q, want %q", id, got, want)
		}
	}
	histAfter, err := svc.Get(ctx, userID, histID)
	if err != nil {
		t.Fatal(err)
	}
	if histAfter.CategoryID == nil || *histAfter.CategoryID != cat.ID || histAfter.CategorizationMethod == nil || *histAfter.CategorizationMethod != "manual" {
		t.Errorf("historical classification changed: cat=%v method=%v", histAfter.CategoryID, histAfter.CategorizationMethod)
	}

	// Search by raw description and by the new name, including pagination.
	rawHits, rawTotal := list(repository.TransactionFilter{Search: "873412", Limit: 10})
	if rawTotal != 1 || rawHits[0].ID != onlineID || rawHits[0].CSVDisplayName == nil || *rawHits[0].CSVDisplayName != "Savings transfer" {
		t.Errorf("raw search: total=%d hits=%+v", rawTotal, rawHits)
	}
	nameHits, nameTotal := list(repository.TransactionFilter{Search: "savings transfer", Limit: 10})
	if nameTotal != 1 || nameHits[0].ID != onlineID {
		t.Errorf("new-name search: total=%d hits=%+v", nameTotal, nameHits)
	}
	payHits, payTotal := list(repository.TransactionFilter{Search: "Payroll from Northwind", Limit: 10})
	if payTotal != 1 || payHits[0].ID != payrollID || payHits[0].Description == nil || !strings.Contains(*payHits[0].Description, "789654") {
		t.Errorf("payroll search: total=%d hits=%+v", payTotal, payHits)
	}
	page1, total1 := list(repository.TransactionFilter{Limit: 3, Offset: 0})
	page2, total2 := list(repository.TransactionFilter{Limit: 3, Offset: 3})
	page3, total3 := list(repository.TransactionFilter{Limit: 3, Offset: 6})
	totalRows := int64(len(allRows()))
	if total1 != total2 || total2 != total3 || total1 != totalRows || len(page1) != 3 || len(page2) != 3 || len(page3) != int(totalRows)-6 {
		t.Errorf("pagination changed: total=%d/%d/%d/%d page sizes=%d,%d,%d", total1, total2, total3, totalRows, len(page1), len(page2), len(page3))
	}
	seen := map[int64]bool{}
	for _, r := range append(append(page1, page2...), page3...) {
		if seen[r.ID] {
			t.Errorf("duplicate row %d across pages", r.ID)
		}
		seen[r.ID] = true
	}

	// Dedup: importing the same file again changes nothing.
	again, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, csvDoc("may.csv", csv), mustExtract(t, csv), true, nil)
	if err != nil || again.InsertedCount != 0 || again.DuplicateCount != 5 {
		t.Fatalf("reimport duplicate: %+v, %v", again, err)
	}
	if got := captureCSVLedger(t, g, userID); !reflect.DeepEqual(ledgerBefore, got) {
		t.Errorf("dedup changed ledger rows")
	}

	// Undo the import and import the same file again. Names are readable
	// again, and the ledger comes back with the same amounts and balance.
	if _, err := svc.UndoImport(ctx, userID, *first.JobID); err != nil {
		t.Fatalf("undo import: %v", err)
	}
	var removed int64
	if err := g.Model(&model.Transaction{}).Where("user_id = ? AND import_job_id = ? AND deleted_at IS NULL", userID, *first.JobID).Count(&removed).Error; err != nil || removed != 0 {
		t.Fatalf("imported rows live after undo: %d %v", removed, err)
	}
	var csvLive int64
	if err := g.Model(&model.Transaction{}).Where("user_id = ? AND source = 'csv' AND deleted_at IS NULL", userID).Count(&csvLive).Error; err != nil || csvLive != 1 {
		t.Fatalf("only the older historical CSV row should remain: %d %v", csvLive, err)
	}
	reimport, err := statementfile.Import(ctx, svc, service.ImportReview{}, userID, accountID, csvDoc("may.csv", csv), mustExtract(t, csv), true, nil)
	if err != nil || reimport.InsertedCount != 5 || reimport.JobID == nil {
		t.Fatalf("reimport after undo: %+v, %v", reimport, err)
	}
	// Search before any background pass materializes the re-imported rows
	// and reuses the template answer they already display.
	rowsAgain, totalAgain := list(repository.TransactionFilter{Search: "Savings transfer", Limit: 10})
	if totalAgain != 1 || len(rowsAgain) != 1 || rowsAgain[0].CSVDisplayName == nil || *rowsAgain[0].CSVDisplayName != "Savings transfer" {
		t.Errorf("reimported display name not searchable before background cache: total=%d rows=%+v", totalAgain, rowsAgain)
	}
	rawAgain, rawTotalAgain := list(repository.TransactionFilter{Search: "ONLINE TRANSFER TO SAVINGS", Limit: 10})
	if rawTotalAgain != 1 || len(rawAgain) != 1 || rawAgain[0].CSVDisplayName == nil || *rawAgain[0].CSVDisplayName == "" {
		t.Errorf("reimported raw description search: total=%d rows=%+v", rawTotalAgain, rawAgain)
	}
	restoredPayroll := byDesc("789654")
	if got := nameOf(restoredPayroll.ID); got != "Payroll from Northwind" {
		t.Errorf("cached template was not reused after reimport: %q", got)
	}
	// The reimported rows carry the same raw CSV fields and balance.
	onlineNow := byDesc("ONLINE TRANSFER TO SAVINGS")
	if onlineNow.Description == nil || *onlineNow.Description != "ONLINE TRANSFER TO SAVINGS 123456789 REF 873412 INTERNET BANKING" {
		t.Errorf("raw description changed after reimport")
	}
	balanceNow, posNow, _ := balanceFacts(t, g, svc, accountsRepo, userID, accountID)
	if balanceNow != balanceBefore || posNow != posBefore {
		t.Errorf("balance after reimport = %s/%s, want %s/%s", balanceNow, posNow, balanceBefore, posBefore)
	}
	onlineID = byDesc("123456789").ID
	payrollID = byDesc("789654").ID
	interestID = byDesc("01/31/2026").ID
	transferOutID = byDesc("555000001").ID
	transferInID = byDesc("555000002").ID
	if nameOf(transferOutID) != "Transfer out" || nameOf(transferInID) != "Transfer in" {
		t.Errorf("opposite directions collapsed after reimport: %q / %q", nameOf(transferOutID), nameOf(transferInID))
	}

	// User rename wins for display; clearing it returns to the CSV name.
	renamed, err := svc.Update(ctx, userID, payrollID, service.UpdateTransactionInput{MerchantName: new("My Salary")})
	if err != nil {
		t.Fatalf("rename merchant: %v", err)
	}
	if renamed.MerchantName == nil || *renamed.MerchantName != "My Salary" || renamed.CSVDisplayName == nil || *renamed.CSVDisplayName != "Payroll from Northwind" {
		t.Errorf("rename response: merchant=%v csv=%v", renamed.MerchantName, renamed.CSVDisplayName)
	}
	if hits, total := list(repository.TransactionFilter{Search: "My Salary", Limit: 10}); total != 1 || hits[0].ID != payrollID {
		t.Errorf("search user merchant: total=%d", total)
	}
	cleared, err := svc.Update(ctx, userID, payrollID, service.UpdateTransactionInput{MerchantName: new("   ")})
	if err != nil {
		t.Fatalf("clear merchant: %v", err)
	}
	if cleared.MerchantName != nil || cleared.CSVDisplayName == nil || *cleared.CSVDisplayName != "Payroll from Northwind" {
		t.Errorf("clear response: merchant=%v csv=%v", cleared.MerchantName, cleared.CSVDisplayName)
	}

	// A rule rename is an explicit merchant field and leaves the CSV name
	// and raw description in place.
	rules := service.NewCategorizationRuleService(repository.NewCategorizationRuleRepository(g), repository.NewCategoryRepository(g)).
		WithBulkApply(txRepo, g).WithAccounts(accountsRepo)
	rename := "Rule Interest"
	rule, err := rules.Create(ctx, userID, service.CreateRuleInput{
		Pattern: "INTEREST PAID", MatchType: "contains", CategoryID: &cat.ID, Priority: 5, RenameMerchant: &rename,
	})
	if err != nil {
		t.Fatalf("create rule: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.CategorizationRule{}, rule.ID) })
	if _, err := rules.Apply(ctx, userID, ""); err != nil {
		t.Fatalf("apply rule: %v", err)
	}
	interest, err := svc.Get(ctx, userID, interestID)
	if err != nil {
		t.Fatal(err)
	}
	if interest.MerchantName == nil || *interest.MerchantName != "Rule Interest" || interest.CSVDisplayName == nil || *interest.CSVDisplayName != "Interest paid" {
		t.Errorf("rule rename: merchant=%v csv=%v", interest.MerchantName, interest.CSVDisplayName)
	}
	if interest.Description == nil || *interest.Description != "INTEREST PAID FROM 01/01/2026 TO 01/31/2026" {
		t.Errorf("rule raw description changed: %v", interest.Description)
	}

	// Changing the raw description recomputes the cache instead of showing
	// the old title.
	edited, err := svc.Update(ctx, userID, payrollID, service.UpdateTransactionInput{Description: new("WITHDRAWAL TO HARBOR MARKET 999999")})
	if err != nil {
		t.Fatalf("edit description: %v", err)
	}
	if edited.CSVDisplayName != nil && *edited.CSVDisplayName == "Payroll from Northwind" {
		t.Errorf("old name survived a description edit: %q", *edited.CSVDisplayName)
	}
	if hits, total := list(repository.TransactionFilter{Search: "Payroll from Northwind", Limit: 10}); total != 0 && len(hits) > 0 && hits[0].ID == payrollID {
		t.Errorf("old name still finds the edited row")
	}

	// MCP reads the same service and exposes the same csv_display_name field,
	// with the same owner-only permissions.
	gin.SetMode(gin.TestMode)
	const secret = "csv-display-mcp-secret"
	srv := httptest.NewServer(router.New(config.Config{SessionSecret: secret, FrontendURL: "http://localhost"}, g))
	t.Cleanup(srv.Close)
	connect := func(uid int64) *mcp.ClientSession {
		key, _, err := auth.NewMCPKeyService(repository.NewMCPKeyRepository(g), secret).Create(ctx, uid, "", new(true), nil)
		if err != nil {
			t.Fatal(err)
		}
		session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, &mcp.StreamableClientTransport{
			Endpoint: srv.URL + "/api/v1" + mcpserver.Path, HTTPClient: &http.Client{Transport: bearerToken(key)}, MaxRetries: -1,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return session
	}
	read := func(session *mcp.ClientSession, view string, input map[string]any) (string, bool) {
		out, err := session.CallTool(ctx, &mcp.CallToolParams{Name: "read", Arguments: map[string]any{"view": view, "input": input}})
		if err != nil {
			t.Fatal(err)
		}
		return out.Content[0].(*mcp.TextContent).Text, out.IsError
	}
	otherUser := seedMemberUser(t, g)
	mine := connect(userID)
	theirs := connect(otherUser)
	text, failed := read(mine, "transactions", map[string]any{"search": "Savings transfer", "limit": 10})
	if failed || !strings.Contains(text, `"csv_display_name":"Savings transfer"`) || !strings.Contains(text, "873412") {
		t.Errorf("MCP list missing display name or raw description: %s", text)
	}
	text, failed = read(mine, "transaction", map[string]any{"transaction_id": onlineID})
	if failed || !strings.Contains(text, `"csv_display_name":"Savings transfer"`) {
		t.Errorf("MCP get missing display name: %s", text)
	}
	text, failed = read(theirs, "transaction", map[string]any{"transaction_id": onlineID})
	if !failed && strings.Contains(text, "Savings transfer") {
		t.Errorf("another user read the private transaction: %s", text)
	}
	text, failed = read(theirs, "transactions", map[string]any{"search": "Savings transfer", "limit": 10})
	if !failed && strings.Contains(text, "Savings transfer") {
		t.Errorf("another user searched the private name: %s", text)
	}
}

type bearerToken string

func (b bearerToken) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}
