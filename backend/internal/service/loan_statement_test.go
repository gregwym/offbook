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
	"github.com/gregwym/offbook/backend/internal/testutil/statementfile"
)

func newLoanStatementAccount(t *testing.T) (*service.TransactionService, int64, int64, *gorm.DB) {
	t.Helper()
	svc, uid, acct, g := newCardImportSvc(t, "loan")
	t.Cleanup(func() {
		g.Unscoped().Where("account_id = ?", acct).Delete(&model.AccountBalanceObservation{})
		g.Unscoped().Where("account_id = ?", acct).Delete(&model.BalanceAnchor{})
	})
	return svc, uid, acct, g
}

func loanStatementExtraction(t *testing.T, rows []ingestion.ParsedRow, closing, day string, issues ...ingestion.StatementIssue) *ingestion.Extraction {
	t.Helper()
	bal, at, ok := ingestion.ParseClosingBalance(closing, day)
	if !ok {
		t.Fatalf("closing balance %q on %s did not parse", closing, day)
	}
	return &ingestion.Extraction{
		Source: "pdf", Rows: rows, ClosingBalance: &bal, ClosingBalanceAt: &at,
		Statement: &ingestion.StatementMetadata{
			Institution: "Example Mortgage", AccountType: "loan", Currency: "USD",
			PageCount: 1, ProcessedPages: 1,
			Pages:  []ingestion.StatementPage{{Page: 1, Kind: "transactions", Rows: len(rows), Complete: true}},
			Issues: issues,
		},
	}
}

func loanPDFDoc() ingestion.Document {
	return ingestion.Document{Filename: "loan-statement.pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic loan statement")}
}

func loanFlowRows(t *testing.T, g *gorm.DB, acct int64) []model.Transaction {
	t.Helper()
	var rows []model.Transaction
	if err := g.Preload("Category").Where("account_id = ? AND kind = ? AND deleted_at IS NULL", acct, model.KindFlow).Order("id").Find(&rows).Error; err != nil {
		t.Fatalf("load flow rows: %v", err)
	}
	return rows
}

func loanPositionQuantity(t *testing.T, g *gorm.DB, uid, acct int64) decimal.Decimal {
	t.Helper()
	var pos model.Position
	if err := g.Where("user_id = ? AND account_id = ? AND asset_id = ?", uid, acct, usdID(t, g, acct)).First(&pos).Error; err != nil {
		t.Fatalf("load position: %v", err)
	}
	return pos.Quantity
}

func previewAndCommitLoan(t *testing.T, svc *service.TransactionService, uid, acct int64, doc ingestion.Document, ext *ingestion.Extraction) (*service.ImportResult, *service.ImportResult) {
	t.Helper()
	ctx := context.Background()
	preview, err := statementfile.Import(ctx, svc, service.ImportReview{}, uid, acct, doc, ext, false, nil)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	saved, err := statementfile.Import(ctx, svc, service.ImportReview{Version: preview.Version}, uid, acct, doc, ext, true, nil)
	if err != nil {
		t.Fatalf("commit: %v", err)
	}
	return preview, saved
}

// A mortgage statement with the principal part as its row leaves interest and
// escrow out, files the row under Rent/Mortgage without asking, and makes the
// account balance the printed remaining principal, negative. #1242 changed the
// default from Transfer so the bank payment and the principal offset in reports.
func TestLoanStatement_PrincipalOnlyRowFilesUnderMortgageAndBalanceIsOwed(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	principal := ingestion.NewRow(1, "2026-05-15", "850.00", "Principal payment", 1)
	ext := loanStatementExtraction(t, []ingestion.ParsedRow{principal}, "-120000.00", "2026-05-31")
	doc := loanPDFDoc()

	preview, saved := previewAndCommitLoan(t, svc, uid, acct, doc, ext)
	if len(preview.Rows) != 1 || preview.Rows[0].CardCredit != nil || preview.NewCount != 1 {
		t.Fatalf("preview rows = %+v, want one new row without a category question", preview.Rows)
	}
	if preview.ClosingBalance == nil || !preview.ClosingBalance.Reported.Equal(decimal.RequireFromString("-120000")) {
		t.Fatalf("preview closing balance = %+v, want -120000", preview.ClosingBalance)
	}
	if saved.InsertedCount != 1 {
		t.Fatalf("saved = %+v, want one inserted row", saved)
	}
	rows := loanFlowRows(t, g, acct)
	if len(rows) != 1 || rows[0].Category == nil || rows[0].Category.Slug != "rent-mortgage" {
		t.Fatalf("rows = %+v, want the principal payment filed under Rent/Mortgage", rows)
	}
	if !rows[0].Amount.Equal(decimal.RequireFromString("850")) {
		t.Errorf("filed amount = %s, want principal 850 only", rows[0].Amount)
	}
	if got := loanPositionQuantity(t, g, uid, acct); !got.Equal(decimal.RequireFromString("-120000")) {
		t.Fatalf("account balance = %s, want -120000", got)
	}
	assertFold(t, repository.NewTransactionRepository(g), uid, acct, usdID(t, g, acct), "-120000")
}

// The owner's own rule still wins over the loan default.
func TestLoanStatement_OwnerRuleTakesPriority(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	groceries := categorySlugID(t, g, "groceries")
	rule := model.CategorizationRule{UserID: uid, Pattern: "Principal", MatchType: "contains", CategoryID: &groceries, IsActive: true}
	if err := g.Create(&rule).Error; err != nil {
		t.Fatal(err)
	}
	principal := ingestion.NewRow(1, "2026-05-15", "850.00", "Principal payment", 1)
	preview, _ := previewAndCommitLoan(t, svc, uid, acct, loanPDFDoc(), loanStatementExtraction(t, []ingestion.ParsedRow{principal}, "-120000.00", "2026-05-31"))
	if len(preview.Rows) != 1 || preview.Rows[0].CardCredit != nil {
		t.Fatalf("preview rows = %+v, want one row without a category question", preview.Rows)
	}
	rows := loanFlowRows(t, g, acct)
	if len(rows) != 1 || rows[0].Category == nil || rows[0].Category.Slug != "groceries" || rows[0].CategorizationMethod == nil || *rows[0].CategorizationMethod != "rule" {
		t.Fatalf("rows = %+v, want the owner's rule category groceries", rows)
	}
}

// Acceptance 7: a loan statement that prints only the balance previews and
// imports, and sets the account balance to the printed principal.
func TestLoanStatement_BalanceOnlyPreviewsAndImports(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	ext := loanStatementExtraction(t, nil, "-120000.00", "2026-05-31")
	ext.Statement.Pages[0].Kind = "summary"
	preview, saved := previewAndCommitLoan(t, svc, uid, acct, loanPDFDoc(), ext)
	if len(preview.Rows) != 0 || preview.ClosingBalance == nil || !preview.ClosingBalance.Reported.Equal(decimal.RequireFromString("-120000")) {
		t.Fatalf("preview = closing %+v rows %+v, want balance -120000 and no rows", preview.ClosingBalance, preview.Rows)
	}
	if preview.Balance == nil || !preview.Balance.After.Equal(decimal.RequireFromString("-120000")) {
		t.Fatalf("preview balance = %+v, want after -120000", preview.Balance)
	}
	if saved.InsertedCount != 0 {
		t.Fatalf("saved inserted = %d, want no transaction rows", saved.InsertedCount)
	}
	if got := loanPositionQuantity(t, g, uid, acct); !got.Equal(decimal.RequireFromString("-120000")) {
		t.Fatalf("account balance = %s, want -120000", got)
	}
}

// Overlay 2: next month's statement continues from the last balance plus its
// principal row without duplicating it; a statement with no printed principal
// split is settled by the existing statement adjustment rule (ADR 0051).
func TestLoanStatement_NextStatementsAndMissingPrincipalSplit(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	statement := func(tag string) ingestion.Document {
		return ingestion.Document{Filename: "loan-" + tag + ".pdf", MIME: "application/pdf", Data: []byte("%PDF-1.4 synthetic loan statement " + tag)}
	}
	_, _ = previewAndCommitLoan(t, svc, uid, acct, statement("may"), loanStatementExtraction(t,
		[]ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-15", "850.00", "Principal payment", 1)}, "-120000.00", "2026-05-31"))

	_, _ = previewAndCommitLoan(t, svc, uid, acct, statement("june"), loanStatementExtraction(t,
		[]ingestion.ParsedRow{ingestion.NewRow(1, "2026-06-15", "850.00", "Principal payment", 1)}, "-119150.00", "2026-06-30"))
	if got := loanPositionQuantity(t, g, uid, acct); !got.Equal(decimal.RequireFromString("-119150")) {
		t.Fatalf("after second statement balance = %s, want -119150", got)
	}
	if rows := loanFlowRows(t, g, acct); len(rows) != 2 {
		t.Fatalf("flow rows after two statements = %d, want 2 principal rows", len(rows))
	}
	var adjustments int64
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND deleted_at IS NULL", acct, model.KindAdjustment).Count(&adjustments).Error; err != nil {
		t.Fatal(err)
	}
	if adjustments != 0 {
		t.Fatalf("adjustments after matching statement = %d, want 0", adjustments)
	}

	// The third statement prints only the new balance. The 1,150 principal
	// paid between the statements is settled by one adjustment, not a row.
	third := loanStatementExtraction(t, nil, "-118000.00", "2026-07-31",
		ingestion.StatementIssue{Code: "statement_note", Message: "The payment does not print a principal split."})
	third.Statement.Pages[0].Kind = "summary"
	preview, _ := previewAndCommitLoan(t, svc, uid, acct, statement("july"), third)
	if preview.Balance == nil || len(preview.Balance.Adjustments) != 1 || !preview.Balance.Adjustments[0].After.Sub(preview.Balance.Adjustments[0].Before).Equal(decimal.RequireFromString("1150")) {
		t.Fatalf("preview balance = %+v, want one +1150 adjustment for the missing principal split", preview.Balance)
	}
	foundNote := false
	for _, issue := range preview.Statement.Issues {
		if issue.Message == "The payment does not print a principal split." {
			foundNote = true
		}
	}
	if !foundNote {
		t.Fatalf("preview issues = %+v, want the explanation note", preview.Statement.Issues)
	}
	if rows := loanFlowRows(t, g, acct); len(rows) != 2 {
		t.Fatalf("flow rows after balance-only statement = %d, want still 2", len(rows))
	}
	if err := g.Model(&model.Transaction{}).Where("account_id = ? AND kind = ? AND deleted_at IS NULL", acct, model.KindAdjustment).Count(&adjustments).Error; err != nil {
		t.Fatal(err)
	}
	if adjustments != 1 {
		t.Fatalf("adjustments = %d, want one settlement", adjustments)
	}
	if got := loanPositionQuantity(t, g, uid, acct); !got.Equal(decimal.RequireFromString("-118000")) {
		t.Fatalf("balance after missing-split statement = %s, want -118000", got)
	}
}

// Overlay 3: if bank sync resumes on a loan account, the newer report decides
// the balance, as it already does for other accounts.
func TestLoanStatement_NewerBankReportIsLatest(t *testing.T) {
	svc, uid, acct, g := newLoanStatementAccount(t)
	ctx := context.Background()
	_, _ = previewAndCommitLoan(t, svc, uid, acct, loanPDFDoc(), loanStatementExtraction(t,
		[]ingestion.ParsedRow{ingestion.NewRow(1, "2026-05-15", "850.00", "Principal payment", 1)}, "-120000.00", "2026-05-31"))

	usd := usdID(t, g, acct)
	obsRepo := repository.NewBalanceObservationRepository(g)
	bankTime := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	if err := obsRepo.Insert(ctx, &model.AccountBalanceObservation{
		UserID: uid, AccountID: acct, AssetID: usd, ObservedQuantity: decimal.RequireFromString("-119150"),
		AsOf: bankTime, Source: "plaid",
	}); err != nil {
		t.Fatal(err)
	}
	view := service.NewReconciliationService(repository.NewTransactionRepository(g), obsRepo, repository.NewAccountRepository(g), 0.01).WithDB(g)
	report, err := view.Report(ctx, uid, acct)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Checkpoints) < 2 {
		t.Fatalf("checkpoints = %+v, want the statement and the bank report", report.Checkpoints)
	}
	first := report.Checkpoints[0]
	if first.Source != "plaid" || !first.Latest || !first.ObservedQuantity.Equal(decimal.RequireFromString("-119150")) {
		t.Fatalf("newest checkpoint = %+v, want the newer bank report to be the comparison", first)
	}
	for _, cp := range report.Checkpoints[1:] {
		if cp.Latest {
			t.Fatalf("older checkpoint %+v is still latest", cp)
		}
	}
}
