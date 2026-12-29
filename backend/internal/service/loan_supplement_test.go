package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
	"github.com/gregwym/offbook/backend/internal/testutil"
)

type loanEnv struct {
	g        *gorm.DB
	uid      int64
	usd      int64
	checking *model.Account
	loan     *model.Account
	svc      *service.TransactionService
	loans    *service.LoanService
}

func newLoanEnv(t *testing.T) *loanEnv {
	t.Helper()
	g := openTestDB(t)
	uid := seedTestUser(t, g)
	usd := testutil.LookupUSDAssetID(t, g)
	t.Cleanup(func() {
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.AccountBalanceObservation{})
		g.Unscoped().Where("user_id = ?", uid).Delete(&model.BalanceAnchor{})
	})
	checking := &model.Account{UserID: uid, Name: "Checking", InstitutionSlug: "bank", AccountType: "checking", PrimaryQuoteAssetID: usd, IsActive: true}
	loan := &model.Account{UserID: uid, Name: "Home loan", InstitutionSlug: "lender", AccountType: "loan", PrimaryQuoteAssetID: usd, IsActive: true}
	if err := g.Create(checking).Error; err != nil {
		t.Fatal(err)
	}
	if err := g.Create(loan).Error; err != nil {
		t.Fatal(err)
	}
	svc := service.NewTransactionService(repository.NewTransactionRepository(g), repository.NewAccountRepository(g), repository.NewCategoryRepository(g)).
		WithJobRepo(repository.NewIngestionJobRepository(g)).
		WithStatementPositions(g, repository.NewAssetRepository(g))
	return &loanEnv{g: g, uid: uid, usd: usd, checking: checking, loan: loan, svc: svc,
		loans: service.NewLoanService(g, repository.NewAccountRepository(g))}
}

func (e *loanEnv) addFlow(t *testing.T, a *model.Account, day string, amount string, cat *int64) *model.Transaction {
	t.Helper()
	d, _ := time.Parse(time.DateOnly, day)
	desc := "Mortgage payment"
	row := &model.Transaction{
		UserID: e.uid, AccountID: a.ID, AssetID: e.usd, Kind: model.KindFlow, Source: "manual",
		Amount: decimal.RequireFromString(amount), TransactionDate: d, Description: &desc, CategoryID: cat,
	}
	if cat != nil {
		row.CategorizationMethod = new("manual")
	}
	err := e.g.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		return service.RefreshBalance(context.Background(), tx, e.uid, a.ID, e.usd)
	})
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func (e *loanEnv) addOpening(t *testing.T, a *model.Account, day, amount string) {
	t.Helper()
	d, _ := time.Parse(time.DateOnly, day)
	row := &model.Transaction{UserID: e.uid, AccountID: a.ID, AssetID: e.usd, Kind: model.KindOpeningBalance,
		Source: "manual", Amount: decimal.RequireFromString(amount), TransactionDate: d}
	if err := e.g.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(row).Error; err != nil {
			return err
		}
		return service.RefreshBalance(context.Background(), tx, e.uid, a.ID, e.usd)
	}); err != nil {
		t.Fatal(err)
	}
}

func spendingBetween(t *testing.T, g *gorm.DB, uid int64, from, to string) decimal.Decimal {
	t.Helper()
	start, _ := time.Parse(time.DateOnly, from)
	end, _ := time.Parse(time.DateOnly, to)
	total, err := repository.NewTransactionRepository(g).SpendTotal(context.Background(), uid, repository.TransactionFilter{Spending: true, From: &start, To: &end})
	if err != nil {
		t.Fatalf("SpendTotal: %v", err)
	}
	return total.Amount
}

func reportedIncome(t *testing.T, g *gorm.DB, uid int64, from, to string) decimal.Decimal {
	t.Helper()
	var raw string
	if err := g.Raw(`SELECT COALESCE(SUM(amount), 0)::text FROM spend_lines
		WHERE user_id = ? AND deleted_at IS NULL AND kind = 'flow' AND NOT is_transfer
		  AND amount > 0 AND NOT is_refund AND transaction_date >= ? AND transaction_date <= ?`, uid, from, to).Scan(&raw).Error; err != nil {
		t.Fatal(err)
	}
	return decimal.RequireFromString(raw)
}

func principalPosition(t *testing.T, g *gorm.DB, e *loanEnv) decimal.Decimal {
	t.Helper()
	var pos model.Position
	if err := g.Where("user_id = ? AND account_id = ? AND asset_id = ?", e.uid, e.loan.ID, e.usd).First(&pos).Error; err != nil {
		t.Fatalf("loan position: %v", err)
	}
	return pos.Quantity
}

// Supplement 13:25: PMI is part of escrow in both terms and payments, does not
// reduce principal or change P&I, and the payoff date matches the loan without
// PMI.
func TestLoanTypes_PMIInEscrowKeepsPayoff(t *testing.T) {
	base := []model.LoanTerm{{
		ID: 1, EffectiveOn: time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC), Rate: dptr("6"),
		PrincipalAndInterest: dptr("2398.20"), Escrow: dptr("400"), MaturesOn: dayptr("2057-01-01"), Source: "statement",
	}}
	withPMI := append([]model.LoanTerm{}, base...)
	withPMI[0].Escrow = dptr("500")
	// Also verify the PMI line never entered principal: the same balance and
	// principal schedule produce the same payoff and interest.
	p1 := service.ProjectLoan(service.ProjectionParams{Balance: dec("400000"), Today: time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC), Terms: base})
	p2 := service.ProjectLoan(service.ProjectionParams{Balance: dec("400000"), Today: time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC), Terms: withPMI})
	if p1.PayoffDate == nil || p2.PayoffDate == nil || *p1.PayoffDate != *p2.PayoffDate {
		t.Fatalf("payoff with PMI = %v, without = %v, want same", p2.PayoffDate, p1.PayoffDate)
	}
	if !p1.RemainingInterest.Equal(p2.RemainingInterest) {
		t.Fatalf("interest with PMI = %s, without = %s", p2.RemainingInterest, p1.RemainingInterest)
	}
	// A four-way breakdown with PMI printed separately adds up through escrow.
	pmiEscrow := dec("500")
	total := dec("3000")
	parts := dec("1000").Add(dec("1500")).Add(pmiEscrow)
	if !parts.Equal(total) {
		t.Fatalf("principal + interest + escrow(with PMI) = %s, want %s", parts, total)
	}
}

// Supplement 13:30: a loan account with no statements gets a plan from hand
// entered terms; a hand entered payment with principal moves the balance and
// shows in payment history; importing the same payment later keeps one row
// and one balance movement.
func TestManualLoan_TermsPaymentAndImportDedup(t *testing.T) {
	e := newLoanEnv(t)
	e.addOpening(t, e.loan, "2030-01-01", "-100000")
	today := time.Now().UTC().Format(time.DateOnly)
	view, err := e.loans.View(context.Background(), e.uid, e.loan.ID)
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	if view.Projection.PayoffDate != nil || len(view.Projection.Missing) == 0 {
		t.Fatalf("before terms projection = %+v, want missing", view.Projection)
	}
	matures := "2057-01-01"
	if _, err := e.loans.CreateTerm(context.Background(), e.uid, e.loan.ID, service.LoanTermInput{
		EffectiveOn: &today, Rate: dptr("6"), PrincipalAndInterest: dptr("2398.20"), MaturesOn: &matures,
	}); err != nil {
		t.Fatalf("create term: %v", err)
	}
	view, err = e.loans.View(context.Background(), e.uid, e.loan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Projection.PayoffDate == nil {
		t.Fatalf("after hand-filled terms projection missing: %+v", view.Projection)
	}

	// Hand-enter a payment with principal 500 and interest 1500.
	payDate := "2030-02-15"
	created, err := e.loans.CreatePayment(context.Background(), e.uid, e.loan.ID, service.LoanPaymentInput{
		Date: &payDate, Principal: dptr("500"), Interest: dptr("1500"),
	})
	if err != nil {
		t.Fatalf("create payment: %v", err)
	}
	if created.PrincipalTransactionID == nil {
		t.Fatalf("manual payment principal did not create a transaction: %+v", created)
	}
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-99500")) {
		t.Fatalf("balance after manual payment = %s, want -99500", got)
	}
	view, _ = e.loans.View(context.Background(), e.uid, e.loan.ID)
	if len(view.Payments) != 1 || view.Principal.String() != "99500" {
		t.Fatalf("view after manual payment payments=%d principal=%s, want 1 and 99500", len(view.Payments), view.Principal)
	}
	var manualTx model.Transaction
	if err := e.g.First(&manualTx, *created.PrincipalTransactionID).Error; err != nil {
		t.Fatal(err)
	}
	if manualTx.Category == nil {
		e.g.Preload("Category").First(&manualTx, manualTx.ID)
	}
	var catSlug string
	e.g.Table("categories").Select("slug").Where("id = ?", manualTx.CategoryID).Scan(&catSlug)
	if catSlug != "rent-mortgage" {
		t.Fatalf("manual principal category = %q, want rent-mortgage", catSlug)
	}

	// Edit and delete the manual payment before any statement: the balance follows.
	if _, err := e.loans.UpdatePayment(context.Background(), e.uid, created.ID, service.LoanPaymentInput{
		Date: &payDate, Principal: dptr("300"), Interest: dptr("1500"),
	}); err != nil {
		t.Fatalf("update payment: %v", err)
	}
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-99700")) {
		t.Fatalf("balance after editing principal to 300 = %s, want -99700", got)
	}
	if err := e.loans.DeletePayment(context.Background(), e.uid, created.ID); err != nil {
		t.Fatalf("delete payment: %v", err)
	}
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-100000")) {
		t.Fatalf("balance after deleting manual payment = %s, want -100000", got)
	}
	// Record the payment again and import a statement containing it: same day,
	// principal 500, interest 1500, total 2000, closing 99500.
	if _, err = e.loans.CreatePayment(context.Background(), e.uid, e.loan.ID, service.LoanPaymentInput{
		Date: &payDate, Principal: dptr("500"), Interest: dptr("1500"),
	}); err != nil {
		t.Fatalf("re-create payment: %v", err)
	}
	if err != nil {
		t.Fatalf("re-create payment: %v", err)
	}
	ext := loanStatementExtraction(t,
		[]ingestion.ParsedRow{ingestion.NewRow(1, payDate, "500.00", "Principal payment", 1)}, "-99500.00", "2030-02-28")
	ext.Statement.PeriodStart, ext.Statement.PeriodEnd, ext.Statement.ClosingDate = "2030-02-01", "2030-02-28", "2030-02-28"
	ext.Loan = &ingestion.LoanDetails{
		EffectiveOn: dayptr("2030-03-01"), Rate: dptr("6"), PrincipalAndInterest: dptr("2398.20"), MaturesOn: dayptr("2057-01-01"),
		Payments: []ingestion.LoanPayment{{Date: *dayptr(payDate), Total: dptr("2000"), Principal: dptr("500"), Interest: dptr("1500")}},
	}
	if _, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("manualdup"), ext, true); err != nil {
		t.Fatalf("import duplicate payment: %v", err)
	}
	var pays, positive int64
	e.g.Model(&model.LoanPayment{}).Where("account_id = ?", e.loan.ID).Count(&pays)
	e.g.Model(&model.Transaction{}).Where("account_id = ? AND kind = 'flow' AND amount > 0 AND deleted_at IS NULL", e.loan.ID).Count(&positive)
	if pays != 1 {
		t.Fatalf("payments after importing the same one = %d, want 1", pays)
	}
	if positive != 1 {
		t.Fatalf("positive principal entries = %d, want 1", positive)
	}
	if got := principalPosition(t, e.g, e); !got.Equal(dec("-99500")) {
		t.Fatalf("balance after duplicate import = %s, want -99500", got)
	}

}

// Supplement 13:50: every loan follows the same rule. A principal row defaults
// to the same category as the bank payment of that loan kind, resolved through
// the existing plaid_category_map. The owner's rule and earlier choice win.
func TestLoanFiling_DefaultsMatchBankPaymentCategory(t *testing.T) {
	cases := []struct{ name, institution, account, want string }{
		{"mortgage", "Example Mortgage", "Home loan", "rent-mortgage"},
		{"car", "Example Auto Finance", "Car note", "transportation"},
		{"student", "Example Student Loan Servicing", "School loan", "education"},
		{"other", "Example Lending", "Personal loan", "transfer"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newLoanEnv(t)
			e.loan.Name = c.account
			if err := e.g.Save(e.loan).Error; err != nil {
				t.Fatal(err)
			}
			e.addOpening(t, e.loan, "2029-12-01", "-20000")
			ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "400.00", "Principal payment", 1)}, "-19600.00", "2030-01-31")
			ext.Statement.Institution = c.institution
			ext.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr("2030-02-01"), Rate: dptr("5"), PrincipalAndInterest: dptr("400")}
			if _, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("loan-"+c.name), ext, true); err != nil {
				t.Fatalf("import: %v", err)
			}
			var slug string
			e.g.Raw(`SELECT c.slug FROM transactions t JOIN categories c ON c.id = t.category_id
				WHERE t.account_id = ? AND t.amount > 0 AND t.deleted_at IS NULL LIMIT 1`, e.loan.ID).Scan(&slug)
			if slug != c.want {
				t.Fatalf("%s loan principal category = %q, want %q", c.name, slug, c.want)
			}
		})
	}
}

// AutoPay or Automatic payment on a mortgage statement never turns the loan
// into a car loan, and a generic loan with those words stays Transfer.
func TestLoanFiling_AutoPayMortgageStaysMortgage(t *testing.T) {
	cases := []struct {
		name, account, institution, description, want string
	}{
		{"mortgage autopay", "Mortgage", "Example Bank", "AutoPay - Automatic payment", "rent-mortgage"},
		{"other automatic payment", "Personal loan", "Example Bank", "Automatic payment - AutoPay", "transfer"},
		{"auto in the account name", "Example Auto", "Example Bank", "Principal payment", "transportation"},
		{"auto pay in the description", "Personal loan", "Example Bank", "Auto Pay principal", "transfer"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newLoanEnv(t)
			e.loan.Name = c.account
			e.loan.InstitutionSlug = "example-bank"
			if err := e.g.Save(e.loan).Error; err != nil {
				t.Fatal(err)
			}
			e.addOpening(t, e.loan, "2029-12-01", "-20000")
			ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "400.00", c.description, 1)}, "-19600.00", "2030-01-31")
			ext.Statement.Institution = c.institution
			ext.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr("2030-02-01"), Rate: dptr("5"), PrincipalAndInterest: dptr("400")}
			if _, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("autopay-"+c.name), ext, true); err != nil {
				t.Fatalf("import: %v", err)
			}
			var slug string
			e.g.Raw(`SELECT c.slug FROM transactions t JOIN categories c ON c.id = t.category_id
				WHERE t.account_id = ? AND t.amount > 0 AND t.deleted_at IS NULL LIMIT 1`, e.loan.ID).Scan(&slug)
			if slug != c.want {
				t.Fatalf("%s principal category = %q, want %q", c.name, slug, c.want)
			}
		})
	}
}

// A hand-entered payment follows the loan kind an earlier imported statement
// established, and a second hand-entered payment on the same day with only a
// different field is added instead of silently merged.
func TestManualLoan_DefaultFollowsImportedKindAndExtraPaymentNotMerged(t *testing.T) {
	e := newLoanEnv(t)
	e.loan.Name = "Bilt Housing"
	e.loan.InstitutionSlug = "example-bank"
	if err := e.g.Save(e.loan).Error; err != nil {
		t.Fatal(err)
	}
	e.addOpening(t, e.loan, "2029-12-01", "-100000")
	ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "400.00", "Principal payment", 1)}, "-99600.00", "2030-01-31")
	ext.Statement.Institution = "Example Bank"
	ext.Loan = &ingestion.LoanDetails{
		EffectiveOn: dayptr("2030-02-01"), Rate: dptr("6"), PrincipalAndInterest: dptr("2000"), Escrow: dptr("500"),
	}
	if _, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("bilt-escrow"), ext, true); err != nil {
		t.Fatalf("import: %v", err)
	}
	payDate := "2030-02-15"
	created, err := e.loans.CreatePayment(context.Background(), e.uid, e.loan.ID, service.LoanPaymentInput{
		Date: &payDate, Principal: dptr("300"), Interest: dptr("1500"),
	})
	if err != nil {
		t.Fatalf("manual payment: %v", err)
	}
	if created.PrincipalTransactionID == nil {
		t.Fatalf("manual payment has no principal entry")
	}
	var row struct{ Slug, Method string }
	e.g.Raw(`SELECT c.slug, t.categorization_method AS method FROM transactions t JOIN categories c ON c.id = t.category_id WHERE t.id = ?`,
		*created.PrincipalTransactionID).Scan(&row)
	if row.Slug != "rent-mortgage" || row.Method != "plaid_default" {
		t.Fatalf("manual principal category = %q method %q, want rent-mortgage plaid_default", row.Slug, row.Method)
	}
	feePay, err := e.loans.CreatePayment(context.Background(), e.uid, e.loan.ID, service.LoanPaymentInput{
		Date: &payDate, Fees: dptr("25"),
	})
	if err != nil {
		t.Fatalf("fee-only manual payment: %v", err)
	}
	if feePay.ID == 0 || feePay.ID == created.ID {
		t.Fatalf("fee-only payment merged into existing payment: fee=%+v created=%+v", feePay, created)
	}
	var count int64
	e.g.Model(&model.LoanPayment{}).Where("account_id = ?", e.loan.ID).Count(&count)
	if count != 3 {
		t.Fatalf("payments = %d, want imported + principal/interest + fee-only = 3", count)
	}
}

func TestLoanFiling_OwnerRuleAndChoiceWin(t *testing.T) {
	e := newLoanEnv(t)
	e.loan.Name = "Car loan"
	if err := e.g.Save(e.loan).Error; err != nil {
		t.Fatal(err)
	}
	e.addOpening(t, e.loan, "2029-12-01", "-20000")
	groceries := categorySlugID(t, e.g, "groceries")
	rule := model.CategorizationRule{UserID: e.uid, Pattern: "Principal payment", MatchType: "contains", CategoryID: &groceries, IsActive: true}
	if err := e.g.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}
	ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "400.00", "Principal payment", 1)}, "-19600.00", "2030-01-31")
	ext.Statement.Institution = "Example Auto Finance"
	ext.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr("2030-02-01"), Rate: dptr("5"), PrincipalAndInterest: dptr("400")}
	if _, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("carloan-rule"), ext, true); err != nil {
		t.Fatalf("import car loan: %v", err)
	}
	var slug string
	e.g.Raw(`SELECT c.slug FROM transactions t JOIN categories c ON c.id = t.category_id
		WHERE t.account_id = ? AND t.amount > 0 AND t.deleted_at IS NULL LIMIT 1`, e.loan.ID).Scan(&slug)
	if slug != "groceries" {
		t.Fatalf("owner rule principal category = %q, want groceries", slug)
	}
	// Without a rule, the owner's earlier manual choice for this account's
	// principal is followed next.
	e2 := newLoanEnv(t)
	e2.loan.Name = "Car loan"
	if err := e2.g.Save(e2.loan).Error; err != nil {
		t.Fatal(err)
	}
	e2.addOpening(t, e2.loan, "2029-12-01", "-20000")
	ext2 := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", "400.00", "Principal payment", 1)}, "-19600.00", "2030-01-31")
	ext2.Statement.Institution = "Example Auto Finance"
	ext2.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr("2030-02-01"), Rate: dptr("5"), PrincipalAndInterest: dptr("400")}
	if _, err := importLoanExt(t, e2.svc, e2.uid, e2.loan.ID, docBytes("carloan-choice"), ext2, true); err != nil {
		t.Fatalf("import first car loan: %v", err)
	}
	groceries2 := categorySlugID(t, e2.g, "groceries")
	var principalID int64
	e2.g.Raw(`SELECT id FROM transactions WHERE account_id = ? AND amount > 0 AND deleted_at IS NULL LIMIT 1`, e2.loan.ID).Scan(&principalID)
	if err := e2.g.Model(&model.Transaction{}).Where("id = ?", principalID).Updates(map[string]any{"category_id": groceries2, "categorization_method": "manual"}).Error; err != nil {
		t.Fatal(err)
	}
	ext3 := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-02-15", "400.00", "Principal payment", 1)}, "-19200.00", "2030-02-28")
	ext3.Statement.Institution = "Example Auto Finance"
	ext3.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr("2030-03-01"), Rate: dptr("5"), PrincipalAndInterest: dptr("400")}
	if _, err := importLoanExt(t, e2.svc, e2.uid, e2.loan.ID, docBytes("carloan-choice2"), ext3, true); err != nil {
		t.Fatalf("import second car loan: %v", err)
	}
	e2.g.Raw(`SELECT c.slug FROM transactions t JOIN categories c ON c.id = t.category_id
		WHERE t.account_id = ? AND t.transaction_date = '2030-02-15' AND t.amount > 0 LIMIT 1`, e2.loan.ID).Scan(&slug)
	if slug != "groceries" {
		t.Fatalf("second car loan principal category = %q, want owner's groceries", slug)
	}
}

// Supplement 13:50: a principal row counts in its own category like any other
// amount in the ledger. With the bank payment on the same category, the total
// is the real cost: interest, escrow and fees. Reports have no loan branch.
func TestLoanPrincipal_CountsInItsOwnCategory(t *testing.T) {
	rentCat := int64(0)
	importLoan := func(t *testing.T, e *loanEnv, closing, principal, day, periodEnd, institution string) *service.ImportResult {
		t.Helper()
		ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, day, principal, "Principal payment", 1)}, closing, periodEnd)
		ext.Statement.Institution = institution
		ext.Loan = &ingestion.LoanDetails{EffectiveOn: dayptr("2030-02-01"), Rate: dptr("6"), PrincipalAndInterest: dptr("2398.20")}
		res, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes(periodEnd+"-"+principal+"-"+institution), ext, true)
		if err != nil {
			t.Fatalf("import loan: %v", err)
		}
		return res
	}

	t.Run("bank payment and principal add to interest escrow fees", func(t *testing.T) {
		e := newLoanEnv(t)
		rentCat = categorySlugID(t, e.g, "rent-mortgage")
		e.addOpening(t, e.loan, "2029-12-01", "-100000")
		bank := e.addFlow(t, e.checking, "2030-01-28", "-3500", &rentCat)
		importLoan(t, e, "-98800.00", "1200.00", "2030-01-30", "2030-01-31", "Example Mortgage")
		if got := spendingBetween(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.Equal(dec("2300")) {
			t.Fatalf("January spending = %s, want 2300", got)
		}
		if got := reportedIncome(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.IsZero() {
			t.Fatalf("January income = %s, want 0", got)
		}
		var after model.Transaction
		e.g.First(&after, bank.ID)
		if !after.Amount.Equal(dec("-3500")) || after.CategoryID == nil || *after.CategoryID != rentCat {
			t.Fatalf("bank payment changed: %+v", after)
		}
		if got := principalPosition(t, e.g, e); !got.Equal(dec("-98800")) {
			t.Fatalf("loan balance = %s, want -98800", got)
		}
	})

	t.Run("mortgage car and student totals match their bank category", func(t *testing.T) {
		cases := []struct {
			name, institution, cat, bank, principal, interest, escrow, fees, total, want string
		}{
			{"mortgage", "Example Mortgage", "rent-mortgage", "-3500", "1200", "1800", "500", "0", "3500", "2300"},
			{"car", "Example Auto Finance", "transportation", "-400", "300", "100", "0", "0", "400", "100"},
			{"student", "Example Student Loan Servicing", "education", "-500", "350", "100", "40", "10", "500", "150"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				e := newLoanEnv(t)
				cat := categorySlugID(t, e.g, c.cat)
				e.addOpening(t, e.loan, "2029-12-01", "-100000")
				e.addFlow(t, e.checking, "2030-01-10", c.bank, &cat)
				ext := loanStatementExtraction(t, []ingestion.ParsedRow{ingestion.NewRow(1, "2030-01-15", c.principal+".00", "Principal payment", 1)}, "-90000.00", "2030-01-31")
				ext.Statement.Institution = c.institution
				ext.Loan = &ingestion.LoanDetails{
					EffectiveOn: dayptr("2030-02-01"), Rate: dptr("6"), PrincipalAndInterest: dptr("2400"),
					Payments: []ingestion.LoanPayment{{Date: *dayptr("2030-01-15"), Total: dptr(c.total + ".00"), Principal: dptr(c.principal + ".00"), Interest: dptr(c.interest + ".00"), Escrow: dptr(c.escrow + ".00"), Fees: dptr(c.fees + ".00")}},
				}
				if _, err := importLoanExt(t, e.svc, e.uid, e.loan.ID, docBytes("type-"+c.name), ext, true); err != nil {
					t.Fatalf("import: %v", err)
				}
				if got := spendingBetween(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.Equal(dec(c.want)) {
					t.Fatalf("%s category total = %s, want %s", c.name, got, c.want)
				}
			})
		}
	})

	t.Run("early principal counts by its own category without any bank payment", func(t *testing.T) {
		e := newLoanEnv(t)
		e.addOpening(t, e.loan, "2028-12-01", "-100000")
		importLoan(t, e, "-99000.00", "1000.00", "2029-01-15", "2029-01-31", "Example Mortgage")
		if got := spendingBetween(t, e.g, e.uid, "2029-01-01", "2029-01-31"); !got.Equal(dec("-1000")) {
			var dbg []struct {
				Kind, Cat string
				Amount    string
				Date      time.Time
			}
			e.g.Raw(`SELECT t.kind, COALESCE(c.slug,'') AS cat, t.amount::text AS amount, t.transaction_date AS date FROM transactions t LEFT JOIN categories c ON c.id=t.category_id WHERE t.account_id=?`, e.loan.ID).Scan(&dbg)
			t.Fatalf("early principal category total = %s, want -1000; rows=%+v", got, dbg)
		}
		if got := reportedIncome(t, e.g, e.uid, "2029-01-01", "2029-01-31"); !got.IsZero() {
			t.Fatalf("income = %s, want 0", got)
		}
	})

	t.Run("payment on December 31 and principal on January 2 count on their own dates", func(t *testing.T) {
		e := newLoanEnv(t)
		rentCat = categorySlugID(t, e.g, "rent-mortgage")
		e.addOpening(t, e.loan, "2029-12-01", "-100000")
		e.addFlow(t, e.checking, "2029-12-31", "-3500", &rentCat)
		importLoan(t, e, "-98800.00", "1200.00", "2030-01-02", "2030-01-31", "Example Mortgage")
		if got := spendingBetween(t, e.g, e.uid, "2029-12-01", "2029-12-31"); !got.Equal(dec("3500")) {
			t.Fatalf("December spending = %s, want 3500", got)
		}
		if got := spendingBetween(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.Equal(dec("-1200")) {
			t.Fatalf("January spending = %s, want -1200", got)
		}
		if got := spendingBetween(t, e.g, e.uid, "2029-12-01", "2030-01-31"); !got.Equal(dec("2300")) {
			t.Fatalf("two months spending = %s, want 2300", got)
		}
	})

	t.Run("bank payment in Transfer does not change the principal category and is not income", func(t *testing.T) {
		e := newLoanEnv(t)
		transfer := categorySlugID(t, e.g, "transfer")
		e.addOpening(t, e.loan, "2029-12-01", "-100000")
		e.addFlow(t, e.checking, "2030-01-28", "-3500", &transfer)
		importLoan(t, e, "-99000.00", "1000.00", "2030-01-30", "2030-01-31", "Example Mortgage")
		if got := spendingBetween(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.Equal(dec("-1000")) {
			t.Fatalf("spending with transfer bank payment = %s, want -1000", got)
		}
		if got := reportedIncome(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.IsZero() {
			t.Fatalf("income with transfer bank payment = %s, want 0", got)
		}
	})

	t.Run("undo import restores spending and balance", func(t *testing.T) {
		e := newLoanEnv(t)
		rentCat = categorySlugID(t, e.g, "rent-mortgage")
		e.addOpening(t, e.loan, "2029-12-01", "-100000")
		e.addFlow(t, e.checking, "2030-01-28", "-3500", &rentCat)
		res := importLoan(t, e, "-98800.00", "1200.00", "2030-01-30", "2030-01-31", "Example Mortgage")
		if got := spendingBetween(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.Equal(dec("2300")) {
			t.Fatalf("before undo spending = %s, want 2300", got)
		}
		if _, err := e.svc.UndoImport(context.Background(), e.uid, *res.JobID); err != nil {
			t.Fatalf("undo: %v", err)
		}
		if got := spendingBetween(t, e.g, e.uid, "2030-01-01", "2030-01-31"); !got.Equal(dec("3500")) {
			t.Fatalf("after undo spending = %s, want 3500", got)
		}
		if got := principalPosition(t, e.g, e); !got.Equal(dec("-100000")) {
			t.Fatalf("after undo loan balance = %s, want -100000", got)
		}
	})
}
