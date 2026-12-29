package service

import (
	"context"
	"strings"
	"unicode"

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
	// "Auto" names a car loan in a lender's or account's name; in a payment
	// description it usually means an automatic payment.
	names := []string{a.Name, a.InstitutionSlug}
	if ext != nil && ext.Statement != nil {
		names = append(names, ext.Statement.Institution)
	}
	named := strings.ToLower(strings.Join(names, " "))
	switch {
	case containsAny(text, "mortgage", "home loan", "home equity", "home lending", "home finance", "heloc", "housing loan", "real estate") ||
		ext != nil && ext.Loan != nil && (ext.Loan.Escrow != nil || ext.Loan.EscrowBalance != nil):
		return repository.BankCategory{Primary: "LOAN_PAYMENTS", Detailed: "LOAN_PAYMENTS_MORTGAGE_PAYMENT", Confidence: "HIGH"}
	case containsAny(text, "student", "tuition", "education loan"):
		return repository.BankCategory{Primary: "LOAN_PAYMENTS", Detailed: "LOAN_PAYMENTS_STUDENT_LOAN_PAYMENT", Confidence: "HIGH"}
	case containsLoanWord(text, "car", "cars", "vehicle", "vehicles", "motorcycle", "motorcycles") ||
		containsLoanWord(named, "auto") ||
		containsAny(text, "car loan", "car payment", "car note", "auto loan", "auto finance", "auto credit", "auto note", "auto payment", "auto refinance", "boat loan"):
		return repository.BankCategory{Primary: "LOAN_PAYMENTS", Detailed: "LOAN_PAYMENTS_CAR_PAYMENT", Confidence: "HIGH"}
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

// containsLoanWord matches whole words only, so "auto" is never found inside
// "AutoPay" or "Automatic payment" and "car" is never found inside "card".
func containsLoanWord(text string, words ...string) bool {
	fields := strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	for _, f := range fields {
		for _, w := range words {
			if f == w {
				return true
			}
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

// priorLoanDefaultCategory is the default an earlier imported principal row on
// this loan account got from plaid_category_map, if any. A hand-entered
// payment follows it so one account does not switch categories between an
// imported statement and a later manual payment.
func priorLoanDefaultCategory(ctx context.Context, db *gorm.DB, userID, accountID int64) *int64 {
	if db == nil {
		return nil
	}
	var id int64
	err := db.WithContext(ctx).Raw(`SELECT category_id FROM transactions
		WHERE user_id = ? AND account_id = ? AND kind = 'flow' AND amount > 0
		  AND category_id IS NOT NULL AND categorization_method = ? AND deleted_at IS NULL
		ORDER BY transaction_date DESC, id DESC LIMIT 1`, userID, accountID, MethodBank).Scan(&id).Error
	if err != nil || id == 0 {
		return nil
	}
	return &id
}

// accountTermsHaveEscrow reports whether any statement or manual terms for
// this loan include an escrow, which marks a mortgage even when the account
// name alone does not.
func accountTermsHaveEscrow(ctx context.Context, db *gorm.DB, userID, accountID int64) bool {
	if db == nil {
		return false
	}
	var count int64
	err := db.WithContext(ctx).Model(&model.LoanTerm{}).
		Where("user_id = ? AND account_id = ? AND (escrow IS NOT NULL OR escrow_balance IS NOT NULL)", userID, accountID).
		Count(&count).Error
	return err == nil && count > 0
}

// fileLoanPrincipal files a positive principal row on a loan account through
// the ordinary filer: the owner's rule first, then the category they chose for
// this account's principal before, then the same default earlier imported
// principal rows got, then the default for the same loan kind's bank payment
// from plaid_category_map.
func fileLoanPrincipal(filer *Filer, t *model.Transaction, bank repository.BankCategory, ownerCategory, priorDefault *int64) {
	ruleSets := filer.Rule(t).SetsCategory()
	filer.File(t, bank)
	if ruleSets {
		return
	}
	if ownerCategory != nil {
		t.CategoryID = new(*ownerCategory)
		t.CategorizationMethod = new(MethodHistory)
		t.CategorizationRuleID = nil
		return
	}
	if priorDefault != nil {
		t.CategoryID = new(*priorDefault)
		t.CategorizationMethod = new(MethodBank)
		t.CategorizationRuleID = nil
	}
}

// sameLoanPayment reports whether two rows describe the same payment by day,
// principal and every part both rows state. At least one amount has to be
// stated by both rows, so a payment with only fees or only principal does not
// silently merge into a different payment on the same day.
func sameLoanPayment(a, b model.LoanPayment) bool {
	if !a.PaymentDate.Equal(b.PaymentDate) {
		return false
	}
	shared := false
	same := func(x, y *decimal.Decimal) bool {
		if x == nil || y == nil {
			return true
		}
		shared = true
		return x.Equal(*y)
	}
	if !same(a.Total, b.Total) || !same(a.Principal, b.Principal) || !same(a.Interest, b.Interest) ||
		!same(a.Escrow, b.Escrow) || !same(a.Fees, b.Fees) || !same(a.Unapplied, b.Unapplied) {
		return false
	}
	return shared
}
