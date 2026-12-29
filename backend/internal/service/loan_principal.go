package service

import (
	"context"
	"strings"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// loanBankCategory names the bank payment category of the same loan kind, so
// the import filer resolves its default through the existing
// plaid_category_map: mortgage to Rent/Mortgage, car to Transportation,
// student to Education and any other loan to Transfer.
func loanBankCategory(a *model.Account, ext *ingestion.Extraction) repository.BankCategory {
	parts := []string{a.Name, a.InstitutionSlug}
	if ext != nil {
		if ext.Statement != nil {
			parts = append(parts, ext.Statement.Institution)
			for _, issue := range ext.Statement.Issues {
				parts = append(parts, issue.Message)
			}
		}
		for _, r := range ext.Rows {
			parts = append(parts, r.Description, r.SourceText)
		}
	}
	text := strings.ToLower(strings.Join(parts, " "))
	switch {
	case containsAny(text, "student", "tuition", "education loan"):
		return repository.BankCategory{Primary: "LOAN_PAYMENTS", Detailed: "LOAN_PAYMENTS_STUDENT_LOAN_PAYMENT", Confidence: "HIGH"}
	case containsAny(text, "auto", "car loan", "car payment", "vehicle", "motorcycle", "boat loan"):
		return repository.BankCategory{Primary: "LOAN_PAYMENTS", Detailed: "LOAN_PAYMENTS_CAR_PAYMENT", Confidence: "HIGH"}
	case containsAny(text, "mortgage", "home loan", "home equity", "home lending", "home finance", "heloc", "housing loan", "real estate") ||
		ext != nil && ext.Loan != nil && (ext.Loan.Escrow != nil || ext.Loan.EscrowBalance != nil):
		return repository.BankCategory{Primary: "LOAN_PAYMENTS", Detailed: "LOAN_PAYMENTS_MORTGAGE_PAYMENT", Confidence: "HIGH"}
	default:
		return repository.BankCategory{Primary: "LOAN_PAYMENTS", Detailed: "LOAN_PAYMENTS_OTHER_PAYMENT", Confidence: "HIGH"}
	}
}

func containsAny(text string, words ...string) bool {
	for _, w := range words {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// ownerLoanPrincipalCategory returns the category the owner last chose by hand
// for a positive principal entry of this loan account, if any.
func ownerLoanPrincipalCategory(ctx context.Context, db *gorm.DB, userID, accountID int64) *int64 {
	if db == nil {
		return nil
	}
	var id int64
	err := db.WithContext(ctx).Raw(`SELECT category_id FROM transactions
		WHERE user_id = ? AND account_id = ? AND kind = 'flow' AND amount > 0
		  AND category_id IS NOT NULL AND categorization_method = 'manual' AND deleted_at IS NULL
		ORDER BY transaction_date DESC, id DESC LIMIT 1`, userID, accountID).Scan(&id).Error
	if err != nil || id == 0 {
		return nil
	}
	return &id
}

// fileLoanPrincipal files a positive principal row on a loan account through
// the ordinary filer: the owner's rule first, then the category they chose for
// this account's principal before, then the default for the same loan kind's
// bank payment from plaid_category_map.
func fileLoanPrincipal(filer *Filer, t *model.Transaction, bank repository.BankCategory, ownerCategory *int64) {
	ruleSets := filer.Rule(t).SetsCategory()
	filer.File(t, bank)
	if !ruleSets && ownerCategory != nil {
		t.CategoryID = new(*ownerCategory)
		t.CategorizationMethod = new(MethodHistory)
		t.CategorizationRuleID = nil
	}
}

// compatibleLoanAmount treats a missing value as compatible with any printed
// one, so a hand-entered payment with only principal and interest matches the
// statement's fuller breakdown of the same payment.
func compatibleLoanAmount(existing, incoming *decimal.Decimal) bool {
	if existing == nil || incoming == nil {
		return true
	}
	return existing.Equal(*incoming)
}

// sameLoanPayment reports whether two rows describe the same payment by day,
// principal and every part both rows state.
func sameLoanPayment(a, b model.LoanPayment) bool {
	if !a.PaymentDate.Equal(b.PaymentDate) {
		return false
	}
	if !compatibleLoanAmount(a.Principal, b.Principal) {
		return false
	}
	return compatibleLoanAmount(a.Total, b.Total) && compatibleLoanAmount(a.Interest, b.Interest) &&
		compatibleLoanAmount(a.Escrow, b.Escrow) && compatibleLoanAmount(a.Fees, b.Fees) &&
		compatibleLoanAmount(a.Unapplied, b.Unapplied)
}
