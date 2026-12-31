package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/gregwym/offbook/backend/internal/apierror"
	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

var captureImportListGolden = flag.Bool("capture-import-list-golden", false, "print the import list golden JSON instead of comparing")

type sqlCounter struct {
	logger.Interface
	mu    sync.Mutex
	n     int
	stmts []string
}

func (c *sqlCounter) LogMode(logger.LogLevel) logger.Interface { return c }

func (c *sqlCounter) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	c.mu.Lock()
	c.n++
	c.stmts = append(c.stmts, sql)
	c.mu.Unlock()
}

func (c *sqlCounter) reset() {
	c.mu.Lock()
	c.n, c.stmts = 0, nil
	c.mu.Unlock()
}

func (c *sqlCounter) matching(parts ...string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, stmt := range c.stmts {
		ok := true
		for _, part := range parts {
			if !strings.Contains(stmt, part) {
				ok = false
				break
			}
		}
		if ok {
			n++
		}
	}
	return n
}

func (c *sqlCounter) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func newListService(t *testing.T) (*service.TransactionService, int64, *gorm.DB, *sqlCounter) {
	t.Helper()
	g := openTestDB(t)
	counter := &sqlCounter{Interface: logger.Discard}
	g.Logger = counter
	svc := service.NewTransactionService(
		repository.NewTransactionRepository(g),
		repository.NewAccountRepository(g),
		repository.NewCategoryRepository(g),
	).WithJobRepo(repository.NewIngestionJobRepository(g)).
		WithStatementPositions(g, repository.NewAssetRepository(g))
	return svc, seedTestUser(t, g), g, counter
}

func newListAccount(t *testing.T, g *gorm.DB, uid int64, name, accountType string) int64 {
	t.Helper()
	usd := testutil.LookupUSDAssetID(t, g)
	lastFour := "4821"
	acc := &model.Account{
		UserID:              uid,
		Name:                name,
		InstitutionSlug:     "fixture",
		AccountType:         accountType,
		PrimaryQuoteAssetID: usd,
		LastFour:            &lastFour,
		IsActive:            true,
	}
	if err := g.Create(acc).Error; err != nil {
		t.Fatalf("seed %s account: %v", accountType, err)
	}
	t.Cleanup(func() { g.Unscoped().Delete(&model.Account{}, acc.ID) })
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.IngestionJob{})
		g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.SourceRecord{})
		g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.AccountBalanceObservation{})
		g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.BalanceAnchor{})
		g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.Position{})
		g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.LoanPayment{})
		g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.LoanTerm{})
		g.Unscoped().Where("account_id = ?", acc.ID).Delete(&model.Transaction{})
	})
	return acc.ID
}

func seedLedgerRows(t *testing.T, g *gorm.DB, uid, acct, usd int64, count int) []model.Transaction {
	t.Helper()
	rows := make([]model.Transaction, 0, count)
	for i := 0; i < count; i++ {
		day := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, i)
		amount := decimal.NewFromInt(-100 - int64(i%17))
		desc := fmt.Sprintf("Ledger purchase %03d", i)
		rows = append(rows, model.Transaction{
			UserID: uid, AccountID: acct, AssetID: usd, Kind: model.KindFlow,
			Amount: amount, Description: &desc, TransactionDate: day, Source: "manual",
		})
	}
	if err := g.CreateInBatches(&rows, 100).Error; err != nil {
		t.Fatalf("seed ledger rows: %v", err)
	}
	return rows
}

func waitingPDFExtraction(accountType string, j, rows int, history []model.Transaction) *ingestion.Extraction {
	start := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC).AddDate(0, j, 0)
	end := start.AddDate(0, 1, -1)
	parsed := make([]ingestion.ParsedRow, 0, rows)
	for k := 0; k < rows; k++ {
		if len(history) > 0 && (j+k)%3 == 0 {
			old := history[(j*7+k*3)%len(history)]
			oldDesc := ""
			if old.Description != nil {
				oldDesc = *old.Description
			}
			row := ingestion.NewRow(k+1, old.TransactionDate.Format(time.DateOnly), old.Amount.String(), oldDesc, 1)
			row.Page = 1
			parsed = append(parsed, row)
			continue
		}
		day := start.AddDate(0, 0, (k*3+j)%28)
		desc := fmt.Sprintf("Waiting %02d row %02d", j, k)
		if accountType == "credit_card" && k%6 == 0 {
			desc = "Payment received"
		}
		row := ingestion.NewRow(k+1, day.Format(time.DateOnly), decimal.NewFromInt(-10-int64(k)-int64(j%5)).String(), desc, 1)
		row.Page = 1
		parsed = append(parsed, row)
	}
	closing, at, _ := ingestion.ParseClosingBalance(fmt.Sprintf("%d.00", -2000-50*j), end.Format(time.DateOnly))
	return &ingestion.Extraction{
		Source: "pdf", Rows: parsed, ClosingBalance: &closing, ClosingBalanceAt: &at,
		Statement: &ingestion.StatementMetadata{
			Institution: "Synthetic Bank", AccountType: accountType, AccountLastFour: "4821", Currency: "USD",
			PeriodStart: start.Format(time.DateOnly), PeriodEnd: end.Format(time.DateOnly), ClosingDate: end.Format(time.DateOnly),
			PageCount: 1, ProcessedPages: 1,
			Pages: []ingestion.StatementPage{{Page: 1, Rows: len(parsed), Complete: true}},
		},
	}
}

func stageWaitingPDF(t *testing.T, svc *service.TransactionService, uid, acct int64, name string, ext *ingestion.Extraction) *service.ImportJobView {
	t.Helper()
	doc := ingestion.Document{Filename: name, MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic waiting " + name)}
	return stagedDocument(t, svc, uid, acct, doc, ext, true)
}

func commitCheckingHistory(t *testing.T, svc *service.TransactionService, uid, acct int64, statements, rows int) {
	t.Helper()
	ctx := context.Background()
	for s := 0; s < statements; s++ {
		start := time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, s, 0)
		end := start.AddDate(0, 1, -1)
		parsed := make([]ingestion.ParsedRow, 0, rows)
		for k := 0; k < rows; k++ {
			day := start.AddDate(0, 0, k)
			desc := fmt.Sprintf("Imported %02d row %02d", s, k)
			parsed = append(parsed, ingestion.NewRow(k+1, day.Format(time.DateOnly), decimal.NewFromInt(-3-int64(k)).String(), desc, 1))
		}
		ext := &ingestion.Extraction{
			Source: "pdf", Rows: parsed,
			Statement: &ingestion.StatementMetadata{
				Institution: "Synthetic Bank", AccountType: "checking", AccountLastFour: "4821", Currency: "USD",
				PeriodStart: start.Format(time.DateOnly), PeriodEnd: end.Format(time.DateOnly), ClosingDate: end.Format(time.DateOnly),
				PageCount: 1, ProcessedPages: 1,
				Pages: []ingestion.StatementPage{{Page: 1, Rows: len(parsed), Complete: true}},
			},
		}
		res, err := statementfile.Rows(ctx, svc, service.ImportReview{}, uid, acct, ext, true)
		if err != nil {
			t.Fatalf("commit history statement %d: %v", s, err)
		}
		if res.InsertedCount != rows {
			t.Fatalf("commit history statement %d: inserted=%d, want %d", s, res.InsertedCount, rows)
		}
	}
}

func stageWaitingCSV(t *testing.T, svc *service.TransactionService, uid, acct int64, j int) *service.ImportJobView {
	t.Helper()
	ctx := context.Background()
	start := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC).AddDate(0, j, 0)
	var sb strings.Builder
	sb.WriteString("Date,Description,Amount\n")
	for k := 0; k < 11+(j%16); k++ {
		day := start.AddDate(0, 0, (k*3+j)%28).Format(time.DateOnly)
		fmt.Fprintf(&sb, "%s,CSV waiting %02d row %02d,%d.00\n", day, j, k, -(200 + k + j%7))
	}
	data := []byte(sb.String())
	ext := mustExtract(t, string(data))
	doc := ingestion.Document{Filename: fmt.Sprintf("waiting-%02d.csv", j), MIME: "text/csv", Data: data}
	now := time.Now().UTC()
	job, created, err := svc.StartStatementExtraction(ctx, uid, acct, 0, doc, &now, "", true)
	if err != nil || !created {
		t.Fatalf("start csv job %d: created=%v err=%v", j, created, err)
	}
	src := &ingestion.Extraction{Source: "csv", CSV: &ingestion.CSVSource{
		Data: data, ChosenAt: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Mapping: ext.Mapping,
	}}
	if _, err := svc.CompleteExtraction(ctx, uid, job.ID, doc, &fakeExtractor{ext: src}); err != nil {
		t.Fatalf("complete csv job %d: %v", j, err)
	}
	view, err := svc.GetImportJob(ctx, uid, job.ID)
	if err != nil || view.Status != "extracted" {
		t.Fatalf("get csv job %d: %+v, %v", j, view, err)
	}
	return view
}

func checkingScenario(t *testing.T, svc *service.TransactionService, uid int64, g *gorm.DB, waiting int) (int64, []*service.ImportJobView) {
	t.Helper()
	acct := newListAccount(t, g, uid, "Synthetic Checking", "checking")
	usd := testutil.LookupUSDAssetID(t, g)
	history := seedLedgerRows(t, g, uid, acct, usd, 260)
	commitCheckingHistory(t, svc, uid, acct, 3, 30)
	jobs := make([]*service.ImportJobView, 0, waiting)
	for j := 0; j < waiting; j++ {
		ext := waitingPDFExtraction("checking", j, 11+(j%16), history)
		jobs = append(jobs, stageWaitingPDF(t, svc, uid, acct, fmt.Sprintf("checking-%02d.pdf", j), ext))
	}
	return acct, jobs
}

func creditCardScenario(t *testing.T, svc *service.TransactionService, uid int64, g *gorm.DB, waiting int) (int64, []*service.ImportJobView) {
	t.Helper()
	acct := newListAccount(t, g, uid, "Synthetic Card", "credit_card")
	usd := testutil.LookupUSDAssetID(t, g)
	history := seedLedgerRows(t, g, uid, acct, usd, 130)
	commitCheckingHistory(t, svc, uid, acct, 2, 25)
	jobs := make([]*service.ImportJobView, 0, waiting)
	for j := 0; j < waiting; j++ {
		ext := waitingPDFExtraction("credit_card", j, 11+(j%16), history)
		jobs = append(jobs, stageWaitingPDF(t, svc, uid, acct, fmt.Sprintf("card-%02d.pdf", j), ext))
	}
	return acct, jobs
}

func loanScenario(t *testing.T, svc *service.TransactionService, uid int64, g *gorm.DB, waiting int) (int64, []*service.ImportJobView) {
	t.Helper()
	acct := newListAccount(t, g, uid, "Synthetic Mortgage", "loan")
	ctx := context.Background()
	base := time.Date(2030, 2, 17, 0, 0, 0, 0, time.UTC)
	wantFor := func(i int) loanWant {
		start := base.AddDate(0, i, 0)
		end := start.AddDate(0, 1, -1)
		bal := decimal.NewFromInt(400000).Sub(decimal.NewFromInt(int64(500 + i*2)))
		return loanWant{
			file:        fmt.Sprintf("loan-%04d-%02d", end.Year(), int(end.Month())),
			closing:     bal.StringFixed(2),
			principal:   decimal.NewFromInt(int64(500 + i*2)).StringFixed(2),
			interest:    decimal.NewFromInt(int64(2000 - i)).StringFixed(2),
			escrow:      "600.00",
			periodStart: start.Format(time.DateOnly),
			period:      end.Format(time.DateOnly),
		}
	}
	// One issued statement already in the ledger, then waiting ones after it.
	first := wantFor(0)
	if res, err := statementfile.Rows(ctx, svc, service.ImportReview{}, uid, acct, batchLoanExtraction(first), true); err != nil {
		t.Fatalf("commit first loan statement: %v", err)
	} else if res.InsertedCount == 0 {
		t.Fatalf("first loan statement inserted no rows")
	}
	jobs := make([]*service.ImportJobView, 0, waiting)
	for j := 1; j <= waiting; j++ {
		w := wantFor(j)
		doc := ingestion.Document{Filename: w.file + ".pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic " + w.file)}
		jobs = append(jobs, stagedDocument(t, svc, uid, acct, doc, batchLoanExtraction(w), true))
	}
	return acct, jobs
}

func investmentScenario(t *testing.T, svc *service.TransactionService, uid int64, g *gorm.DB, waiting int) (int64, []*service.ImportJobView) {
	t.Helper()
	ctx := context.Background()
	usd := testutil.LookupUSDAssetID(t, g)
	display := "Synthetic SPD"
	asset := &model.Asset{Symbol: "SPD9", Kind: model.AssetKindEquity, DisplayName: &display}
	if err := g.Create(asset).Error; err != nil {
		t.Fatalf("seed investment asset: %v", err)
	}
	t.Cleanup(func() { g.Unscoped().Where("id = ?", asset.ID).Delete(&model.Asset{}) })
	acct := newListAccount(t, g, uid, "Synthetic Brokerage", "investment")
	opening := func(assetID int64, amount string, day time.Time, desc string) {
		tx := &model.Transaction{
			UserID: uid, AccountID: acct, AssetID: assetID, Kind: model.KindOpeningBalance,
			Amount: decimal.RequireFromString(amount), TransactionDate: day, Source: "system", Description: &desc,
		}
		if err := g.Create(tx).Error; err != nil {
			t.Fatalf("seed investment opening: %v", err)
		}
	}
	opening(asset.ID, "145", time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC), "Opening balance")
	opening(usd, "10", time.Date(2024, 1, 15, 0, 0, 0, 0, time.UTC), "Opening balance")
	positions := repository.NewPositionRepository(g)
	for _, p := range []model.Position{
		{UserID: uid, AccountID: acct, AssetID: asset.ID, Quantity: decimal.NewFromInt(145)},
		{UserID: uid, AccountID: acct, AssetID: usd, Quantity: decimal.NewFromInt(10)},
	} {
		if err := positions.Upsert(ctx, &p); err != nil {
			t.Fatalf("seed investment position: %v", err)
		}
	}
	jobs := make([]*service.ImportJobView, 0, waiting)
	for j := 0; j < waiting; j++ {
		pages := eqSvcStatement(j%2 == 1)
		eqSvcStockLabel(pages, "SPD9 - NYSE")
		ext := pages.read(t)
		doc := ingestion.Document{Filename: fmt.Sprintf("invest-%02d.pdf", j), MIME: "application/pdf", Data: []byte(fmt.Sprintf("%%PDF-1.4 synthetic investment %02d", j))}
		jobs = append(jobs, stagedDocument(t, svc, uid, acct, doc, ext, true))
	}
	return acct, jobs
}

func csvScenario(t *testing.T, svc *service.TransactionService, uid int64, g *gorm.DB, waiting int) (int64, []*service.ImportJobView) {
	t.Helper()
	acct := newListAccount(t, g, uid, "Synthetic CSV Checking", "checking")
	usd := testutil.LookupUSDAssetID(t, g)
	seedLedgerRows(t, g, uid, acct, usd, 260)
	jobs := make([]*service.ImportJobView, 0, waiting)
	for j := 0; j < waiting; j++ {
		jobs = append(jobs, stageWaitingCSV(t, svc, uid, acct, j))
	}
	return acct, jobs
}

func normalizeListView(t *testing.T, views []service.ImportJobView) []any {
	t.Helper()
	out := make([]any, 0, len(views))
	for _, v := range views {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		for _, volatile := range []string{"id", "account_id", "created_at", "updated_at"} {
			delete(m, volatile)
		}
		out = append(out, m)
	}
	return out
}

func importListGolden(t *testing.T) map[string]any {
	t.Helper()
	golden := map[string]any{}
	build := func(name string, fn func(*service.TransactionService, int64, *gorm.DB) []service.ImportJobView) {
		svc, uid, g, _ := newListService(t)
		views := fn(svc, uid, g)
		golden[name] = normalizeListView(t, views)
	}
	build("checking", func(svc *service.TransactionService, uid int64, g *gorm.DB) []service.ImportJobView {
		acct, _ := checkingScenario(t, svc, uid, g, 20)
		active, err := svc.ListActiveImportJobs(context.Background(), uid, acct)
		if err != nil {
			t.Fatalf("list checking: %v", err)
		}
		return active
	})
	build("credit_card", func(svc *service.TransactionService, uid int64, g *gorm.DB) []service.ImportJobView {
		acct, _ := creditCardScenario(t, svc, uid, g, 20)
		active, err := svc.ListActiveImportJobs(context.Background(), uid, acct)
		if err != nil {
			t.Fatalf("list card: %v", err)
		}
		return active
	})
	build("loan", func(svc *service.TransactionService, uid int64, g *gorm.DB) []service.ImportJobView {
		acct, _ := loanScenario(t, svc, uid, g, 20)
		active, err := svc.ListActiveImportJobs(context.Background(), uid, acct)
		if err != nil {
			t.Fatalf("list loan: %v", err)
		}
		return active
	})
	build("csv", func(svc *service.TransactionService, uid int64, g *gorm.DB) []service.ImportJobView {
		acct, _ := csvScenario(t, svc, uid, g, 20)
		active, err := svc.ListActiveImportJobs(context.Background(), uid, acct)
		if err != nil {
			t.Fatalf("list csv: %v", err)
		}
		return active
	})
	build("investment", func(svc *service.TransactionService, uid int64, g *gorm.DB) []service.ImportJobView {
		acct, _ := investmentScenario(t, svc, uid, g, 20)
		active, err := svc.ListActiveImportJobs(context.Background(), uid, acct)
		if err != nil {
			t.Fatalf("list investment: %v", err)
		}
		return active
	})
	return golden
}

func TestImportListGoldenAcrossAccountTypes(t *testing.T) {
	golden := importListGolden(t)
	if *captureImportListGolden {
		compact, err := json.Marshal(golden)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("IMPORT_LIST_GOLDEN_JSON=%s", compact)
		return
	}
	got, err := json.MarshalIndent(golden, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := "testdata/import_list_golden.json"
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v", path, err)
	}
	if string(got) != string(want) {
		var gv, wv any
		decG := json.NewDecoder(strings.NewReader(string(got)))
		decG.UseNumber()
		decW := json.NewDecoder(strings.NewReader(string(want)))
		decW.UseNumber()
		_ = decG.Decode(&gv)
		_ = decW.Decode(&wv)
		if gm, ok := gv.(map[string]any); ok {
			if wm, ok := wv.(map[string]any); ok {
				for _, key := range sortedKeys(gm) {
					if !reflect.DeepEqual(gm[key], wm[key]) {
						t.Fatalf("import list golden mismatch for %s:\n got: %.2000s\nwant: %.2000s", key, goldenJSON(gm[key]), goldenJSON(wm[key]))
					}
				}
			}
		}
		t.Fatalf("import list golden mismatch:\n got: %.2000s\nwant: %.2000s", got, want)
	}
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func goldenJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

func TestImportListReadsLedgerOnceForOneAndTwentyFiles(t *testing.T) {
	svc, uid, g, counter := newListService(t)
	acct := newListAccount(t, g, uid, "Synthetic Counting", "checking")
	usd := testutil.LookupUSDAssetID(t, g)
	history := seedLedgerRows(t, g, uid, acct, usd, 260)
	commitCheckingHistory(t, svc, uid, acct, 3, 30)
	stageWaitingPDF(t, svc, uid, acct, "counting-00.pdf", waitingPDFExtraction("checking", 0, 11, history))

	counter.reset()
	if views, err := svc.ListActiveImportJobs(context.Background(), uid, acct); err != nil || len(views) != 1 {
		t.Fatalf("list one: len=%d err=%v", len(views), err)
	}
	one := counter.count()

	for j := 1; j < 20; j++ {
		stageWaitingPDF(t, svc, uid, acct, fmt.Sprintf("counting-%02d.pdf", j), waitingPDFExtraction("checking", j, 11+(j%16), history))
	}
	counter.reset()
	views, err := svc.ListActiveImportJobs(context.Background(), uid, acct)
	if err != nil || len(views) != 20 {
		t.Fatalf("list twenty: len=%d err=%v", len(views), err)
	}
	twenty := counter.count()
	if diff := twenty - one; diff < -2 || diff > 2 {
		t.Fatalf("SQL statements for 1 waiting file = %d, for 20 = %d (difference %d); ledger is reread per file", one, twenty, diff)
	}
}

func TestImportListSummaryMatchesEachOpenAndIsolatesBadPreview(t *testing.T) {
	svc, uid, g, _ := newListService(t)
	acct, jobs := checkingScenario(t, svc, uid, g, 20)
	ctx := context.Background()
	before, err := svc.ListActiveImportJobs(ctx, uid, acct)
	if err != nil || len(before) != 20 {
		t.Fatalf("list: len=%d err=%v", len(before), err)
	}
	for _, v := range before {
		open, err := svc.GetImportJob(ctx, uid, v.ID)
		if err != nil {
			t.Fatalf("open job %d: %v", v.ID, err)
		}
		if !reflect.DeepEqual(v.Summary, open.Summary) || v.Status != open.Status || v.Phase != open.Phase || v.ErrorCode != open.ErrorCode || v.ErrorMessage != open.ErrorMessage {
			t.Fatalf("list job %s differs from opening it alone:\n list: %+v\n open: %+v", v.FileName, v.Summary, open.Summary)
		}
	}
	// One broken preview stays Needs a look and does not disturb the rest.
	badID := jobs[3].ID
	if err := g.Model(&model.IngestionJob{}).Where("id = ?", badID).Update("extraction", []byte(`"not an extraction"`)).Error; err != nil {
		t.Fatal(err)
	}
	after, err := svc.ListActiveImportJobs(ctx, uid, acct)
	if err != nil || len(after) != 20 {
		t.Fatalf("list with broken preview: len=%d err=%v", len(after), err)
	}
	for i, v := range after {
		if v.ID == badID {
			if v.Summary == nil || v.Summary.State != service.ImportStateNeedsLook || v.Summary.Reason != apierror.InternalMessage {
				t.Fatalf("broken job summary = %+v", v.Summary)
			}
			continue
		}
		if !reflect.DeepEqual(v.Summary, before[i].Summary) {
			t.Fatalf("good job %s changed because another preview failed: %+v vs %+v", v.FileName, v.Summary, before[i].Summary)
		}
	}
}

func importListMedianDuration(d []time.Duration) time.Duration {
	cp := slices.Clone(d)
	slices.Sort(cp)
	return cp[len(cp)/2]
}

func importListMedianDurationFloat(d []float64) float64 {
	cp := slices.Clone(d)
	slices.Sort(cp)
	return cp[len(cp)/2]
}

func TestImportListMedianPerformanceAgainstSingleOpen(t *testing.T) {
	svc, uid, g, _ := newListService(t)
	acct, jobs := checkingScenario(t, svc, uid, g, 20)
	ctx := context.Background()
	openID := jobs[7].ID // 18 rows, the middle of the 11–26 row waiting files
	// Warm both paths once.
	if _, err := svc.ListActiveImportJobs(ctx, uid, acct); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetImportJob(ctx, uid, openID); err != nil {
		t.Fatal(err)
	}
	var listDur, openDur []time.Duration
	var ratios []float64
	for i := 0; i < 5; i++ {
		runtime.GC()
		start := time.Now()
		if _, err := svc.ListActiveImportJobs(ctx, uid, acct); err != nil {
			t.Fatal(err)
		}
		listDur = append(listDur, time.Since(start))
		runtime.GC()
		start = time.Now()
		if _, err := svc.GetImportJob(ctx, uid, openID); err != nil {
			t.Fatal(err)
		}
		openDur = append(openDur, time.Since(start))
		ratios = append(ratios, float64(listDur[i])/float64(openDur[i]))
	}
	listMed, openMed := importListMedianDuration(listDur), importListMedianDuration(openDur)
	ratioMed := importListMedianDurationFloat(ratios)
	t.Logf("list20 median=%v samples=%v; open1 median=%v samples=%v; ratioOfMedians=%.2f; pairedRatioMedian=%.2f pairedRatios=%v",
		listMed, listDur, openMed, openDur, float64(listMed)/float64(openMed), ratioMed, ratios)
	// On an idle machine the ratio is about 1.7, and it was about 20 when every
	// file read the ledger again. The limit sits between the two, because these
	// samples last milliseconds and a busy machine alone can push them past 2.
	if ratioMed > 5 {
		t.Fatalf("20 waiting files list takes %.2fx one open (paired median); want at most 5x", ratioMed)
	}
}

func TestOpenAndCommitSingleFileReadEachSourceOnce(t *testing.T) {
	svc, uid, g, counter := newListService(t)
	ctx := context.Background()
	acct := newListAccount(t, g, uid, "Synthetic Single", "checking")
	usd := testutil.LookupUSDAssetID(t, g)
	history := seedLedgerRows(t, g, uid, acct, usd, 260)
	commitCheckingHistory(t, svc, uid, acct, 1, 10)

	view := stageWaitingPDF(t, svc, uid, acct, "single-open.pdf", waitingPDFExtraction("checking", 0, 12, history))
	counter.reset()
	opened, err := svc.GetImportJob(ctx, uid, view.ID)
	if err != nil || opened.Preview == nil {
		t.Fatalf("open: %+v, %v", opened, err)
	}
	if n := counter.matching(`FROM "accounts"`); n != 1 {
		t.Fatalf("opening one file read accounts %d times, want 1", n)
	}
	if n := counter.matching(`FROM "transactions"`, `"transactions"."deleted_at" IS NULL ORDER BY id`); n != 1 {
		t.Fatalf("opening one file read the ledger %d times, want 1", n)
	}
	if n := counter.matching(`transaction_date ASC, id ASC`); n != 1 {
		t.Fatalf("opening one file listed its asset transactions %d times, want 1", n)
	}
	if n := counter.matching(`SELECT * FROM "assets" WHERE "assets"."id"`); n != 1 {
		t.Fatalf("opening one file read the account's asset %d times, want 1", n)
	}

	// A save reads the latest ledger once, inside its transaction. A ledger
	// change between preview and save is refused, not applied to stale data.
	save := stageWaitingPDF(t, svc, uid, acct, "single-save.pdf", waitingPDFExtraction("checking", 1, 12, history))
	oldPreview, err := svc.GetImportJob(ctx, uid, save.ID)
	if err != nil {
		t.Fatal(err)
	}
	desc := "Late ledger entry"
	if err := g.Create(&model.Transaction{
		UserID: uid, AccountID: acct, AssetID: usd, Kind: model.KindFlow,
		Amount: decimal.NewFromInt(-77), Description: &desc, TransactionDate: time.Date(2024, 4, 1, 0, 0, 0, 0, time.UTC), Source: "manual",
	}).Error; err != nil {
		t.Fatal(err)
	}
	before := liveTxnCount(t, g, acct)
	if _, err := svc.Reviewing(service.ImportReview{Version: oldPreview.Preview.Version}).CommitJob(ctx, uid, save.ID, nil); !errors.Is(err, service.ErrDifferenceChanged) {
		t.Fatalf("stale save error = %v, want ErrDifferenceChanged", err)
	}
	if after := liveTxnCount(t, g, acct); after != before {
		t.Fatalf("stale save changed ledger before/after: %d -> %d", before, after)
	}
	fresh, err := svc.GetImportJob(ctx, uid, save.ID)
	if err != nil || fresh.Status != "extracted" {
		t.Fatalf("job after refused stale save = %+v, %v", fresh, err)
	}
	counter.reset()
	res, err := svc.Reviewing(service.ImportReview{Version: fresh.Preview.Version}).CommitJob(ctx, uid, save.ID, nil)
	if err != nil || res.InsertedCount == 0 {
		t.Fatalf("save: inserted=%d err=%v", res.InsertedCount, err)
	}
	if n := counter.matching(`"transactions"."deleted_at" IS NULL`, `ORDER BY id`); n != 1 {
		t.Fatalf("saving one file read the ledger %d times, want 1", n)
	}
	// Only the balance settlement inside the transaction reads the asset's
	// entries; the old pre-transaction preview read them twice more.
	if n := counter.matching(`transaction_date ASC, id ASC`); n > 2 {
		t.Fatalf("saving one file read asset transactions %d times, want at most 2 (settlement only)", n)
	}
}
