package ai

import (
	"context"
	"fmt"
	"os"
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
