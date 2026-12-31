package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil"
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

func TestMain(m *testing.M) { os.Exit(testutil.RunWithTestDB(m)) }

// Acceptance 1: the real-model answers on the synthetic loan statements go
// through the actual preview and import, one account each.
func TestLoanOutputs_PreviewAndImport(t *testing.T) {
	g := testutil.OpenTestDB(t)
	usd := testutil.LookupUSDAssetID(t, g)
	user := &model.User{
		Email: fmt.Sprintf("loan-ai-%d@example.test", time.Now().UnixNano()), PasswordHash: "x",
		LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal, PrimaryCurrencyAssetID: usd,
	}
	if err := g.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.LoanPayment{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.LoanTerm{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Transaction{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Position{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Account{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.IngestionJob{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.SourceRecord{})
		g.Unscoped().Delete(&model.User{}, user.ID)
	})
	svc := service.NewTransactionService(repository.NewTransactionRepository(g), repository.NewAccountRepository(g), repository.NewCategoryRepository(g)).
		WithJobRepo(repository.NewIngestionJobRepository(g)).
		WithStatementPositions(g, repository.NewAssetRepository(g))

	cases := []struct {
		name     string
		closing  string
		terms    int
		payments int
	}{
		{"a", "-264776.43", 1, 1},
		{"b", "-512340.18", 1, 2},
		{"c", "-22250.00", 0, 1},
		{"d", "-18420.77", 1, 1},
		{"e", "-897500.00", 1, 3},
		{"f", "-299086.88", 1, 2},
		{"g", "-300000.00", 1, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			acct := &model.Account{
				UserID: user.ID, Name: "loan-" + c.name + "-" + fmt.Sprint(time.Now().UnixNano()),
				InstitutionSlug: "synthetic", AccountType: "loan", PrimaryQuoteAssetID: usd, IsActive: true,
			}
			if err := g.Create(acct).Error; err != nil {
				t.Fatal(err)
			}
			ext := loadLoanAnswer(t, c.name)
			doc := ingestion.Document{Filename: c.name + ".pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic loan " + c.name)}
			preview, err := statementfile.Import(context.Background(), svc, service.ImportReview{}, user.ID, acct.ID, doc, ext, false, nil)
			if err != nil {
				t.Fatalf("preview: %v", err)
			}
			if preview.Loan == nil {
				t.Fatalf("preview has no loan section")
			}
			if len(preview.Loan.Payments) != c.payments {
				t.Errorf("preview payments = %+v, want %d", preview.Loan.Payments, c.payments)
			}
			saved, err := statementfile.Import(context.Background(), svc, service.ImportReview{Version: preview.Version}, user.ID, acct.ID, doc, ext, true, nil)
			if err != nil {
				t.Fatalf("commit: %v", err)
			}
			if saved.Loan == nil {
				t.Fatalf("saved result has no loan section")
			}
			var terms, payments int64
			g.Model(&model.LoanTerm{}).Where("account_id = ?", acct.ID).Count(&terms)
			g.Model(&model.LoanPayment{}).Where("account_id = ?", acct.ID).Count(&payments)
			if int(terms) != c.terms || int(payments) != c.payments {
				t.Errorf("saved terms=%d payments=%d, want %d and %d", terms, payments, c.terms, c.payments)
			}
			if c.name == "g" {
				var slug string
				g.Raw(`SELECT c.slug FROM transactions t JOIN categories c ON c.id = t.category_id
					WHERE t.account_id = ? AND t.amount > 0 AND t.deleted_at IS NULL LIMIT 1`, acct.ID).Scan(&slug)
				if slug != "rent-mortgage" {
					t.Errorf("mortgage principal category = %q, want rent-mortgage", slug)
				}
			}
			var folded string
			g.Raw(`SELECT COALESCE(SUM(amount),0)::text FROM transactions WHERE account_id = ? AND deleted_at IS NULL`, acct.ID).Scan(&folded)
			got, err := decimal.NewFromString(folded)
			if err != nil || !got.Equal(decimal.RequireFromString(c.closing)) {
				t.Errorf("account balance = %s, want %s", folded, c.closing)
			}
			// A second identical import is refused before a second job starts,
			// and even forced it writes no extra loan rows.
			if _, err := statementfile.Import(context.Background(), svc, service.ImportReview{}, user.ID, acct.ID, doc, ext, true, nil); err != nil {
				t.Logf("repeat import: %v", err)
			}
			g.Model(&model.LoanTerm{}).Where("account_id = ?", acct.ID).Count(&terms)
			g.Model(&model.LoanPayment{}).Where("account_id = ?", acct.ID).Count(&payments)
			if int(terms) != c.terms || int(payments) != c.payments {
				t.Errorf("after repeat terms=%d payments=%d, want %d and %d", terms, payments, c.terms, c.payments)
			}
		})
	}
	_ = gorm.ErrRecordNotFound
}

// Overlay 3: a statement whose next principal and interest are printed apart
// keeps the same summed monthly amount after undo and re-import.
func TestLoanOutputs_PartsSurviveUndoAndReimport(t *testing.T) {
	g := testutil.OpenTestDB(t)
	usd := testutil.LookupUSDAssetID(t, g)
	user := &model.User{
		Email: fmt.Sprintf("loan-parts-%d@example.test", time.Now().UnixNano()), PasswordHash: "x",
		LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal, PrimaryCurrencyAssetID: usd,
	}
	if err := g.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.LoanPayment{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.LoanTerm{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Transaction{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Position{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Account{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.IngestionJob{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.SourceRecord{})
		g.Unscoped().Delete(&model.User{}, user.ID)
	})
	acct := &model.Account{
		UserID: user.ID, Name: "loan-parts-" + fmt.Sprint(time.Now().UnixNano()),
		InstitutionSlug: "synthetic", AccountType: "loan", PrimaryQuoteAssetID: usd, IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatal(err)
	}
	svc := service.NewTransactionService(repository.NewTransactionRepository(g), repository.NewAccountRepository(g), repository.NewCategoryRepository(g)).
		WithJobRepo(repository.NewIngestionJobRepository(g)).
		WithStatementPositions(g, repository.NewAssetRepository(g))
	raw := `{"statement":{"account_type":"loan","currency":"USD","page_count":1,"period_start":"2031-05-17","period_end":"2031-06-16","closing_date":"2031-06-16"},
		"pages":[{"page":1,"kind":"transactions","rows_count":1,"complete":true}],
		"rows":[{"date":"2031-06-01","amount":"250.00","description":"Principal Curtailment","confidence":0.99,"page":1,"source_text":"06/01 Principal Curtailment 250.00","source_locator":"p1:line 2"}],
		"summary":{},"closing_balance":"-399750.00","statement_date":"2031-06-16",
		"loan":{"principal_and_interest":"","next_principal":"1,234.56","next_interest":"2,345.67","escrow":"400.00","pmi":"100.00","effective_on":"2031-07-01","matures_on":"2056-07-01","rate":"6.0",
			"payments":[{"date":"2031-06-01","total":"3000.00","principal":"250.00","interest":"2250.00","escrow":"400.00","pmi":"100.00"}]}}`
	var parsed documentExtraction
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatal(err)
	}
	ext, err := buildExtraction(&parsed, "pdf", ingestion.Document{}, "page_images")
	if err != nil {
		t.Fatal(err)
	}
	doc := ingestion.Document{Filename: "parts.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic loan parts")}
	checkTerm := func(step string) {
		t.Helper()
		var terms []model.LoanTerm
		if err := g.Where("account_id = ?", acct.ID).Find(&terms).Error; err != nil {
			t.Fatal(err)
		}
		if len(terms) != 1 || terms[0].PrincipalAndInterest == nil ||
			!terms[0].PrincipalAndInterest.Equal(decimal.RequireFromString("3580.23")) ||
			terms[0].Escrow == nil || !terms[0].Escrow.Equal(decimal.RequireFromString("500.00")) {
			t.Fatalf("%s: terms = %+v, want principal_and_interest 3580.23 and escrow 500.00", step, terms)
		}
	}
	preview, err := statementfile.Import(context.Background(), svc, service.ImportReview{}, user.ID, acct.ID, doc, ext, false, nil)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if preview.Loan == nil || preview.Loan.Terms.PrincipalAndInterest == nil ||
		!preview.Loan.Terms.PrincipalAndInterest.Equal(decimal.RequireFromString("3580.23")) {
		t.Fatalf("preview loan = %+v, want principal_and_interest 3580.23", preview.Loan)
	}
	saved, err := statementfile.Import(context.Background(), svc, service.ImportReview{Version: preview.Version}, user.ID, acct.ID, doc, ext, true, nil)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	if saved.JobID == nil {
		t.Fatal("saved import has no job id")
	}
	checkTerm("after first import")
	if _, err := svc.UndoImport(context.Background(), user.ID, *saved.JobID); err != nil {
		t.Fatalf("undo: %v", err)
	}
	var left int64
	g.Model(&model.LoanTerm{}).Where("account_id = ?", acct.ID).Count(&left)
	if left != 0 {
		t.Fatalf("terms after undo = %d, want 0", left)
	}
	again, err := statementfile.Import(context.Background(), svc, service.ImportReview{}, user.ID, acct.ID, doc, ext, true, nil)
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}
	if again.JobID == nil {
		t.Fatal("re-import has no job id")
	}
	checkTerm("after undo and re-import")
}

// Supplement 16:53 acceptance 5: a fixed model answer with next interest
// copied 10.00 wrong stays Needs a look in the list and preview with the
// difference, and can still be saved when opened.
func TestLoanOutputs_WrongNextPaymentNeedsLook(t *testing.T) {
	g := testutil.OpenTestDB(t)
	usd := testutil.LookupUSDAssetID(t, g)
	user := &model.User{
		Email: fmt.Sprintf("loan-next-payment-%d@example.test", time.Now().UnixNano()), PasswordHash: "x",
		LastScope: model.ScopePersonal, DefaultScope: model.ScopePersonal, PrimaryCurrencyAssetID: usd,
	}
	if err := g.Create(user).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.LoanPayment{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.LoanTerm{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Transaction{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Position{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.Account{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.IngestionJob{})
		g.Unscoped().Where("user_id = ?", user.ID).Delete(&model.SourceRecord{})
		g.Unscoped().Delete(&model.User{}, user.ID)
	})
	acct := &model.Account{
		UserID: user.ID, Name: "loan-next-payment-" + fmt.Sprint(time.Now().UnixNano()),
		InstitutionSlug: "synthetic", AccountType: "loan", PrimaryQuoteAssetID: usd, IsActive: true,
	}
	if err := g.Create(acct).Error; err != nil {
		t.Fatal(err)
	}
	svc := service.NewTransactionService(repository.NewTransactionRepository(g), repository.NewAccountRepository(g), repository.NewCategoryRepository(g)).
		WithJobRepo(repository.NewIngestionJobRepository(g)).
		WithStatementPositions(g, repository.NewAssetRepository(g))
	raw := `{"statement":{"account_type":"loan","currency":"USD","page_count":1,"period_start":"2031-05-17","period_end":"2031-06-16","closing_date":"2031-06-16"},
		"pages":[{"page":1,"kind":"transactions","rows_count":1,"complete":true}],
		"rows":[{"date":"2031-06-01","amount":"250.00","description":"Principal Curtailment","confidence":0.99,"page":1,"source_text":"06/01 Principal Curtailment 250.00","source_locator":"p1:line 2"}],
		"summary":{},"closing_balance":"-399750.00","statement_date":"2031-06-16",
		"loan":{"principal_and_interest":"","next_principal":"1,234.56","next_interest":"2,335.67","escrow":"600.00","next_payment_total":"4,180.23","effective_on":"2031-07-01","matures_on":"2056-07-01","rate":"6.0",
			"paid_in_period":{"total":"3000.00","principal":"250.00","interest":"2150.00","escrow":"600.00","fees":"0.00","unapplied":"0.00"},
			"payments":[{"date":"2031-06-01","total":"3000.00","principal":"250.00","interest":"2150.00","escrow":"600.00"}]}}`
	var parsed documentExtraction
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		t.Fatal(err)
	}
	ext, err := buildExtraction(&parsed, "pdf", ingestion.Document{}, "page_images")
	if err != nil {
		t.Fatal(err)
	}
	doc := ingestion.Document{Filename: "wrong-interest.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic loan wrong interest")}
	ctx := context.Background()
	started, _, err := svc.StartStatementExtraction(ctx, user.ID, acct.ID, 0, doc, new(time.Now()), "", true)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := svc.CompleteExtraction(ctx, user.ID, started.ID, doc, fixedExtractor{ext: ext}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	active, err := svc.ListActiveImportJobs(ctx, user.ID, acct.ID)
	if err != nil || len(active) != 1 || active[0].Summary == nil {
		t.Fatalf("list = %+v err=%v", active, err)
	}
	if active[0].Summary.State != service.ImportStateNeedsLook {
		t.Fatalf("list state = %q reason=%q, want needs_look", active[0].Summary.State, active[0].Summary.Reason)
	}
	reason := active[0].Summary.Reason
	for _, want := range []string{"regular monthly payment", "4180.23", "4170.23", "10.00"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason = %q, want %q", reason, want)
		}
	}
	job, err := svc.GetImportJob(ctx, user.ID, active[0].ID)
	if err != nil || job.Preview == nil || job.Preview.Statement == nil {
		t.Fatalf("get job: %+v err=%v", job, err)
	}
	found := false
	for _, issue := range job.Preview.Statement.Issues {
		if issue.Message == reason {
			found = true
		}
	}
	if !found {
		t.Errorf("preview issues = %+v, want reason %q", job.Preview.Statement.Issues, reason)
	}
	if _, err := svc.Reviewing(service.ImportReview{Version: job.Preview.Version}).CommitJob(ctx, user.ID, active[0].ID, nil); err != nil {
		t.Fatalf("save needs-look preview: %v", err)
	}
}

type fixedExtractor struct{ ext *ingestion.Extraction }

func (fixedExtractor) Name() string        { return "openai" }
func (fixedExtractor) Handles(string) bool { return true }
func (f fixedExtractor) Extract(context.Context, ingestion.Document) (*ingestion.Extraction, error) {
	return f.ext, nil
}
