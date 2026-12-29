package handler

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/auth"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

const mappingBrokerageCSV = `Activity for period

Trade Dt,Action,Symbol,Quantity,Price,Security Description,Net Cash
12/15/2026,Buy,ABC,2,40,"Buy Example, Inc.",-81.00
12/17/2026,Sell,ABC,-1,44,Sell Example,43.00
12/18/2026,Buy,ABC,1,41,Buy Third Example,-42.00
`

const mappingBankSplitCSV = `Booked,Particulars,Money Paid,Money Got
25/12/2026,Coffee,6.40,
03/01/2027,Salary,,2500.00
`

const mappingFlipCSV = `When,What,Charged
2026-12-01,Coffee,12.50
2026-12-02,Refund,-40.00
`

const mappingLocalCSV = `Date,Description,Amount
2026-12-01,Coffee,-4.50
2026-12-02,Paycheck,2000.00
`

const mappingBalanceCSV = `When,What,Amount,Balance
2026-12-01,Coffee,-5.00,1000.00
2026-12-02,Salary,2000.00,3000.00
2026-12-03,Rent,-1500.00,1500.00
`

const mappingAmbiguousDateCSV = `When,What,Amount
03/04/2026,Coffee,-5.00
05/06/2026,Salary,2000.00
`

const mappingBankWithIdentifiersCSV = `Account Number,Booked,Particulars,Money Paid,Money Got,Contact,Memo,Credit Card Number,Debit Card Number
1234567890,25/12/2026,Coffee,6.40,,alice@example.com,Paid from acct 9876543210.,4111111111111111,5555555555554444
0987654321,03/01/2027,Salary,,2500.00,bob@example.com,"Acct:8765432109, Ref 555-123-4567",4111111111111111,5555555555554444
`

// mappingProvider is a synthetic OpenAI-compatible receiver. It records the
// exact request bodies it gets and answers with one model text content.
type mappingProvider struct {
	mu        sync.Mutex
	bodies    []string
	status    int
	content   string
	queue     []string
	onRequest func()
}

func (p *mappingProvider) reply(content string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.content = content
}

func (p *mappingProvider) replySequence(contents ...string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = append([]string(nil), contents...)
}

func (p *mappingProvider) fail(status int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status = status
	p.content = ""
}

func (p *mappingProvider) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.bodies)
}

func (p *mappingProvider) allBodies() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.bodies...)
}

func (p *mappingProvider) server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.bodies = append(p.bodies, string(raw))
		status, content, onRequest := p.status, p.content, p.onRequest
		if len(p.queue) > 0 {
			content = p.queue[0]
			p.queue = p.queue[1:]
		}
		p.mu.Unlock()
		if onRequest != nil {
			onRequest()
		}
		if status != 0 && status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"message":"synthetic failure"}}`))
			return
		}
		envelope, _ := json.Marshal(map[string]any{
			"choices": []any{map[string]any{
				"finish_reason": "stop",
				"message":       map[string]any{"role": "assistant", "content": answerAll(raw, content)},
			}},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(envelope)
	}))
}

// answerAll adds the open lines that a test does not answer, as a model says that
// it cannot tell.
func answerAll(request []byte, content string) string {
	var body struct {
		Messages []struct {
			Content any `json:"content"`
		} `json:"messages"`
	}
	var file struct {
		Open []map[string]any `json:"open_lines"`
	}
	var answer map[string]any
	if json.Unmarshal(request, &body) != nil || len(body.Messages) < 2 || json.Unmarshal([]byte(content), &answer) != nil {
		return content
	}
	user, _ := body.Messages[1].Content.(string)
	if _, user, _ = strings.Cut(user, "{"); json.Unmarshal([]byte("{"+user), &file) != nil || len(file.Open) == 0 {
		return content
	}
	given, _ := answer["activities"].([]any)
	for _, line := range file.Open {
		if !slices.ContainsFunc(given, func(a any) bool { return a.(map[string]any)["line"] == line["line"] }) {
			given = append(given, map[string]any{"line": line["line"], "activity": ""})
		}
	}
	answer["activities"] = given
	full, _ := json.Marshal(answer)
	return string(full)
}

func mappingJSON(t *testing.T, fields map[string]any) string {
	t.Helper()
	b, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// newCSVMappingEnv is newStatementTestEnv with the asset repository wired so
// the same real import service and CSV chain run for securities accounts too.
func newCSVMappingEnv(t *testing.T, accountType string) *statementTestEnv {
	t.Helper()
	env := newStatementTestEnv(t)
	if err := env.g.Model(&model.Account{}).Where("id = ?", env.accountID).Update("account_type", accountType).Error; err != nil {
		t.Fatalf("set account type: %v", err)
	}
	svc := service.NewTransactionService(
		repository.NewTransactionRepository(env.g),
		repository.NewAccountRepository(env.g),
		repository.NewCategoryRepository(env.g),
	).WithJobRepo(repository.NewIngestionJobRepository(env.g)).
		WithStatementPositions(env.g, repository.NewAssetRepository(env.g))
	h := NewTransactionHandler(svc).WithGlobalAI(env.gsvc)
	r := gin.New()
	api := r.Group("/api/v1")
	api.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(auth.WithUser(c.Request.Context(), env.userID))
		c.Next()
	})
	h.Register(api)
	env.svc, env.h, env.router = svc, h, r
	return env
}

// ensureEquityAsset gives a synthetic security so a preview of its trades
// resolves the symbol; the asset is removed when this test created it.
func ensureEquityAsset(t *testing.T, env *statementTestEnv, symbol string) {
	t.Helper()
	assets := repository.NewAssetRepository(env.g)
	existing, err := assets.GetBySymbolKind(t.Context(), symbol, model.AssetKindEquity)
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("look up %s: %v", symbol, err)
	}
	asset, err := assets.EnsureBySymbolKind(t.Context(), symbol, model.AssetKindEquity, symbol)
	if err != nil {
		t.Fatalf("ensure %s asset: %v", symbol, err)
	}
	if existing == nil {
		t.Cleanup(func() { env.g.Unscoped().Delete(&model.Asset{}, asset.ID) })
	}
}

// postCSVImport takes a CSV through the import dialog.
func (e *statementTestEnv) postCSVImport(t *testing.T, filename string, data []byte, fields map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	do := func(req *http.Request) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		e.router.ServeHTTP(rec, req)
		return rec
	}
	return statementfile.Upload(t, do, e.accountID, filename, data, fields)
}

func codeIn(rec *httptest.ResponseRecorder) string {
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return body.Code
}

type csvImportRow struct {
	Line        int     `json:"line"`
	Date        string  `json:"date"`
	Amount      string  `json:"amount"`
	Cash        *string `json:"cash"`
	Activity    string  `json:"activity"`
	Symbol      string  `json:"symbol"`
	Description string  `json:"description"`
	Status      string  `json:"status"`
	Error       string  `json:"error"`
}

type csvImportResult struct {
	Committed      bool                    `json:"committed"`
	InsertedCount  int                     `json:"inserted_count"`
	TotalRows      int                     `json:"total_rows"`
	NewCount       int                     `json:"new_count"`
	DuplicateCount int                     `json:"duplicate_count"`
	ErrorCount     int                     `json:"error_count"`
	Mapping        ingestion.ColumnMapping `json:"mapping"`
	Headers        []string                `json:"headers"`
	Samples        []ingestion.SampleRow   `json:"samples"`
	Rows           []csvImportRow          `json:"rows"`
}

type csvUnmappable struct {
	Code      string                   `json:"code"`
	Error     string                   `json:"error"`
	Headers   []string                 `json:"headers"`
	Missing   []string                 `json:"missing"`
	Samples   []ingestion.SampleRow    `json:"samples"`
	Mapping   *ingestion.ColumnMapping `json:"mapping"`
	AskedAI   bool                     `json:"asked_ai"`
	AIFailure string                   `json:"ai_failure"`
}

func decodeImportResult(t *testing.T, rec *httptest.ResponseRecorder) csvImportResult {
	t.Helper()
	var env struct {
		Data csvImportResult `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode import result: %v body=%s", err, rec.Body.String())
	}
	return env.Data
}

func decodeUnmappable(t *testing.T, rec *httptest.ResponseRecorder) csvUnmappable {
	t.Helper()
	var out csvUnmappable
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode unmappable: %v body=%s", err, rec.Body.String())
	}
	return out
}

func rowByLine(t *testing.T, rows []csvImportRow, line int) csvImportRow {
	t.Helper()
	for _, r := range rows {
		if r.Line == line {
			return r
		}
	}
	t.Fatalf("line %d not in rows: %+v", line, rows)
	return csvImportRow{}
}

func TestImportCSVMapping_BrokerageAIThenCommitWithoutSecondCall(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	ensureEquityAsset(t, env, "ABC")

	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{
		"date": "Trade Dt", "date_format": "MM/DD/YYYY", "description": "Security Description",
		"amount": "Net Cash", "debit": "", "credit": "", "activity": "Action", "symbol": "Symbol",
		"quantity": "Quantity", "balance": "",
	}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	// One preview click with consent: the fake provider suggests the mapping
	// and the normal preview appears directly.
	preview := env.postCSVImport(t, "etrade-activity.csv", []byte(mappingBrokerageCSV), map[string]string{
		"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version,
	})
	if preview.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", preview.Code, preview.Body.String())
	}
	if provider.calls() != 1 {
		t.Fatalf("provider calls after preview = %d, want 1", provider.calls())
	}
	// Only the headings and a few data rows were sent, in one request: no
	// preamble, filename, account name or credential.
	sent := provider.allBodies()[0]
	for _, want := range []string{"Trade Dt", "Buy Example, Inc.", "Sell Example", "-81.00", "43.00", "headers", "rows"} {
		if !strings.Contains(sent, want) {
			t.Errorf("request to provider is missing %q: %s", want, sent)
		}
	}
	for _, unwanted := range []string{"Activity for period", "etrade-activity.csv", "stmt-account-", "synthetic-key", "secret-key"} {
		if strings.Contains(sent, unwanted) {
			t.Errorf("request to provider leaked %q: %s", unwanted, sent)
		}
	}

	got := decodeImportResult(t, preview)
	if got.Mapping.Date != "Trade Dt" || got.Mapping.DateFormat != "MM/DD/YYYY" || got.Mapping.Amount != "Net Cash" ||
		got.Mapping.Description != "Security Description" || got.Mapping.Activity != "Action" ||
		got.Mapping.Symbol != "Symbol" || got.Mapping.Quantity != "Quantity" {
		t.Errorf("mapping = %+v", got.Mapping)
	}
	if len(got.Rows) != 3 || len(got.Samples) != 3 {
		t.Fatalf("rows=%d samples=%d, want 3 and 3", len(got.Rows), len(got.Samples))
	}
	if got.Samples[0].Line != 4 || got.Samples[0].Values[5] != "Buy Example, Inc." || got.Samples[1].Values[0] != "12/17/2026" {
		t.Errorf("samples = %+v", got.Samples)
	}
	buy := rowByLine(t, got.Rows, 4)
	if buy.Error != "" || buy.Status != "new" || buy.Date[:10] != "2026-12-15" || buy.Activity != "buy" || buy.Symbol != "ABC" ||
		buy.Amount != "2" || buy.Cash == nil || *buy.Cash != "-81" || buy.Description != "Buy Example, Inc." {
		t.Errorf("buy row = %+v", buy)
	}
	sell := rowByLine(t, got.Rows, 5)
	if sell.Error != "" || sell.Status != "new" || sell.Date[:10] != "2026-12-17" || sell.Activity != "sell" || sell.Symbol != "ABC" ||
		sell.Amount != "-1" || sell.Cash == nil || *sell.Cash != "43" {
		t.Errorf("sell row = %+v", sell)
	}

	// Saving sends the confirmed mapping; the provider is not asked again.
	fields := map[string]string{
		"commit": "true", "ai_mapping": "true", "config_version": version,
		"date_col": "Trade Dt", "date_format": "MM/DD/YYYY", "amount_col": "Net Cash",
		"description_col": "Security Description", "activity_col": "Action",
		"symbol_col": "Symbol", "quantity_col": "Quantity",
	}
	saved := env.postCSVImport(t, "etrade-activity.csv", []byte(mappingBrokerageCSV), fields)
	if saved.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", saved.Code, saved.Body.String())
	}
	if provider.calls() != 1 {
		t.Fatalf("provider calls after commit = %d, want 1", provider.calls())
	}
	committed := decodeImportResult(t, saved)
	if !committed.Committed || committed.ErrorCount != 0 {
		t.Fatalf("commit = %+v", committed)
	}
	if got, want := committed.Mapping, got.Mapping; got.Date != want.Date || got.DateFormat != want.DateFormat || got.Amount != want.Amount {
		t.Errorf("commit mapping = %+v, preview mapping = %+v", got, want)
	}
	for _, line := range []int{4, 5} {
		before, after := rowByLine(t, got.Rows, line), rowByLine(t, committed.Rows, line)
		if before.Date != after.Date || before.Amount != after.Amount || before.Activity != after.Activity || before.Description != after.Description {
			t.Errorf("line %d changed from preview to save: %+v -> %+v", line, before, after)
		}
	}
	var live int64
	if err := env.g.Model(&model.Transaction{}).Where("account_id = ?", env.accountID).Count(&live).Error; err != nil {
		t.Fatal(err)
	}
	if live == 0 {
		t.Fatal("commit wrote no transactions")
	}

	// Replaying the same save does not add rows or call the provider.
	again := env.postCSVImport(t, "etrade-activity.csv", []byte(mappingBrokerageCSV), fields)
	if again.Code != http.StatusOK {
		t.Fatalf("replay status = %d body = %s", again.Code, again.Body.String())
	}
	replayed := decodeImportResult(t, again)
	if replayed.InsertedCount != 0 {
		t.Errorf("replay inserted %d rows, want 0", replayed.InsertedCount)
	}
	var afterReplay int64
	if err := env.g.Model(&model.Transaction{}).Where("account_id = ?", env.accountID).Count(&afterReplay).Error; err != nil {
		t.Fatal(err)
	}
	if afterReplay != live {
		t.Errorf("replay changed transaction count from %d to %d", live, afterReplay)
	}
	if provider.calls() != 1 {
		t.Errorf("provider calls after replay = %d, want 1", provider.calls())
	}
}

func TestImportCSVMapping_BankSplitDayMonthPreviewCommitReplay(t *testing.T) {
	env := newCSVMappingEnv(t, "checking")
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{
		"date": "Booked", "date_format": "DD/MM/YYYY", "description": "Particulars",
		"amount": "", "debit": "Money Paid", "credit": "Money Got",
		"activity": "", "symbol": "", "quantity": "", "balance": "",
	}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	preview := env.postCSVImport(t, "union-bank.csv", []byte(mappingBankSplitCSV), map[string]string{
		"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version,
	})
	if preview.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", preview.Code, preview.Body.String())
	}
	if provider.calls() != 1 {
		t.Fatalf("provider calls after preview = %d, want 1", provider.calls())
	}
	got := decodeImportResult(t, preview)
	if got.Mapping.DateFormat != "DD/MM/YYYY" || got.Mapping.Debit != "Money Paid" || got.Mapping.Credit != "Money Got" || got.Mapping.Amount != "" {
		t.Errorf("mapping = %+v", got.Mapping)
	}
	if len(got.Rows) != 2 {
		t.Fatalf("rows = %+v", got.Rows)
	}
	first, second := rowByLine(t, got.Rows, 2), rowByLine(t, got.Rows, 3)
	if first.Error != "" || first.Date[:10] != "2026-12-25" || first.Amount != "-6.4" || first.Description != "Coffee" {
		t.Errorf("row 1 = %+v", first)
	}
	if second.Error != "" || second.Date[:10] != "2027-01-03" || second.Amount != "2500" || second.Description != "Salary" {
		t.Errorf("row 2 = %+v", second)
	}

	fields := map[string]string{
		"commit": "true", "ai_mapping": "true", "config_version": version,
		"date_col": "Booked", "date_format": "DD/MM/YYYY", "debit_col": "Money Paid", "credit_col": "Money Got",
		"description_col": "Particulars",
	}
	saved := env.postCSVImport(t, "union-bank.csv", []byte(mappingBankSplitCSV), fields)
	if saved.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", saved.Code, saved.Body.String())
	}
	committed := decodeImportResult(t, saved)
	if !committed.Committed || committed.ErrorCount != 0 || committed.InsertedCount != 2 {
		t.Fatalf("commit = %+v", committed)
	}
	for _, line := range []int{2, 3} {
		b, a := rowByLine(t, got.Rows, line), rowByLine(t, committed.Rows, line)
		if b.Date != a.Date || b.Amount != a.Amount || b.Description != a.Description {
			t.Errorf("line %d differs between preview and save: %+v -> %+v", line, b, a)
		}
	}
	if provider.calls() != 1 {
		t.Errorf("provider calls after commit = %d, want 1", provider.calls())
	}

	again := env.postCSVImport(t, "union-bank.csv", []byte(mappingBankSplitCSV), fields)
	if again.Code != http.StatusOK {
		t.Fatalf("replay status = %d body = %s", again.Code, again.Body.String())
	}
	replayed := decodeImportResult(t, again)
	if replayed.InsertedCount != 0 || replayed.DuplicateCount != 2 {
		t.Errorf("replay = %+v, want 2 duplicates and 0 inserted", replayed)
	}
	if provider.calls() != 1 {
		t.Errorf("provider calls after replay = %d, want 1", provider.calls())
	}
}

func TestImportCSVMapping_FlipSignAppliedOnce(t *testing.T) {
	env := newCSVMappingEnv(t, "checking")
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{
		"date": "When", "date_format": "YYYY-MM-DD", "description": "What",
		"amount": "Charged", "debit": "", "credit": "", "activity": "", "symbol": "",
		"quantity": "", "balance": "", "money_out": "12.50", "money_in": "-40.00",
	}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	preview := env.postCSVImport(t, "card.csv", []byte(mappingFlipCSV), map[string]string{
		"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version,
	})
	if preview.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", preview.Code, preview.Body.String())
	}
	got := decodeImportResult(t, preview)
	if !got.Mapping.FlipSign {
		t.Errorf("preview mapping did not keep flip_sign: %+v", got.Mapping)
	}
	if first := rowByLine(t, got.Rows, 2); first.Amount != "-12.5" {
		t.Errorf("preview first amount = %s, want -12.5", first.Amount)
	}
	if second := rowByLine(t, got.Rows, 3); second.Amount != "40" {
		t.Errorf("preview second amount = %s, want 40", second.Amount)
	}

	fields := map[string]string{
		"commit": "true", "date_col": "When", "date_format": "YYYY-MM-DD", "amount_col": "Charged",
		"description_col": "What", "flip_sign": "true",
	}
	saved := env.postCSVImport(t, "card.csv", []byte(mappingFlipCSV), fields)
	if saved.Code != http.StatusOK {
		t.Fatalf("commit status = %d body = %s", saved.Code, saved.Body.String())
	}
	committed := decodeImportResult(t, saved)
	if !committed.Committed || committed.ErrorCount != 0 {
		t.Fatalf("commit = %+v", committed)
	}
	for _, line := range []int{2, 3} {
		if a, b := rowByLine(t, got.Rows, line).Amount, rowByLine(t, committed.Rows, line).Amount; a != b {
			t.Errorf("line %d preview %s != saved %s (sign flipped twice?)", line, a, b)
		}
	}
	var coffee, refund model.Transaction
	if err := env.g.Where("account_id = ? AND description = ?", env.accountID, "Coffee").First(&coffee).Error; err != nil {
		t.Fatal(err)
	}
	if err := env.g.Where("account_id = ? AND description = ?", env.accountID, "Refund").First(&refund).Error; err != nil {
		t.Fatal(err)
	}
	if coffee.Amount.String() != "-12.5" || refund.Amount.String() != "40" {
		t.Errorf("saved amounts = %s, %s; want -12.5, 40", coffee.Amount, refund.Amount)
	}
	if provider.calls() != 1 {
		t.Errorf("provider calls = %d, want 1", provider.calls())
	}
}

func TestImportCSVMapping_LocalSuccessNoAIAndCommitNoAI(t *testing.T) {
	env := newCSVMappingEnv(t, "checking")
	provider := &mappingProvider{}
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	preview := env.postCSVImport(t, "known.csv", []byte(mappingLocalCSV), map[string]string{
		"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version,
	})
	if preview.Code != http.StatusOK {
		t.Fatalf("preview status = %d body = %s", preview.Code, preview.Body.String())
	}
	if provider.calls() != 0 {
		t.Fatalf("provider called %d times for a locally recognised file", provider.calls())
	}
	got := decodeImportResult(t, preview)
	if got.Mapping.Date != "Date" || got.Mapping.Amount != "Amount" || len(got.Samples) != 2 {
		t.Errorf("preview = %+v", got)
	}
	commit := env.postCSVImport(t, "known.csv", []byte(mappingLocalCSV), map[string]string{
		"commit": "true", "ai_mapping": "true", "config_version": version,
	})
	if commit.Code != http.StatusOK || provider.calls() != 0 {
		t.Fatalf("commit status=%d provider calls=%d", commit.Code, provider.calls())
	}
}

func TestImportCSVMapping_UnconfiguredAILeavesManualWithSamples(t *testing.T) {
	env := newCSVMappingEnv(t, "checking")
	rec := env.postCSVImport(t, "unknown.csv", []byte(mappingBankSplitCSV), map[string]string{
		"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": env.settingsVersion(t),
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	u := decodeUnmappable(t, rec)
	if u.Code != "IMPORT_UNMAPPABLE" || len(u.Samples) != 2 || u.Mapping != nil {
		t.Fatalf("unmappable = %+v", u)
	}
	if u.Samples[0].Values[1] != "Coffee" || u.Samples[1].Values[3] != "2500.00" {
		t.Errorf("samples = %+v", u.Samples)
	}
	// No AI needed to finish by hand, and the preview then succeeds.
	manual := env.postCSVImport(t, "unknown.csv", []byte(mappingBankSplitCSV), map[string]string{
		"commit": "false", "date_col": "Booked", "date_format": "DD/MM/YYYY",
		"debit_col": "Money Paid", "credit_col": "Money Got", "description_col": "Particulars",
	})
	if manual.Code != http.StatusOK {
		t.Fatalf("manual status = %d body = %s", manual.Code, manual.Body.String())
	}
	m := decodeImportResult(t, manual)
	if len(m.Rows) != 2 || rowByLine(t, m.Rows, 2).Date[:10] != "2026-12-25" || rowByLine(t, m.Rows, 2).Amount != "-6.4" {
		t.Errorf("manual preview rows = %+v", m.Rows)
	}
}

func TestImportCSVMapping_ProviderFailureFallsBackToManual(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fail   bool
		status int
		reply  string
	}{
		{"http 500", true, http.StatusInternalServerError, ""},
		{"garbage reply", false, 0, "I cannot help with that"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newCSVMappingEnv(t, "checking")
			provider := &mappingProvider{}
			if tc.fail {
				provider.fail(tc.status)
			} else {
				provider.reply(tc.reply)
			}
			srv := provider.server(t)
			defer srv.Close()
			_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

			rec := env.postCSVImport(t, "unknown.csv", []byte(mappingBankSplitCSV), map[string]string{
				"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version,
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
			}
			u := decodeUnmappable(t, rec)
			if u.Code != "IMPORT_UNMAPPABLE" || len(u.Samples) != 2 || !u.AskedAI || u.AIFailure == "" {
				t.Fatalf("unmappable = %+v", u)
			}
			if provider.calls() != 1 {
				t.Fatalf("provider calls = %d, want 1", provider.calls())
			}
			// Manual follow-up uses the columns already chosen and asks no AI.
			manual := env.postCSVImport(t, "unknown.csv", []byte(mappingBankSplitCSV), map[string]string{
				"commit": "false", "date_col": "Booked", "date_format": "DD/MM/YYYY",
				"debit_col": "Money Paid", "credit_col": "Money Got", "description_col": "Particulars",
			})
			if manual.Code != http.StatusOK {
				t.Fatalf("manual status = %d body = %s", manual.Code, manual.Body.String())
			}
			if provider.calls() != 1 {
				t.Errorf("manual preview called provider again: %d calls", provider.calls())
			}
		})
	}
}

func TestImportCSVMapping_StaleSettingsDoesNotSend(t *testing.T) {
	env := newCSVMappingEnv(t, "checking")
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{"date": "Booked", "date_format": "DD/MM/YYYY"}))
	srv := provider.server(t)
	defer srv.Close()
	_, _ = env.bindExtraction(t, srv.URL, "mock-mapping")

	rec := env.postCSVImport(t, "unknown.csv", []byte(mappingBankSplitCSV), map[string]string{
		"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": "stale-version",
	})
	if rec.Code != http.StatusConflict || codeIn(rec) != "AI_TARGET_CHANGED" {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if provider.calls() != 0 {
		t.Errorf("provider called %d times with stale settings", provider.calls())
	}
}

func TestImportCSVMapping_PriceNotAcceptedAsAmountKeepsTrustedColumns(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	ensureEquityAsset(t, env, "ABC")
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{
		"date": "Trade Dt", "date_format": "MM/DD/YYYY", "description": "Security Description",
		"amount": "Price", "debit": "", "credit": "", "activity": "Action", "symbol": "Symbol",
		"quantity": "Quantity", "balance": "",
	}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	rec := env.postCSVImport(t, "brokerage.csv", []byte(mappingBrokerageCSV), map[string]string{
		"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	u := decodeUnmappable(t, rec)
	if u.Code != "IMPORT_UNMAPPABLE" || !u.AskedAI || u.AIFailure != "" {
		t.Fatalf("unmappable = %+v", u)
	}
	if u.Mapping == nil || u.Mapping.Date != "Trade Dt" || u.Mapping.DateFormat != "MM/DD/YYYY" ||
		u.Mapping.Description != "Security Description" || u.Mapping.Activity != "Action" || u.Mapping.Amount != "" {
		t.Fatalf("partial mapping = %+v", u.Mapping)
	}
	if len(u.Missing) != 1 || u.Missing[0] != "amount" {
		t.Errorf("missing = %v, want [amount]", u.Missing)
	}
	if len(u.Samples) != 3 {
		t.Errorf("samples = %+v", u.Samples)
	}
	// The person fills in only the amount; the preview succeeds without AI.
	manual := env.postCSVImport(t, "brokerage.csv", []byte(mappingBrokerageCSV), map[string]string{
		"commit": "false", "date_col": "Trade Dt", "date_format": "MM/DD/YYYY", "amount_col": "Net Cash",
		"description_col": "Security Description", "activity_col": "Action", "symbol_col": "Symbol", "quantity_col": "Quantity",
	})
	if manual.Code != http.StatusOK {
		t.Fatalf("manual status = %d body = %s", manual.Code, manual.Body.String())
	}
	m := decodeImportResult(t, manual)
	if m.ErrorCount != 0 || rowByLine(t, m.Rows, 4).Cash == nil || *rowByLine(t, m.Rows, 4).Cash != "-81" {
		t.Errorf("manual preview = %+v", m.Rows)
	}
	if provider.calls() != 1 {
		t.Errorf("provider calls = %d, want 1", provider.calls())
	}
}

func TestImportCSVMapping_RedactsIdentifiersAndRecordsConsentBeforeSend(t *testing.T) {
	env := newCSVMappingEnv(t, "checking")
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{
		"date": "Booked", "date_format": "DD/MM/YYYY", "description": "Particulars",
		"amount": "", "debit": "Money Paid", "credit": "Money Got",
		"activity": "", "symbol": "", "quantity": "", "balance": "",
	}))
	srv := provider.server(t)
	defer srv.Close()
	connID, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	checked := make(chan struct{}, 1)
	provider.onRequest = func() {
		var audit model.IngestionJob
		if err := env.g.Where("user_id = ? AND source = ?", env.userID, "csv").First(&audit).Error; err != nil {
			t.Errorf("consent audit missing before provider request: %v", err)
			return
		}
		if audit.ConsentedAt == nil || audit.Status != "processing" || audit.DispatchState != "may_have_sent" ||
			audit.TargetConnection == nil || *audit.TargetConnection != connID ||
			audit.TargetConfigHash == nil || *audit.TargetConfigHash != version ||
			audit.AccountID == nil || *audit.AccountID != env.accountID {
			t.Errorf("consent audit before send = %+v", audit)
			return
		}
		checked <- struct{}{}
	}

	rec := env.postCSVImport(t, "bank.csv", []byte(mappingBankWithIdentifiersCSV), map[string]string{
		"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	select {
	case <-checked:
	default:
		t.Fatal("provider received a request without an audited consent row already stored")
	}
	if provider.calls() != 1 {
		t.Fatalf("provider calls = %d, want 1", provider.calls())
	}
	sent := provider.allBodies()[0]
	for _, leaked := range []string{
		"1234567890", "0987654321", "alice@example.com", "bob@example.com",
		"9876543210", "8765432109", "555-123-4567", "Account Number", "Contact",
		"Credit Card Number", "Debit Card Number", "4111111111111111", "5555555555554444",
	} {
		if strings.Contains(sent, leaked) {
			t.Errorf("request leaked %q: %s", leaked, sent)
		}
	}
	for _, want := range []string{"Booked", "Particulars", "Money Paid", "Money Got", "Coffee", "6.40", "25/12/2026", "Salary", "2500.00", "[redacted]"} {
		if !strings.Contains(sent, want) {
			t.Errorf("request is missing %q: %s", want, sent)
		}
	}

	got := decodeImportResult(t, rec)
	if got.Mapping.Date != "Booked" || got.Mapping.DateFormat != "DD/MM/YYYY" ||
		got.Mapping.Debit != "Money Paid" || got.Mapping.Credit != "Money Got" || got.Mapping.Description != "Particulars" {
		t.Errorf("mapping = %+v", got.Mapping)
	}
	if len(got.Rows) != 2 || rowByLine(t, got.Rows, 2).Amount != "-6.4" || rowByLine(t, got.Rows, 3).Amount != "2500" {
		t.Errorf("rows = %+v", got.Rows)
	}
	// The owner's own preview still shows the original local sample values.
	if len(got.Samples) != 2 || got.Samples[0].Values[0] != "1234567890" || got.Samples[0].Values[5] != "alice@example.com" ||
		got.Samples[0].Values[6] != "Paid from acct 9876543210." || got.Samples[1].Values[6] != "Acct:8765432109, Ref 555-123-4567" {
		t.Errorf("preview samples = %+v", got.Samples)
	}
	var audit model.IngestionJob
	if err := env.g.Where("user_id = ? AND source = ?", env.userID, "csv").First(&audit).Error; err != nil {
		t.Fatalf("consent audit after answer: %v", err)
	}
	if audit.DispatchState != "received" || audit.ConsentedAt == nil || audit.Provider == nil || *audit.Provider != "openai" {
		t.Errorf("consent audit after answer = %+v", audit)
	}
	history, err := env.svc.ListImportHistory(t.Context(), env.userID, env.accountID)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	if len(history) != 0 {
		t.Errorf("column-help audit appeared in import history: %+v", history)
	}
}

func TestImportCSVMapping_AccountNotVisibleSendsNothing(t *testing.T) {
	env := newCSVMappingEnv(t, "checking")
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{
		"date": "Booked", "date_format": "DD/MM/YYYY", "description": "Particulars",
		"debit": "Money Paid", "credit": "Money Got",
	}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
	if err := env.g.Model(&model.Account{}).Where("id = ?", env.accountID).Update("is_active", false).Error; err != nil {
		t.Fatalf("hide account: %v", err)
	}

	rec := env.postCSVImport(t, "bank.csv", []byte(mappingBankSplitCSV), map[string]string{
		"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Code != "ACCOUNT_NOT_FOUND" {
		t.Fatalf("error body = %s (decode %v), want ACCOUNT_NOT_FOUND", rec.Body.String(), err)
	}
	if provider.calls() != 0 {
		t.Errorf("provider called %d times for a hidden account", provider.calls())
	}
	var audits int64
	if err := env.g.Model(&model.IngestionJob{}).Where("user_id = ?", env.userID).Count(&audits).Error; err != nil {
		t.Fatal(err)
	}
	if audits != 0 {
		t.Errorf("audit rows for a hidden account = %d, want 0", audits)
	}
}

func TestImportCSVMapping_MissingConsentSendsNothing(t *testing.T) {
	env := newCSVMappingEnv(t, "checking")
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{
		"date": "Booked", "date_format": "DD/MM/YYYY", "description": "Particulars",
		"debit": "Money Paid", "credit": "Money Got",
	}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	rec := env.postCSVImport(t, "bank.csv", []byte(mappingBankSplitCSV), map[string]string{
		"commit": "false", "ai_mapping": "true", "config_version": version,
	})
	if u := decodeUnmappable(t, rec); rec.Code != http.StatusBadRequest || u.AskedAI || len(u.Samples) != 2 {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	if provider.calls() != 0 {
		t.Errorf("provider called %d times without consent", provider.calls())
	}
	if jobs := aiReadings(t, env); len(jobs) != 0 {
		t.Errorf("readings with AI without consent = %+v", jobs)
	}
}

func TestImportCSVMapping_RunningBalanceIsNotAcceptedAsAmount(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply map[string]any
	}{
		{"balance proposed as amount", map[string]any{
			"date": "When", "date_format": "YYYY-MM-DD", "description": "What",
			"amount": "Balance", "balance": "",
		}},
		{"amount and balance swapped", map[string]any{
			"date": "When", "date_format": "YYYY-MM-DD", "description": "What",
			"amount": "Balance", "balance": "Amount",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newCSVMappingEnv(t, "checking")
			provider := &mappingProvider{}
			provider.reply(mappingJSON(t, tc.reply))
			srv := provider.server(t)
			defer srv.Close()
			_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

			rec := env.postCSVImport(t, "bank-balance.csv", []byte(mappingBalanceCSV), map[string]string{
				"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version,
			})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
			}
			u := decodeUnmappable(t, rec)
			if u.Code != "IMPORT_UNMAPPABLE" || !u.AskedAI || u.AIFailure != "" ||
				u.Mapping == nil || u.Mapping.Date != "When" || u.Mapping.Description != "What" ||
				u.Mapping.Amount != "" || u.Mapping.Balance != "" || !slices.Contains(u.Missing, "amount") {
				t.Fatalf("unmappable = %+v", u)
			}
			manual := env.postCSVImport(t, "bank-balance.csv", []byte(mappingBalanceCSV), map[string]string{
				"commit": "false", "date_col": "When", "date_format": "YYYY-MM-DD",
				"amount_col": "Amount", "description_col": "What",
			})
			if manual.Code != http.StatusOK {
				t.Fatalf("manual status = %d body = %s", manual.Code, manual.Body.String())
			}
			m := decodeImportResult(t, manual)
			if len(m.Rows) != 3 || m.ErrorCount != 0 {
				t.Fatalf("manual rows = %+v", m.Rows)
			}
			if rowByLine(t, m.Rows, 2).Amount != "-5" || rowByLine(t, m.Rows, 3).Amount != "2000" || rowByLine(t, m.Rows, 4).Amount != "-1500" {
				t.Errorf("manual amounts = %+v", m.Rows)
			}
			if provider.calls() != 1 {
				t.Errorf("provider calls = %d, want 1", provider.calls())
			}
		})
	}
}

func TestImportCSVMapping_AmbiguousDateOrderGoesManual(t *testing.T) {
	env := newCSVMappingEnv(t, "checking")
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{
		"date": "When", "date_format": "MM/DD/YYYY", "description": "What",
		"amount": "Amount", "balance": "",
	}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	rec := env.postCSVImport(t, "ambiguous.csv", []byte(mappingAmbiguousDateCSV), map[string]string{
		"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	u := decodeUnmappable(t, rec)
	if u.Code != "IMPORT_UNMAPPABLE" || !u.AskedAI || u.AIFailure != "" ||
		u.Mapping == nil || u.Mapping.Date != "" || u.Mapping.DateFormat != "" ||
		u.Mapping.Amount != "Amount" || u.Mapping.Description != "What" || !slices.Contains(u.Missing, "date") {
		t.Fatalf("unmappable = %+v", u)
	}
	manual := env.postCSVImport(t, "ambiguous.csv", []byte(mappingAmbiguousDateCSV), map[string]string{
		"commit": "false", "date_col": "When", "date_format": "MM/DD/YYYY",
		"amount_col": "Amount", "description_col": "What",
	})
	if manual.Code != http.StatusOK {
		t.Fatalf("manual status = %d body = %s", manual.Code, manual.Body.String())
	}
	m := decodeImportResult(t, manual)
	if len(m.Rows) != 2 || rowByLine(t, m.Rows, 2).Date[:10] != "2026-03-04" || rowByLine(t, m.Rows, 3).Date[:10] != "2026-05-06" {
		t.Errorf("manual rows = %+v", m.Rows)
	}
	if provider.calls() != 1 {
		t.Errorf("provider calls = %d, want 1", provider.calls())
	}
}

func TestImportCSVMapping_ManualWithoutAIHasSamplesAndWorks(t *testing.T) {
	env := newCSVMappingEnv(t, "checking")
	rec := env.postCSVImport(t, "unknown.csv", []byte(mappingBankSplitCSV), map[string]string{"commit": "false"})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", rec.Code)
	}
	u := decodeUnmappable(t, rec)
	if len(u.Samples) != 2 || u.Samples[0].Values[0] != "25/12/2026" || u.Samples[0].Values[2] != "6.40" || u.Samples[0].Values[3] != "" {
		t.Errorf("samples = %+v", u.Samples)
	}
	manual := env.postCSVImport(t, "unknown.csv", []byte(mappingBankSplitCSV), map[string]string{
		"commit": "false", "date_col": "Booked", "date_format": "DD/MM/YYYY",
		"debit_col": "Money Paid", "credit_col": "Money Got", "description_col": "Particulars",
	})
	if manual.Code != http.StatusOK {
		t.Fatalf("manual status = %d body = %s", manual.Code, manual.Body.String())
	}
	m := decodeImportResult(t, manual)
	if len(m.Rows) != 2 || rowByLine(t, m.Rows, 2).Amount != "-6.4" || rowByLine(t, m.Rows, 3).Amount != "2500" {
		t.Errorf("rows = %+v", m.Rows)
	}
}

// A file of units can have familiar headings except for the ones that say what
// a line did and for how much. A sale would then look like a purchase.
func TestImportCSVMapping_CompletesAFileOfUnits(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureEquityAsset(t, env, "XYZ")
	csv := []byte("Date,Kind,Symbol,Description,Quantity,Price,Venue,Value moved,Contact\n" +
		"2026-03-02 10:30:00,Purchase,XYZ,Example Growth,4,5.00,,-20.00,alice@example.com\n" +
		"2026-03-03 11:00:00,Disposal,XYZ,Example Growth,1,6.00,,6.00,alice@example.com\n")
	provider := &mappingProvider{}
	provider.replySequence(
		mappingJSON(t, map[string]any{
			"date": "Kind", "date_format": "", "description": "", "amount": "Value moved", "debit": "", "credit": "",
			"activity": "Kind", "symbol": "", "quantity": "", "balance": "",
		}),
		mappingJSON(t, map[string]any{"activities": []any{
			map[string]any{"line": 2, "activity": "buy"}, map[string]any{"line": 3, "activity": "sell"},
		}}),
	)
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")

	env.postCSVImport(t, "units.csv", csv, map[string]string{"commit": "false", "ai_mapping": "true", "ai_activity": "true", "config_version": version})
	if provider.calls() != 0 {
		t.Fatalf("calls without consent = %d", provider.calls())
	}
	rec := env.postCSVImport(t, "units.csv", csv, map[string]string{"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version})
	if rec.Code != http.StatusOK || provider.calls() != 2 {
		t.Fatalf("status = %d calls = %d body = %s", rec.Code, provider.calls(), rec.Body.String())
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	if m := preview.Mapping; m.Date != "Date" || m.Symbol != "Symbol" || m.Quantity != "Quantity" || m.Activity != "Kind" || m.Amount != "Value moved" {
		t.Errorf("mapping = %+v", m)
	}
	buy, sell := semanticsRowAt(t, preview.Rows, 2), semanticsRowAt(t, preview.Rows, 3)
	if preview.NewCount != 2 || buy.Amount != "4" || *buy.Cash != "-20" || sell.Amount != "-1" || *sell.Cash != "6" {
		t.Errorf("rows = %+v", preview.Rows)
	}
	bodies := provider.allBodies()
	if _, user := providerRequestParts(t, bodies[0]); strings.Contains(user, "alice@example.com") {
		t.Errorf("mapping request leaked a contact: %s", user)
	}
	if _, user := providerRequestParts(t, bodies[1]); !strings.Contains(user, `"Price":"5.00"`) || strings.Contains(user, "Contact") || strings.Contains(user, "alice@example.com") {
		t.Errorf("activity request should have every column but the contact: %s", user)
	}

	// The import replays the columns and the answers without AI.
	answers := map[int]string{}
	for _, row := range preview.Rows {
		if row.ActivityFromAI {
			answers[row.Line] = row.Activity
		}
	}
	saved := env.postCSVImport(t, "units.csv", csv, commitFields(t, preview.Mapping, answers, preview.Version, nil))
	if saved.Code != http.StatusOK || provider.calls() != 2 {
		t.Fatalf("import = %d calls = %d body = %s", saved.Code, provider.calls(), saved.Body.String())
	}
}

// AI can tell that a line is a purchase. Without its units it stays a question.
func TestImportCSVMapping_TradeWithoutUnitsStaysOpen(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureEquityAsset(t, env, "XYZ")
	csv := []byte("Date,Description,Activity,Symbol,Quantity,Amount\n2026-03-02,Purchase of 4 at 5.00,Open,XYZ,,-20.00\n2026-03-03,XYZ,dividend,XYZ,,1.00\n")
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{"activities": []any{map[string]any{"line": 2, "activity": "buy"}}}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
	rec := env.postCSVImport(t, "no-units.csv", csv, map[string]string{"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	row := semanticsRowAt(t, preview.Rows, 2)
	if preview.NewCount != 1 || !strings.Contains(row.Error, "prints no units") {
		t.Errorf("preview = %+v", preview)
	}
	// What the file prints is money, not a number of units.
	if row.Symbol != "" || row.Amount != "-20" || row.Description != "Purchase of 4 at 5.00 (XYZ)" {
		t.Errorf("row = %+v", row)
	}
}

// The words of a line can stand in a column that has no meaning of its own in
// the mapping. AI has to see it to tell a purchase from a sale.
func TestImportCSVMapping_DirectionInAnotherColumn(t *testing.T) {
	env := newCSVMappingEnv(t, "investment")
	cleanupAccountAssets(t, env, "XYZ")
	ensureEquityAsset(t, env, "XYZ")
	csv := []byte("Date,Activity,Way,Symbol,Quantity,Amount,Description,Account number\n" +
		"2026-03-02,Order,INTO,XYZ,4,20.00,Example Growth,ZX90017\n" +
		"2026-03-03,Order,OUT OF,XYZ,1,6.00,Example Growth,ZX90017\n")
	provider := &mappingProvider{}
	provider.reply(mappingJSON(t, map[string]any{"activities": []any{
		map[string]any{"line": 2, "activity": "buy"}, map[string]any{"line": 3, "activity": "sell"},
	}}))
	srv := provider.server(t)
	defer srv.Close()
	_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
	rec := env.postCSVImport(t, "orders.csv", csv, map[string]string{"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version})
	if rec.Code != http.StatusOK || provider.calls() != 1 {
		t.Fatalf("status = %d calls = %d body = %s", rec.Code, provider.calls(), rec.Body.String())
	}
	_, user := providerRequestParts(t, provider.allBodies()[0])
	if !strings.Contains(user, `"Way":"INTO"`) || !strings.Contains(user, `"Way":"OUT OF"`) || strings.Contains(user, "ZX90017") {
		t.Errorf("request = %s", user)
	}
	preview := decodeSemanticsResult(t, rec.Body.Bytes())
	buy, sell := semanticsRowAt(t, preview.Rows, 2), semanticsRowAt(t, preview.Rows, 3)
	if preview.NewCount != 2 || buy.Amount != "4" || *buy.Cash != "-20" || sell.Amount != "-1" || *sell.Cash != "6" {
		t.Errorf("rows = %+v", preview.Rows)
	}
}

// Money in a currency that no familiar heading names must not count as money of
// the account. AI or the owner says which it is, also when the import is saved.
func TestImportCSVMapping_CurrencyIsNeverSilent(t *testing.T) {
	csv := []byte("Date,Description,Amount,Money kind\n2026-12-01,Coffee,-4.50,SEK\n2026-12-02,Paycheck,2000.00,SEK\n")
	for _, tc := range []struct{ name, column, status string }{
		{"AI names the column", "Money kind", ""},
		{"AI does not know", "", "uncertain"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := newCSVMappingEnv(t, "checking")
			provider := &mappingProvider{}
			provider.reply(mappingJSON(t, map[string]any{"date": "Date", "amount": "Amount", "description": "Description", "currency": tc.column}))
			srv := provider.server(t)
			defer srv.Close()
			_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
			rec := env.postCSVImport(t, "bank.csv", csv, map[string]string{"commit": "false", "ai_mapping": "true", "consent": "true", "config_version": version})
			if provider.calls() != 1 {
				t.Fatalf("calls = %d, want 1", provider.calls())
			}
			if tc.column != "" {
				got := decodeImportResult(t, rec)
				if rec.Code != http.StatusOK || got.Mapping.Currency != tc.column || got.NewCount != 0 || !strings.Contains(rec.Body.String(), "SEK") {
					t.Errorf("status = %d body = %s, want the SEK lines refused for a USD account", rec.Code, rec.Body.String())
				}
				return
			}
			if u := decodeUnmappable(t, rec); rec.Code != http.StatusBadRequest || !slices.Equal(u.Missing, []string{"currency"}) || u.Mapping == nil || u.Mapping.Amount != "Amount" || len(u.Samples) != 2 {
				t.Errorf("status = %d body = %s, want a question about the currency", rec.Code, rec.Body.String())
			}
			for commit, fields := range map[string]map[string]string{"false": {}, "true": {}} {
				fields["commit"] = commit
				if rec := env.postCSVImport(t, "bank.csv", csv, fields); rec.Code != http.StatusBadRequest || provider.calls() != 1 {
					t.Errorf("commit %s without a currency: status = %d, calls = %d", commit, rec.Code, provider.calls())
				}
			}
			rec = env.postCSVImport(t, "bank.csv", csv, map[string]string{"commit": "false", "currency_code": "USD"})
			if got := decodeImportResult(t, rec); rec.Code != http.StatusOK || got.NewCount != 2 {
				t.Errorf("status = %d body = %s, want both lines in the chosen currency", rec.Code, rec.Body.String())
			}
		})
	}
}

// A column that the owner named and the file does not have is asked for again.
func TestImportCSV_NamedColumnIsMissing(t *testing.T) {
	env := newCSVMappingEnv(t, "checking")
	csv := []byte("Date,Description,Out,In\n2026-05-15,Cafe,4.50,\n")
	for missing, fields := range map[string]map[string]string{
		"debit":  {"debit_col": "Withdrawn", "credit_col": "In"},
		"credit": {"debit_col": "Out", "credit_col": "Deposited"},
	} {
		rec := env.postCSVImport(t, "stmt.csv", csv, fields)
		if u := decodeUnmappable(t, rec); rec.Code != http.StatusBadRequest || !slices.Equal(u.Missing, []string{missing}) {
			t.Errorf("status = %d, missing = %v, want %s", rec.Code, u.Missing, missing)
		}
	}
}

// A file can print all of its money without a sign. What each line was then says
// which way its money went, from the file or from AI. A line that nobody can
// tell is a question, and the import saves what the preview showed.
func TestImportCSVMapping_MoneyWithoutSigns(t *testing.T) {
	for name, headings := range map[string][3]string{
		"AI names the columns":   {"Effective", "Event", "Sum"},
		"all headings are known": {"Date", "Description", "Amount"},
	} {
		t.Run(name, func(t *testing.T) {
			day, what, sum := headings[0], headings[1], headings[2]
			env := newCSVMappingEnv(t, "investment")
			csv := []byte(day + "," + what + "," + sum + "\n2026-12-01,Dividend,2.00\n2026-12-02,Plan upkeep,1.00\n2026-12-03,Paycheck part,40.00\n2026-12-04,Correction,5.00\n")
			provider := &mappingProvider{}
			provider.replySequence(
				mappingJSON(t, map[string]any{"date": day, "description": what, "activity": what, "amount": sum, "money_out": "1.00", "money_in": "40.00"}),
				mappingJSON(t, map[string]any{"activities": []any{
					map[string]any{"line": 3, "activity": "fee"}, map[string]any{"line": 4, "activity": "deposit"}, map[string]any{"line": 5, "activity": "transfer"},
				}}),
			)
			srv := provider.server(t)
			defer srv.Close()
			_, version := env.bindExtraction(t, srv.URL, "mock-mapping")
			rec := env.postCSVImport(t, "plan.csv", csv, map[string]string{"commit": "false", "ai_mapping": "true", "ai_activity": "true", "consent": "true", "config_version": version})
			if rec.Code != http.StatusOK || provider.calls() != 2 {
				t.Fatalf("status = %d calls = %d body = %s", rec.Code, provider.calls(), rec.Body.String())
			}
			preview := decodeSemanticsResult(t, rec.Body.Bytes())
			answers := map[int]string{}
			for line, want := range map[int]string{2: "2", 3: "-1", 4: "40"} {
				row := semanticsRowAt(t, preview.Rows, line)
				if row.Status != "new" || row.Amount != want {
					t.Errorf("line %d = %+v, want %s", line, row, want)
				}
				if row.ActivityFromAI {
					answers[line] = row.Activity
				}
			}
			if row := semanticsRowAt(t, preview.Rows, 5); !row.NeedsActivity || preview.NewCount != 3 {
				t.Errorf("line 5 = %+v, want a question about its direction", row)
			}

			answers[5] = "withdrawal"
			preview = decodeSemanticsResult(t, env.postCSVImport(t, "plan.csv", csv, previewWithActivities(t, preview.Mapping, answers, nil)).Body.Bytes())
			if row := semanticsRowAt(t, preview.Rows, 5); preview.NewCount != 4 || row.Amount != "-5" {
				t.Fatalf("line 5 after the choice = %+v", row)
			}
			saved := env.postCSVImport(t, "plan.csv", csv, commitFields(t, preview.Mapping, answers, preview.Version, nil))
			if saved.Code != http.StatusOK || provider.calls() != 2 {
				t.Fatalf("import = %d calls = %d body = %s", saved.Code, provider.calls(), saved.Body.String())
			}
			result := decodeSemanticsResult(t, saved.Body.Bytes())
			for line, want := range map[int]string{2: "2", 3: "-1", 4: "40", 5: "-5"} {
				if row := semanticsRowAt(t, result.Rows, line); row.Amount != want {
					t.Errorf("saved line %d = %+v, want %s", line, row, want)
				}
			}
		})
	}
}
