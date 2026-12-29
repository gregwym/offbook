package handler

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

const semanticsExampleCSV = `Activity/Trade Date,Transaction Date,Settlement Date,Activity Type,Description,Symbol,Cusip,Quantity #,Price $,Amount $,Commission,Category,Note
11/23/2026,11/23/2026,11/24/2026,Dividend,Example Growth ETF DIVIDEND REINVESTMENT,XYZ,--,0.375,80.01,-30.00,0.0,--,--
11/23/2026,11/23/2026,11/23/2026,Dividend,Example Growth ETF DIVIDEND,XYZ,--,,,30.08,0.0,--,--
`

type semanticsRow struct {
	Line           int     `json:"line"`
	Date           string  `json:"date"`
	Amount         string  `json:"amount"`
	Cash           *string `json:"cash"`
	Description    string  `json:"description"`
	Symbol         string  `json:"symbol"`
	Activity       string  `json:"activity"`
	Status         string  `json:"status"`
	Error          string  `json:"error"`
	NeedsActivity  bool    `json:"needs_activity"`
	ActivityFromAI bool    `json:"activity_from_ai"`
	StatedActivity string  `json:"stated_activity"`
	OriginalAmount *string `json:"original_amount"`
}

type semanticsResult struct {
	Version        string                  `json:"version"`
	Committed      bool                    `json:"committed"`
	InsertedCount  int                     `json:"inserted_count"`
	NewCount       int                     `json:"new_count"`
	DuplicateCount int                     `json:"duplicate_count"`
	ErrorCount     int                     `json:"error_count"`
	AIFailed       string                  `json:"ai_failed"`
	JobID          *int64                  `json:"job_id"`
	Mapping        ingestion.ColumnMapping `json:"mapping"`
	AssetTypes     []assetTypePreview      `json:"asset_types"`
	Rows           []semanticsRow          `json:"rows"`
	Notes          []ingestion.NoteLine    `json:"notes"`
}

func decodeSemanticsResult(t *testing.T, body []byte) semanticsResult {
	t.Helper()
	var env struct {
		Data semanticsResult `json:"data"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatalf("decode import result: %v body=%s", err, body)
	}
	return env.Data
}

func semanticsRowAt(t *testing.T, rows []semanticsRow, line int) semanticsRow {
	t.Helper()
	for _, row := range rows {
		if row.Line == line {
			return row
		}
	}
	t.Fatalf("line %d not in rows: %+v", line, rows)
	return semanticsRow{}
}

func semanticsJSON(t *testing.T, value any) string {
	t.Helper()
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mappingForm(m ingestion.ColumnMapping) map[string]string {
	out := map[string]string{
		"date_col": m.Date, "date_format": m.DateFormat, "description_col": m.Description,
		"amount_col": m.Amount, "debit_col": m.Debit, "credit_col": m.Credit,
		"activity_col": m.Activity, "symbol_col": m.Symbol, "quantity_col": m.Quantity,
	}
	if m.Balance != "" {
		out["balance_col"] = m.Balance
	}
	if m.Currency != "" {
		out["currency_col"] = m.Currency
	}
	if m.CurrencyCode != "" {
		out["currency_code"] = m.CurrencyCode
	}
	if m.FlipSign {
		out["flip_sign"] = "true"
	}
	return out
}

func commitFields(t *testing.T, mapping ingestion.ColumnMapping, activities map[int]string, version string, extra map[string]string) map[string]string {
	t.Helper()
	fields := mappingForm(mapping)
	fields["commit"] = "true"
	fields["review"] = semanticsJSON(t, map[string]any{"activities": activities, "version": version})
	for k, v := range extra {
		fields[k] = v
	}
	return fields
}

func previewWithActivities(t *testing.T, mapping ingestion.ColumnMapping, activities map[int]string, extra map[string]string) map[string]string {
	t.Helper()
	fields := mappingForm(mapping)
	fields["commit"] = "false"
	fields["review"] = semanticsJSON(t, map[string]any{"activities": activities})
	for k, v := range extra {
		fields[k] = v
	}
	return fields
}

func providerRequestParts(t *testing.T, raw string) (system, user string) {
	t.Helper()
	var body struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(raw), &body); err != nil || len(body.Messages) < 2 {
		t.Fatalf("decode provider request: %v body=%s", err, raw)
	}
	return body.Messages[0].Content, body.Messages[1].Content
}

func auditRows(t *testing.T, env *statementTestEnv) []model.IngestionJob {
	t.Helper()
	var rows []model.IngestionJob
	if err := env.g.Where("user_id = ? AND source = ? AND extractor = ?", env.userID, "csv", "ai").Order("id").Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestImportCSVSemantics_ExamplePreviewSavesThreeReplaysAndUndoes(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureEquityAsset(t, env, "XYZ")

	provider := &mappingProvider{}
	provider.replySequence(
		mappingJSON(t, map[string]any{
			"date": "Transaction Date", "date_format": "MM/DD/YYYY", "description": "Description",
			"amount": "Amount $", "debit": "", "credit": "", "activity": "Activity Type",
			"symbol": "Symbol", "quantity": "Quantity #", "balance": "",
		}),
		mappingJSON(t, map[string]any{"activities": []any{
			map[string]any{"line": 2, "activity": "buy"},
			map[string]any{"line": 3, "activity": "dividend"},
		}}),
	)
	srv := provider.server(t)
	defer srv.Close()
	connID, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	// One Preview click: mapping help, then activity explanation under the same
	// consent; both rows become a normal preview without manual steps.
	fields := map[string]string{
		"commit": "false", "ai_mapping": "true", "ai_activity": "true",
		"consent": "true", "config_version": version,
	}
	rec := env.postCSVImport(t, "example-broker.csv", []byte(semanticsExampleCSV), fields)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	if provider.calls() != 2 {
		t.Fatalf("provider calls = %d, want mapping + activity only", provider.calls())
	}
	bodies := provider.allBodies()
	sys1, user1 := providerRequestParts(t, bodies[0])
	sys2, user2 := providerRequestParts(t, bodies[1])
	if strings.Contains(user1, "Cusip") {
		t.Errorf("mapping request should redact Cusip: %s", user1)
	}
	if !strings.Contains(sys1, "name the columns") || !strings.Contains(sys2, "lines of a personal finance CSV") {
		t.Fatalf("unexpected provider call order: %q / %q", sys1, sys2)
	}
	for _, want := range []string{"Example Growth ETF DIVIDEND REINVESTMENT", "0.375", "-30.00", `"open_lines":[{"line":2,`, `"Category"`} {
		if !strings.Contains(user2, want) {
			t.Errorf("activity request missing %q: %s", want, user2)
		}
	}
	for _, unwanted := range []string{"Cusip", "example-broker.csv", "stmt-account-", "synthetic-key"} {
		if strings.Contains(user2, unwanted) {
			t.Errorf("activity request leaked unrelated/sensitive %q: %s", unwanted, user2)
		}
	}

	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	if preview.NewCount != 2 || preview.ErrorCount != 0 || preview.DuplicateCount != 0 || len(preview.Rows) != 2 || preview.Version == "" {
		t.Fatalf("preview = %+v, want 2 new rows and a version", preview)
	}
	reinvest := semanticsRowAt(t, preview.Rows, 2)
	if reinvest.Status != "new" || reinvest.Error != "" || reinvest.Activity != "buy" || reinvest.Symbol != "XYZ" ||
		reinvest.Amount != "0.375" || reinvest.Cash == nil || *reinvest.Cash != "-30" ||
		reinvest.Date[:10] != "2026-11-23" || !strings.HasPrefix(reinvest.Description, "Example Growth ETF DIVIDEND REINVESTMENT") ||
		!reinvest.ActivityFromAI || reinvest.NeedsActivity {
		t.Errorf("reinvestment row = %+v, want buy 0.375 XYZ for -30 cash with original date/description", reinvest)
	}
	dividend := semanticsRowAt(t, preview.Rows, 3)
	if dividend.Status != "new" || dividend.Error != "" || dividend.Activity != "dividend" || dividend.Symbol != "" ||
		dividend.Amount != "30.08" || dividend.Cash != nil || dividend.Date[:10] != "2026-11-23" ||
		!strings.HasPrefix(dividend.Description, "Example Growth ETF DIVIDEND") || dividend.ActivityFromAI || dividend.NeedsActivity {
		t.Errorf("dividend row = %+v, want locally parsed cash dividend 30.08 without units", dividend)
	}
	if len(preview.AssetTypes) != 0 {
		t.Errorf("existing XYZ should not ask for type again: %+v", preview.AssetTypes)
	}
	audits := auditRows(t, env)
	if len(audits) != 2 {
		t.Fatalf("audit rows = %d, want one per provider request", len(audits))
	}
	for _, audit := range audits {
		if audit.ConsentedAt == nil || audit.DispatchState != "received" || audit.TargetConnection == nil ||
			*audit.TargetConnection != connID || audit.TargetConfigHash == nil || *audit.TargetConfigHash != version {
			t.Errorf("audit row = %+v, want consented, dispatched and answered for the shown target", audit)
		}
	}

	// Saving replays the preview decisions without any AI call and writes the
	// original buy pair plus the separate dividend cash row: three entries.
	activities := map[int]string{2: "buy"}
	savedRec := env.postCSVImport(t, "example-broker.csv", []byte(semanticsExampleCSV), commitFields(t, preview.Mapping, activities, preview.Version, nil))
	if savedRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
	}
	if provider.calls() != 2 {
		t.Fatalf("commit called provider; calls = %d", provider.calls())
	}
	saved := decodeSemanticsResult(t, savedRec.Body.Bytes())
	if !saved.Committed || saved.InsertedCount != 3 || saved.NewCount != 2 || saved.ErrorCount != 0 || saved.JobID == nil {
		t.Fatalf("saved = %+v, want 3 inserted entries and a job", saved)
	}
	xyzID := assetIDBySymbolKind(t, env, "XYZ", model.AssetKindEquity)
	var usd model.Asset
	if err := env.g.Where("symbol = ? AND kind = ?", "USD", model.AssetKindFiat).First(&usd).Error; err != nil {
		t.Fatal(err)
	}
	var entries []model.Transaction
	if err := env.g.Where("account_id = ?", env.accountID).Order("id").Find(&entries).Error; err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("booked entries = %d, want 3: %+v", len(entries), entries)
	}
	got := map[string]bool{}
	for _, e := range entries {
		if e.TransactionDate.Format("2006-01-02") != "2026-11-23" || e.Source != "csv" {
			t.Errorf("booked entry lost date/source: %+v", e)
		}
		switch e.AssetID {
		case xyzID:
			got["XYZ "+e.Amount.String()] = true
		case usd.ID:
			got["USD "+e.Amount.String()] = true
		default:
			t.Errorf("unexpected asset on entry: %+v", e)
		}
	}
	for _, want := range []string{"XYZ 0.375", "USD -30", "USD 30.08"} {
		if !got[want] {
			t.Errorf("missing booked leg %q; got %v", want, got)
		}
	}

	// Replaying the file adds nothing and never asks AI; undo removes all three.
	replay := env.postCSVImport(t, "example-broker.csv", []byte(semanticsExampleCSV), commitFields(t, preview.Mapping, activities, "", nil))
	if replay.Code != http.StatusOK {
		t.Fatalf("replay status = %d body = %s", replay.Code, replay.Body.String())
	}
	replayed := decodeSemanticsResult(t, replay.Body.Bytes())
	if replayed.InsertedCount != 0 || replayed.DuplicateCount != 2 || replayed.ErrorCount != 0 {
		t.Fatalf("replay = %+v, want 0 inserted, 2 duplicates", replayed)
	}
	if provider.calls() != 2 {
		t.Fatalf("replay called provider; calls = %d", provider.calls())
	}
	var count int64
	if err := env.g.Model(&model.Transaction{}).Where("account_id = ?", env.accountID).Count(&count).Error; err != nil || count != 3 {
		t.Fatalf("after replay entries = %d (err %v), want 3", count, err)
	}
	if _, err := env.svc.UndoImport(t.Context(), env.userID, *saved.JobID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if err := env.g.Model(&model.Transaction{}).Where("account_id = ?", env.accountID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("after undo entries = %d (err %v), want 0", count, err)
	}
}

func TestImportCSVSemantics_NoteAndDashRowsStillPreviewAndSave(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureEquityAsset(t, env, "XYZ")
	file := []byte("Activity for Example Account\n\n" + semanticsExampleCSV +
		"11/24/2026,11/24/2026,--,Notice,Example Growth ETF name change,XYZ,--,--,--,--,--,--,--\n" +
		"\n\"Prices may be delayed, see the terms.\"\n")

	provider := &mappingProvider{}
	provider.replySequence(
		mappingJSON(t, map[string]any{
			"date": "Transaction Date", "date_format": "MM/DD/YYYY", "description": "Description",
			"amount": "Amount $", "debit": "", "credit": "", "activity": "Activity Type",
			"symbol": "Symbol", "quantity": "Quantity #", "balance": "",
		}),
		mappingJSON(t, map[string]any{"activities": []any{map[string]any{"line": 4, "activity": "buy"}}}),
	)
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	rec := env.postCSVImport(t, "example-broker.csv", file, map[string]string{
		"commit": "false", "ai_mapping": "true", "ai_activity": "true",
		"consent": "true", "config_version": version,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	if provider.calls() != 2 || preview.NewCount != 2 || preview.ErrorCount != 0 || len(preview.Rows) != 2 {
		t.Fatalf("calls = %d, preview = %+v, want 2 new rows and no question", provider.calls(), preview)
	}
	if len(preview.Notes) != 2 || preview.Notes[0].Line != 6 || preview.Notes[1].Line != 8 || preview.Notes[1].Text != "Prices may be delayed, see the terms." {
		t.Errorf("notes = %+v, want the notice and the terms below the table", preview.Notes)
	}
	// The notice can say what became of a security. The terms are no line of the table.
	if _, user := providerRequestParts(t, provider.allBodies()[1]); !strings.Contains(user, "Example Growth ETF name change") || strings.Contains(user, "see the terms") {
		t.Errorf("request = %s, want the notice and not the terms", user)
	}
	reinvest := semanticsRowAt(t, preview.Rows, 4)
	if reinvest.Activity != "buy" || reinvest.Amount != "0.375" || reinvest.Cash == nil || *reinvest.Cash != "-30" {
		t.Errorf("reinvestment row = %+v, want buy 0.375 XYZ for -30 cash", reinvest)
	}

	for _, inserted := range []int{3, 0} {
		saved := env.postCSVImport(t, "example-broker.csv", file, commitFields(t, preview.Mapping, map[int]string{4: "buy"}, "", nil))
		if saved.Code != http.StatusOK {
			t.Fatalf("commit status = %d body = %s", saved.Code, saved.Body.String())
		}
		if got := decodeSemanticsResult(t, saved.Body.Bytes()); got.InsertedCount != inserted {
			t.Errorf("inserted = %d, want %d: %+v", got.InsertedCount, inserted, got)
		}
	}
	if provider.calls() != 2 {
		t.Errorf("saving called the provider; calls = %d", provider.calls())
	}
}

// AI names a split that the file calls something else. A split that the file
// names needs no AI. Both keep the units of the file, also negative ones.
func TestImportCSVSemantics_StockSplitFromAIIsNoDeposit(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureEquityAsset(t, env, "XYZ")
	file := []byte("Date,Description,Activity,Symbol,Quantity,Amount\n" +
		"2026-04-22,Example Growth ETF split ratio 6:1,Misc,XYZ,50,0.00\n" +
		"2026-04-23,Example Growth ETF combination,Reverse split,XYZ,-30,\n")
	provider := &mappingProvider{}
	provider.replySequence(mappingJSON(t, map[string]any{"activities": []any{map[string]any{"line": 2, "activity": "split"}}}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
	rec := env.postCSVImport(t, "splits.csv", file, map[string]string{
		"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	if provider.calls() != 1 || preview.NewCount != 2 || preview.ErrorCount != 0 {
		t.Fatalf("calls = %d, preview = %+v, want both splits ready", provider.calls(), preview)
	}
	if row := semanticsRowAt(t, preview.Rows, 2); row.Activity != "split" || row.Amount != "50" || row.Symbol != "XYZ" || !row.ActivityFromAI {
		t.Errorf("split = %+v", row)
	}
	saved := env.postCSVImport(t, "splits.csv", file, commitFields(t, preview.Mapping, map[int]string{2: "split"}, preview.Version, nil))
	if saved.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", saved.Code, saved.Body.String())
	}
	var filed int64
	if err := env.g.Model(&model.Transaction{}).Joins("JOIN categories c ON c.id = transactions.category_id").
		Where("account_id = ? AND kind = ? AND c.slug = ? AND categorization_method = ?", env.accountID, model.KindFlow, model.StockSplitsCategorySlug, service.MethodBank).
		Count(&filed).Error; err != nil || filed != 2 {
		t.Errorf("%d entries under Stock Splits (err %v), want 2", filed, err)
	}
}

func TestImportCSVSemantics_LocalMappingCallsAIOnceForActivityAndRedacts(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureEquityAsset(t, env, "XYZ")
	csv := "Date,Description,Activity,Symbol,Quantity,Amount,Account Number,Cusip,Contact\n" +
		"2026-11-23,Dividend reinvestment alice@example.com ref 1234567890,Dividend,XYZ,0.375,-30.00,1234567890,999999999,alice@example.com\n" +
		"2026-11-23,Dividend paid to bob@example.com ref 1234567890,Dividend,XYZ,,30.08,1234567890,999999999,bob@example.com\n"
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{"activities": []any{map[string]any{"line": 2, "activity": "buy"}}}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	rec := env.postCSVImport(t, "known-columns.csv", []byte(csv), map[string]string{
		"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	if provider.calls() != 1 {
		t.Fatalf("provider calls = %d, want one activity call (columns were local)", provider.calls())
	}
	sys, user := providerRequestParts(t, provider.allBodies()[0])
	if !strings.Contains(sys, "lines of a personal finance CSV") {
		t.Fatalf("called mapping help instead of activity help: %q", sys)
	}
	for _, want := range []string{"Dividend reinvestment", "0.375", "-30.00", "[redacted]", `"open_lines":[{"line":2,`, "30.08", `"line":3`, `"securities":[{"symbol":"XYZ"`} {
		if !strings.Contains(user, want) {
			t.Errorf("activity request missing %q: %s", want, user)
		}
	}
	for _, leaked := range []string{"1234567890", "alice@example.com", "bob@example.com", "999999999", "Account Number", "Cusip", "Contact"} {
		if strings.Contains(user, leaked) {
			t.Errorf("activity request leaked %q: %s", leaked, user)
		}
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	if preview.NewCount != 2 || preview.ErrorCount != 0 || len(preview.AssetTypes) != 0 {
		t.Fatalf("preview = %+v", preview)
	}
	reinvest, dividend := semanticsRowAt(t, preview.Rows, 2), semanticsRowAt(t, preview.Rows, 3)
	if !reinvest.ActivityFromAI || reinvest.Activity != "buy" || reinvest.Amount != "0.375" || reinvest.Cash == nil || *reinvest.Cash != "-30" {
		t.Errorf("reinvest row = %+v", reinvest)
	}
	if dividend.ActivityFromAI || dividend.Activity != "dividend" || dividend.Symbol != "" || dividend.Amount != "30.08" {
		t.Errorf("local dividend row = %+v, should stay a local cash decision", dividend)
	}
	if len(auditRows(t, env)) != 1 {
		t.Fatalf("audit rows = %d, want 1", len(auditRows(t, env)))
	}

	// Inline preview choices and commit reuse the decision with no second call.
	activities := map[int]string{2: "buy"}
	again := env.postCSVImport(t, "known-columns.csv", []byte(csv), previewWithActivities(t, preview.Mapping, activities, nil))
	if again.Code != http.StatusOK {
		t.Fatalf("re-preview status = %d body = %s", again.Code, again.Body.String())
	}
	if provider.calls() != 1 {
		t.Fatalf("re-preview called provider; calls = %d", provider.calls())
	}
	resolved := decodeSemanticsResult(t, again.Body.Bytes())
	if resolved.NewCount != 2 || resolved.ErrorCount != 0 || resolved.Version == "" {
		t.Fatalf("resolved preview = %+v", resolved)
	}
	savedRec := env.postCSVImport(t, "known-columns.csv", []byte(csv), commitFields(t, preview.Mapping, activities, resolved.Version, nil))
	if savedRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
	}
	if provider.calls() != 1 {
		t.Fatalf("commit called provider; calls = %d", provider.calls())
	}
	saved := decodeSemanticsResult(t, savedRec.Body.Bytes())
	if saved.InsertedCount != 3 || saved.NewCount != 2 || saved.ErrorCount != 0 {
		t.Fatalf("saved = %+v, want 3 entries", saved)
	}
}

func TestImportCSVSemantics_MixedFileFromThirdRowRecognisesSameLabelPerRow(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "SEMA", "SEMB")
	ensureEquityAsset(t, env, "SEMA")
	ensureEquityAsset(t, env, "SEMB")
	csv := "When,Story,Event,Units,Ticker,Cash Move\n" +
		"2026-11-01,Opening deposit,Deposit,,,1000.00\n" +
		"2026-11-02,Monthly interest,Interest,,,5.25\n" +
		"2026-11-03,Growth ETF DIVIDEND REINVESTMENT,Dividend,0.5,SEMA,-40.00\n" +
		"2026-11-03,Growth ETF DIVIDEND,Dividend,,SEMA,40.00\n" +
		"2026-11-04,Transfer in shares,Transfer In,3,SEMB,\n" +
		"2026-11-05,Sell shares,Sell,-1,SEMA,25.00\n"
	provider := &mappingProvider{}
	provider.replySequence(
		mappingJSON(t, map[string]any{
			"date": "When", "date_format": "YYYY-MM-DD", "description": "Story",
			"amount": "Cash Move", "debit": "", "credit": "", "activity": "Event",
			"symbol": "Ticker", "quantity": "Units", "balance": "",
		}),
		mappingJSON(t, map[string]any{"activities": []any{
			map[string]any{"line": 4, "activity": "buy"},
			map[string]any{"line": 6, "activity": "transfer"},
		}}),
	)
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	fields := map[string]string{
		"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version,
	}
	rec := env.postCSVImport(t, "mixed-later-rows.csv", []byte(csv), fields)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	if provider.calls() != 2 {
		t.Fatalf("provider calls = %d, want mapping + one activity call; body=%s", provider.calls(), rec.Body.String())
	}
	bodies := provider.allBodies()
	_, activityUser := providerRequestParts(t, bodies[1])
	for _, want := range []string{"Growth ETF DIVIDEND REINVESTMENT", "Transfer in shares", `"open_lines":[{"line":4,`, `{"line":6,`} {
		if !strings.Contains(activityUser, want) {
			t.Errorf("activity request missed row %q: %s", want, activityUser)
		}
	}
	for _, context := range []string{"Opening deposit", "Monthly interest", "Sell shares", `"line":5`, `"line":7`} {
		if !strings.Contains(activityUser, context) {
			t.Errorf("activity request missed the context row %q: %s", context, activityUser)
		}
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	if preview.NewCount != 6 || preview.ErrorCount != 0 || len(preview.Rows) != 6 {
		t.Fatalf("preview = %+v, want all 6 rows with no errors", preview)
	}
	if row := semanticsRowAt(t, preview.Rows, 2); row.Activity != "deposit" || row.Amount != "1000" || row.Symbol != "" || row.ActivityFromAI {
		t.Errorf("line 2 = %+v", row)
	}
	if row := semanticsRowAt(t, preview.Rows, 3); row.Activity != "interest" || row.Amount != "5.25" || row.ActivityFromAI {
		t.Errorf("line 3 = %+v", row)
	}
	if row := semanticsRowAt(t, preview.Rows, 4); row.Activity != "buy" || row.Symbol != "SEMA" || row.Amount != "0.5" || row.Cash == nil || *row.Cash != "-40" || !row.ActivityFromAI {
		t.Errorf("line 4 reinvestment = %+v, want buy 0.5 SEMA for -40 cash", row)
	}
	if row := semanticsRowAt(t, preview.Rows, 5); row.Activity != "dividend" || row.Symbol != "" || row.Amount != "40" || row.Cash != nil || row.ActivityFromAI {
		t.Errorf("line 5 same label dividend = %+v, want separate cash dividend", row)
	}
	if row := semanticsRowAt(t, preview.Rows, 6); row.Activity != "transfer" || row.Symbol != "SEMB" || row.Amount != "3" || row.Cash != nil || !row.ActivityFromAI {
		t.Errorf("line 6 transfer in = %+v, want transfer 3 SEMB", row)
	}
	if row := semanticsRowAt(t, preview.Rows, 7); row.Activity != "sell" || row.Symbol != "SEMA" || row.Amount != "-1" || row.Cash == nil || *row.Cash != "25" || row.ActivityFromAI {
		t.Errorf("line 7 sell = %+v", row)
	}

	activities := map[int]string{4: "buy", 6: "transfer"}
	savedRec := env.postCSVImport(t, "mixed-later-rows.csv", []byte(csv), commitFields(t, preview.Mapping, activities, preview.Version, nil))
	if savedRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
	}
	if provider.calls() != 2 {
		t.Fatalf("commit called provider; calls = %d", provider.calls())
	}
	saved := decodeSemanticsResult(t, savedRec.Body.Bytes())
	if saved.InsertedCount != 8 || saved.NewCount != 6 || saved.ErrorCount != 0 {
		t.Fatalf("saved = %+v, want 8 entries from 6 rows", saved)
	}
	var count int64
	if err := env.g.Model(&model.Transaction{}).Where("account_id = ?", env.accountID).Count(&count).Error; err != nil || count != 8 {
		t.Fatalf("booked entries = %d (err %v), want 8", count, err)
	}
}

func TestImportCSVSemantics_InvalidAIAnswersStayUnresolvedThenInlineChoiceSavesWithoutAI(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "SEMC")
	ensureEquityAsset(t, env, "SEMC")
	csv := "When,Story,Kind,Units,Ticker,Cash Move,Account Number\n" +
		"2026-11-03,Dividend reinvestment,Dividend,0.5,SEMC,-20.00,1234567890\n" +
		"2026-11-03,Dividend sale,Dividend,-1,SEMC,30.00,1234567890\n" +
		"2026-11-04,Transfer in shares,Transfer In,2,SEMC,,1234567890\n" +
		"2026-11-04,Interest,Interest,,,5.00,1234567890\n" +
		"2026-11-03,Distribution units,Distribution,0.25,SEMC,-10.00,1234567890\n"
	provider := &mappingProvider{}
	provider.replySequence(
		mappingJSON(t, map[string]any{
			"date": "When", "date_format": "YYYY-MM-DD", "description": "Story",
			"amount": "Cash Move", "debit": "", "credit": "", "activity": "Kind",
			"symbol": "Ticker", "quantity": "Units", "balance": "",
		}),
		mappingJSON(t, map[string]any{"activities": []any{
			map[string]any{"line": 2, "activity": "buy"},
			map[string]any{"line": 2, "activity": "sell"},
			map[string]any{"line": 3, "activity": "buy"},
			map[string]any{"line": 99, "activity": "buy"},
			map[string]any{"line": 6, "activity": "buy"},
		}}),
	)
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	fields := map[string]string{
		"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version,
	}
	rec := env.postCSVImport(t, "mixed-answers.csv", []byte(csv), fields)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	// The activity failures must not wipe the trusted money mapping.
	if preview.Mapping.Amount != "Cash Move" || preview.Mapping.Symbol != "Ticker" || preview.Mapping.Quantity != "Units" {
		t.Fatalf("trusted mapping lost on activity failure: %+v (code=%d body=%s)", preview.Mapping, rec.Code, rec.Body.String())
	}
	if preview.NewCount != 2 || preview.ErrorCount != 3 || len(preview.Rows) != 5 {
		t.Fatalf("preview = %+v, want 2 valid rows and 3 unresolved visible", preview)
	}
	for _, line := range []int{2, 3, 4} {
		row := semanticsRowAt(t, preview.Rows, line)
		if row.Status != "error" || row.Error == "" || !row.NeedsActivity || row.ActivityFromAI {
			t.Errorf("line %d = %+v, want visible unresolved activity error", line, row)
		}
	}
	if row := semanticsRowAt(t, preview.Rows, 5); row.Status != "new" || row.Activity != "interest" || row.Amount != "5" || row.ActivityFromAI {
		t.Errorf("line 5 local cash = %+v, want valid interest kept", row)
	}
	if row := semanticsRowAt(t, preview.Rows, 6); row.Status != "new" || row.Activity != "buy" || row.Symbol != "SEMC" || row.Amount != "0.25" || row.Cash == nil || *row.Cash != "-10" || !row.ActivityFromAI {
		t.Errorf("line 6 valid AI decision = %+v, want buy 0.25 SEMC", row)
	}
	if provider.calls() != 2 {
		t.Fatalf("provider calls = %d, want exactly mapping + activity", provider.calls())
	}

	// The owner fills only the three unresolved lines in place. The re-preview
	// and commit reuse all decisions and never call the model again.
	activities := map[int]string{2: "buy", 3: "sell", 4: "transfer", 6: "buy"}
	resolvedRec := env.postCSVImport(t, "mixed-answers.csv", []byte(csv), previewWithActivities(t, preview.Mapping, activities, nil))
	if resolvedRec.Code != http.StatusOK {
		t.Fatalf("resolved preview status = %d body = %s", resolvedRec.Code, resolvedRec.Body.String())
	}
	if provider.calls() != 2 {
		t.Fatalf("inline re-preview called provider; calls = %d", provider.calls())
	}
	resolved := decodeSemanticsResult(t, resolvedRec.Body.Bytes())
	if resolved.NewCount != 5 || resolved.ErrorCount != 0 || resolved.Version == "" {
		t.Fatalf("resolved preview = %+v, want all 5 rows new", resolved)
	}
	for _, row := range resolved.Rows {
		if row.Status != "new" || row.Error != "" || row.NeedsActivity {
			t.Errorf("resolved row = %+v, want new without pending activity", row)
		}
	}
	savedRec := env.postCSVImport(t, "mixed-answers.csv", []byte(csv), commitFields(t, preview.Mapping, activities, resolved.Version, nil))
	if savedRec.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
	}
	if provider.calls() != 2 {
		t.Fatalf("commit called provider; calls = %d", provider.calls())
	}
	saved := decodeSemanticsResult(t, savedRec.Body.Bytes())
	if saved.InsertedCount != 8 || saved.NewCount != 5 || saved.ErrorCount != 0 {
		t.Fatalf("saved = %+v, want 8 entries from 5 rows", saved)
	}
}

func TestImportCSVSemantics_OldClientLocalModeConsentAndCommitDoNotSend(t *testing.T) {
	csv := "Date,Description,Activity,Symbol,Quantity,Amount\n" +
		"2026-11-23,Dividend reinvestment,Dividend,XYZ,0.5,-20.00\n" +
		"2026-11-23,Cash dividend,Dividend,XYZ,,5.00\n"

	t.Run("old client keeps two-row scope and never sends activity request", func(t *testing.T) {
		env := newCSVMappingEnv(t, "investment")
		cleanupAccountAssets(t, env, "XYZ")
		ensureEquityAsset(t, env, "XYZ")
		provider := &mappingProvider{}
		provider.reply(mappingJSON(t, map[string]any{"activities": []any{map[string]any{"line": 2, "activity": "buy"}}}))
		srv := provider.server(t)
		defer srv.Close()
		_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
		rec := env.postCSVImport(t, "old-client.csv", []byte(csv), map[string]string{
			"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("old-client preview status = %d body = %s", rec.Code, rec.Body.String())
		}
		preview := decodeSemanticsResult(t, rec.Body.Bytes())
		if provider.calls() != 0 || len(auditRows(t, env)) != 0 {
			t.Fatalf("old client without ai_activity sent %d calls and %d audits", provider.calls(), len(auditRows(t, env)))
		}
		if preview.NewCount != 1 || preview.ErrorCount != 1 || !semanticsRowAt(t, preview.Rows, 2).NeedsActivity {
			t.Fatalf("old-client preview = %+v, want valid row and visible unresolved row", preview)
		}
	})

	t.Run("local only never sends even with configured target", func(t *testing.T) {
		env := newCSVMappingEnv(t, "investment")
		cleanupAccountAssets(t, env, "XYZ")
		ensureEquityAsset(t, env, "XYZ")
		provider := &mappingProvider{}
		srv := provider.server(t)
		defer srv.Close()
		_, _ = env.bindExtraction(t, srv.URL, "mock-mapping")
		rec := env.postCSVImport(t, "local.csv", []byte(csv), map[string]string{"commit": "false"})
		if rec.Code != http.StatusOK {
			t.Fatalf("local preview status = %d body = %s", rec.Code, rec.Body.String())
		}
		if provider.calls() != 0 || len(auditRows(t, env)) != 0 {
			t.Fatalf("local-only preview sent %d calls and %d audits", provider.calls(), len(auditRows(t, env)))
		}
		preview := decodeSemanticsResult(t, rec.Body.Bytes())
		if preview.NewCount != 1 || preview.ErrorCount != 1 || !semanticsRowAt(t, preview.Rows, 2).NeedsActivity {
			t.Fatalf("local preview = %+v", preview)
		}
		// Inline choice and commit stay local.
		activities := map[int]string{2: "buy"}
		resolvedRec := env.postCSVImport(t, "local.csv", []byte(csv), previewWithActivities(t, preview.Mapping, activities, nil))
		if resolvedRec.Code != http.StatusOK {
			t.Fatalf("inline preview status = %d body = %s", resolvedRec.Code, resolvedRec.Body.String())
		}
		resolved := decodeSemanticsResult(t, resolvedRec.Body.Bytes())
		savedRec := env.postCSVImport(t, "local.csv", []byte(csv), commitFields(t, preview.Mapping, activities, resolved.Version, nil))
		if savedRec.Code != http.StatusOK {
			t.Fatalf("local commit status = %d body = %s", savedRec.Code, savedRec.Body.String())
		}
		if provider.calls() != 0 || len(auditRows(t, env)) != 0 {
			t.Fatalf("local inline/save sent %d calls and %d audits", provider.calls(), len(auditRows(t, env)))
		}
	})

	t.Run("expanded scope needs consent and skips stale target", func(t *testing.T) {
		env := newCSVMappingEnv(t, "investment")
		cleanupAccountAssets(t, env, "XYZ")
		ensureEquityAsset(t, env, "XYZ")
		provider := &mappingProvider{}
		provider.reply(mappingJSON(t, map[string]any{"activities": []any{map[string]any{"line": 2, "activity": "buy"}}}))
		srv := provider.server(t)
		defer srv.Close()
		_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

		noConsent := env.postCSVImport(t, "scope.csv", []byte(csv), map[string]string{
			"commit": "false", "ai_activity": "true", "config_version": version,
		})
		if noConsent.Code != http.StatusBadRequest || !strings.Contains(noConsent.Body.String(), "IMPORT_CONSENT_REQUIRED") {
			t.Fatalf("missing consent = %d %s", noConsent.Code, noConsent.Body.String())
		}
		if provider.calls() != 0 || len(auditRows(t, env)) != 0 {
			t.Fatalf("missing consent sent %d calls and %d audits", provider.calls(), len(auditRows(t, env)))
		}

		stale := env.postCSVImport(t, "scope.csv", []byte(csv), map[string]string{
			"commit": "false", "ai_activity": "true", "consent": "true", "config_version": "stale-version",
		})
		if stale.Code != http.StatusOK {
			t.Fatalf("stale target preview = %d %s, want local fallback", stale.Code, stale.Body.String())
		}
		stalePreview := decodeSemanticsResult(t, stale.Body.Bytes())
		if provider.calls() != 0 || len(auditRows(t, env)) != 0 || stalePreview.NewCount != 1 || stalePreview.ErrorCount != 1 {
			t.Fatalf("stale target result = %+v calls=%d audits=%d", stalePreview, provider.calls(), len(auditRows(t, env)))
		}
	})

	t.Run("unconfigured AI and direct commit never send", func(t *testing.T) {
		env := newCSVMappingEnv(t, "investment")
		cleanupAccountAssets(t, env, "XYZ")
		ensureEquityAsset(t, env, "XYZ")
		// No AI connection bound: expanded preview remains local.
		rec := env.postCSVImport(t, "unconfigured.csv", []byte(csv), map[string]string{
			"commit": "false", "ai_activity": "true", "consent": "true", "config_version": "none",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("unconfigured preview = %d %s", rec.Code, rec.Body.String())
		}
		preview := decodeSemanticsResult(t, rec.Body.Bytes())
		if preview.NewCount != 1 || preview.ErrorCount != 1 || !semanticsRowAt(t, preview.Rows, 2).NeedsActivity || len(auditRows(t, env)) != 0 {
			t.Fatalf("unconfigured preview = %+v audits=%d", preview, len(auditRows(t, env)))
		}

		provider := &mappingProvider{}
		provider.reply(mappingJSON(t, map[string]any{"activities": []any{map[string]any{"line": 2, "activity": "buy"}}}))
		srv := provider.server(t)
		defer srv.Close()
		_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
		// Direct commit with expanded flags still imports only the locally valid
		// row and never calls AI for the unresolved one.
		commit := env.postCSVImport(t, "direct-commit.csv", []byte(csv), map[string]string{
			"commit": "true", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version,
			"date_col": "Date", "amount_col": "Amount", "description_col": "Description",
			"activity_col": "Activity", "symbol_col": "Symbol", "quantity_col": "Quantity",
		})
		if commit.Code != http.StatusOK {
			t.Fatalf("direct commit status = %d body = %s", commit.Code, commit.Body.String())
		}
		saved := decodeSemanticsResult(t, commit.Body.Bytes())
		if provider.calls() != 0 || len(auditRows(t, env)) != 0 {
			t.Fatalf("direct commit sent %d calls and %d audits", provider.calls(), len(auditRows(t, env)))
		}
		if !saved.Committed || saved.InsertedCount != 1 || saved.NewCount != 1 || saved.ErrorCount != 1 || !semanticsRowAt(t, saved.Rows, 2).NeedsActivity {
			t.Fatalf("direct commit = %+v, want only valid cash row saved and unresolved row visible", saved)
		}
	})

	t.Run("provider failure keeps valid preview and local choice", func(t *testing.T) {
		env := newCSVMappingEnv(t, "investment")
		cleanupAccountAssets(t, env, "XYZ")
		ensureEquityAsset(t, env, "XYZ")
		provider := &mappingProvider{}
		provider.fail(http.StatusInternalServerError)
		srv := provider.server(t)
		defer srv.Close()
		_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
		rec := env.postCSVImport(t, "failure.csv", []byte(csv), map[string]string{
			"commit": "false", "ai_activity": "true", "consent": "true", "config_version": version,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("provider failure preview = %d %s", rec.Code, rec.Body.String())
		}
		preview := decodeSemanticsResult(t, rec.Body.Bytes())
		if provider.calls() != 1 || preview.NewCount != 1 || preview.ErrorCount != 1 || preview.AIFailed != "all" || !semanticsRowAt(t, preview.Rows, 2).NeedsActivity {
			t.Fatalf("provider failure preview = %+v calls=%d", preview, provider.calls())
		}
		audits := auditRows(t, env)
		if len(audits) != 1 || audits[0].ConsentedAt == nil || audits[0].DispatchState != "may_have_sent" {
			t.Fatalf("failed request audit = %+v, want consent and may_have_sent", audits)
		}
	})
}

func TestImportCSVSemantics_PendingAssetTypeStillAppliesToTradeNotDividend(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "SEMD")
	provider := &mappingProvider{}
	provider.replySequence(
		mappingJSON(t, map[string]any{
			"date": "Transaction Date", "date_format": "MM/DD/YYYY", "description": "Description",
			"amount": "Amount $", "debit": "", "credit": "", "activity": "Activity Type",
			"symbol": "Symbol", "quantity": "Quantity #", "balance": "",
		}),
		mappingJSON(t, map[string]any{"activities": []any{
			map[string]any{"line": 2, "activity": "buy"},
			map[string]any{"line": 3, "activity": "dividend"},
		}}),
	)
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
	csv := strings.ReplaceAll(semanticsExampleCSV, "XYZ", "SEMD")
	rec := env.postCSVImport(t, "new-symbol.csv", []byte(csv), map[string]string{
		"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	if preview.NewCount != 2 || preview.ErrorCount != 0 || len(preview.AssetTypes) != 1 ||
		preview.AssetTypes[0].Symbol != "SEMD" || preview.AssetTypes[0].Kind != "" {
		t.Fatalf("preview = %+v, want one pending SEMD type and both rows new", preview)
	}
	activities := map[int]string{2: "buy"}
	refused := env.postCSVImport(t, "new-symbol.csv", []byte(csv), commitFields(t, preview.Mapping, activities, preview.Version, nil))
	if refused.Code != http.StatusConflict || !strings.Contains(refused.Body.String(), "ASSET_KIND_REQUIRED") {
		t.Fatalf("commit without asset kind = %d %s", refused.Code, refused.Body.String())
	}
	fields := previewWithActivities(t, preview.Mapping, activities, nil)
	// Add asset_kinds beside activities using the same review object.
	fields["review"] = semanticsJSON(t, map[string]any{
		"activities": activities, "asset_kinds": map[string]string{"SEMD": "fund"},
	})
	again := env.postCSVImport(t, "new-symbol.csv", []byte(csv), fields)
	if again.Code != http.StatusOK {
		t.Fatalf("resolved preview status = %d body = %s", again.Code, again.Body.String())
	}
	resolved := decodeSemanticsResult(t, again.Body.Bytes())
	if len(resolved.AssetTypes) != 1 || resolved.AssetTypes[0].Kind != "fund" || resolved.NewCount != 2 || resolved.ErrorCount != 0 {
		t.Fatalf("resolved preview = %+v", resolved)
	}
	commit := env.postCSVImport(t, "new-symbol.csv", []byte(csv), commitFields(t, resolved.Mapping, activities, resolved.Version, map[string]string{
		"review": semanticsJSON(t, map[string]any{
			"activities": activities, "asset_kinds": map[string]string{"SEMD": "fund"}, "version": resolved.Version,
		}),
	}))
	if commit.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", commit.Code, commit.Body.String())
	}
	if provider.calls() != 2 {
		t.Fatalf("provider calls = %d, want no calls on re-preview/commit", provider.calls())
	}
	saved := decodeSemanticsResult(t, commit.Body.Bytes())
	if saved.InsertedCount != 3 || saved.NewCount != 2 || saved.ErrorCount != 0 {
		t.Fatalf("saved = %+v", saved)
	}
	fundID := assetIDBySymbolKind(t, env, "SEMD", model.AssetKindFund)
	if fundID == 0 {
		t.Fatal("chosen fund asset was not created")
	}
	var entries []model.Transaction
	if err := env.g.Where("account_id = ?", env.accountID).Find(&entries).Error; err != nil {
		t.Fatal(err)
	}
	fundLegs := 0
	for _, e := range entries {
		if e.AssetID == fundID {
			fundLegs++
			if e.Amount.String() != "0.375" {
				t.Errorf("fund leg amount = %s, want 0.375", e.Amount)
			}
		}
	}
	if fundLegs != 1 {
		t.Errorf("fund legs = %d, want only the trade unit leg; dividend must be cash", fundLegs)
	}
}

func TestImportCSVSemantics_CashActivityCannotDropPrintedTradeCash(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "SEMX")
	ensureEquityAsset(t, env, "SEMX")
	symbolID := assetIDBySymbolKind(t, env, "SEMX", model.AssetKindEquity)
	csv := "Date,Description,Activity,Symbol,Quantity,Amount\n" +
		"2026-11-23,Dividend reinvestment,Dividend,SEMX,0.375,-30.00\n"

	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{"activities": []any{
		map[string]any{"line": 2, "activity": "deposit"},
	}}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	rec := env.postCSVImport(t, "reinvest-cash.csv", []byte(csv), map[string]string{
		"commit": "false", "ai_activity": "true", "consent": "true", "config_version": version,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	if provider.calls() != 1 {
		t.Fatalf("provider calls = %d, want one activity call", provider.calls())
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	pending := semanticsRowAt(t, preview.Rows, 2)
	if pending.Status != "error" || !pending.NeedsActivity || pending.ActivityFromAI || pending.Error == "" {
		t.Fatalf("AI deposit on a reinvestment row = %+v, want it left pending", pending)
	}
	if pending.Description != "Dividend reinvestment" || pending.OriginalAmount == nil || *pending.OriginalAmount != "-30" {
		t.Errorf("pending row = %+v, want original description and -30 cash visible", pending)
	}
	if preview.NewCount != 0 || preview.ErrorCount != 1 {
		t.Fatalf("preview counts = %+v, want no trade accepted from cash activity", preview)
	}

	// The owner's own Deposit choice is equally contradictory and stays pending.
	fields := previewWithActivities(t, preview.Mapping, map[int]string{2: "deposit"}, nil)
	chosen := env.postCSVImport(t, "reinvest-cash.csv", []byte(csv), fields)
	if chosen.Code != http.StatusOK {
		t.Fatalf("deposit choice status = %d body = %s", chosen.Code, chosen.Body.String())
	}
	stillPending := decodeSemanticsResult(t, chosen.Body.Bytes())
	if row := semanticsRowAt(t, stillPending.Rows, 2); row.Status != "error" || !row.NeedsActivity || row.Error == "" {
		t.Fatalf("owner deposit choice = %+v, want row still pending", row)
	}

	// The matching buy keeps both legs: units in the asset and the printed cash out.
	activities := map[int]string{2: "buy"}
	resolvedRec := env.postCSVImport(t, "reinvest-cash.csv", []byte(csv), previewWithActivities(t, preview.Mapping, activities, nil))
	if resolvedRec.Code != http.StatusOK {
		t.Fatalf("resolved preview status = %d body = %s", resolvedRec.Code, resolvedRec.Body.String())
	}
	resolved := decodeSemanticsResult(t, resolvedRec.Body.Bytes())
	row := semanticsRowAt(t, resolved.Rows, 2)
	if resolved.NewCount != 1 || resolved.ErrorCount != 0 || row.Status != "new" || row.NeedsActivity ||
		row.Activity != "buy" || row.Symbol != "SEMX" || row.Amount != "0.375" || row.Cash == nil || *row.Cash != "-30" {
		t.Fatalf("resolved preview = %+v row=%+v, want buy 0.375 SEMX for -30 cash", resolved, row)
	}
	commit := env.postCSVImport(t, "reinvest-cash.csv", []byte(csv), commitFields(t, preview.Mapping, activities, resolved.Version, nil))
	if commit.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", commit.Code, commit.Body.String())
	}
	saved := decodeSemanticsResult(t, commit.Body.Bytes())
	if saved.InsertedCount != 2 || saved.NewCount != 1 || saved.ErrorCount != 0 {
		t.Fatalf("saved = %+v, want trade unit and cash legs", saved)
	}
	if provider.calls() != 1 {
		t.Fatalf("inline choice/commit called provider; calls = %d", provider.calls())
	}
	var entries []model.Transaction
	if err := env.g.Where("account_id = ?", env.accountID).Find(&entries).Error; err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, e := range entries {
		if e.AssetID == symbolID {
			got["SEMX "+e.Amount.String()] = true
		} else {
			got["USD "+e.Amount.String()] = true
		}
	}
	if len(entries) != 2 || !got["SEMX 0.375"] || !got["USD -30"] {
		t.Fatalf("booked entries = %+v, want SEMX 0.375 and USD -30", got)
	}
}

// Money with a word no rule knows goes to AI with the unsettled trades, in one
// request, and equal lines are one question. What AI leaves out imports as it
// is. The same file again finds its lines, whatever AI calls them that time.
func TestImportCSVSemantics_MoneyWithAnUnknownWord(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureEquityAsset(t, env, "XYZ")
	file := []byte("Date,Description,Activity,Symbol,Quantity,Amount\n" +
		"2026-11-13,Growth ETF reinvestment,Dividend,XYZ,0.5,-20.00\n" +
		"2026-11-14,Transfer from Example Bank,Interest Income,,,5.25\n" +
		"2026-11-15,Example Bank,Online Transfer,,,-300.00\n" +
		"2026-11-16,Example Bank,Online Transfer,,,400.00\n" +
		"2026-11-17,Example Bank,Bonus,,,100.00\n" +
		"2026-11-18,Example Shop,Card Activity,,,-12.00\n" +
		"2026-12-14,Transfer from Example Bank,Interest Income,,,5.50\n" +
		"2026-12-15,Cash,Interest,,,1.25\n")
	answer := func(interest string) string {
		return mappingJSON(t, map[string]any{"activities": []any{
			map[string]any{"line": 2, "activity": "buy"}, map[string]any{"line": 3, "activity": interest},
			map[string]any{"line": 4, "activity": "withdrawal"}, map[string]any{"line": 5, "activity": "deposit"},
			map[string]any{"line": 6, "activity": "reward"},
		}})
	}
	provider := &mappingProvider{}
	provider.replySequence(answer("interest"), answer("deposit"))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
	ask := map[string]string{"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version}

	rec := env.postCSVImport(t, "words.csv", file, ask)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", rec.Code, rec.Body.String())
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	if provider.calls() != 1 || preview.NewCount != 8 || preview.ErrorCount != 0 {
		t.Fatalf("calls = %d, preview = %+v, want one request and every line ready", provider.calls(), preview)
	}
	if _, user := providerRequestParts(t, provider.allBodies()[0]); strings.Count(user[strings.Index(user, `"open_lines"`):], `"line":`) != 6 || !strings.Contains(user, `"line":8`) {
		t.Errorf("request = %s, want every line and a question for each wording", user)
	}
	activities := map[int]string{}
	for line, want := range map[int]string{2: "buy", 3: "interest", 4: "withdrawal", 5: "deposit", 6: "reward", 8: "interest"} {
		if row := semanticsRowAt(t, preview.Rows, line); row.Activity != want || !row.ActivityFromAI || row.StatedActivity != "" {
			t.Errorf("line %d = %+v, want %s read by AI", line, row, want)
		}
		activities[line] = want
	}
	if row := semanticsRowAt(t, preview.Rows, 7); row.StatedActivity != "Card Activity" || row.ActivityFromAI || row.NeedsActivity || row.Status != "new" {
		t.Errorf("line AI left out = %+v, want the file's word and no question", row)
	}
	if row := semanticsRowAt(t, preview.Rows, 9); row.Activity != "interest" || row.ActivityFromAI {
		t.Errorf("line the file explains = %+v", row)
	}

	saved := env.postCSVImport(t, "words.csv", file, commitFields(t, preview.Mapping, activities, preview.Version, nil))
	if saved.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", saved.Code, saved.Body.String())
	}
	var filed []struct{ Amount, Slug string }
	if err := env.g.Raw(`SELECT trim_scale(t.amount)::text AS amount, COALESCE(c.slug, '') AS slug FROM transactions t LEFT JOIN categories c ON c.id = t.category_id
		WHERE t.account_id = ? AND t.kind = 'flow' AND t.source = 'csv' AND t.deleted_at IS NULL`, env.accountID).Scan(&filed).Error; err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"5.25": "interest", "5.5": "interest", "1.25": "interest", "-300": "transfer", "400": "transfer", "100": "rewards", "-12": ""}
	if len(filed) != len(want) {
		t.Errorf("filed = %+v, want %d money entries", filed, len(want))
	}
	for _, row := range filed {
		if slug, ok := want[row.Amount]; !ok || slug != row.Slug {
			t.Errorf("%s is under %q, want %q", row.Amount, row.Slug, slug)
		}
	}

	for name, fields := range map[string]map[string]string{"read differently": ask, "without AI": {"commit": "false"}} {
		again := env.postCSVImport(t, "words.csv", file, fields)
		if again.Code != http.StatusOK {
			t.Fatalf("%s: status = %d body = %s", name, again.Code, again.Body.String())
		}
		got := decodeSemanticsResult(t, again.Body.Bytes())
		for _, row := range got.Rows {
			if row.Line != 2 && row.Status != "duplicate" {
				t.Errorf("%s: line %d = %+v, want it found in the ledger", name, row.Line, row)
			}
		}
	}
}
