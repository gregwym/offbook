package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/repository"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

// CardCreditInfo explains new money in on a credit card. It can be a
// repayment, a refund or a reward, so it counts as nothing until it has a
// category. RowKey names the row in a request that chooses one.
type CardCreditInfo struct {
	RowKey        string `json:"row_key"`
	Detail        string `json:"detail"`
	CategoryID    *int64 `json:"category_id,omitempty"`
	CategoryName  string `json:"category_name,omitempty"`
	NeedsCategory bool   `json:"needs_category,omitempty"`
}

// cardCreditRowKey identifies the exact original source row. Page and line
// alone are not enough when a document has multiple pages or repeated rows.
func cardCreditRowKey(row ingestion.ParsedRow) string {
	parts := []string{
		fmt.Sprint(row.Page),
		fmt.Sprint(row.Line),
		row.Date.UTC().Format("2006-01-02"),
		row.Amount.String(),
		strings.TrimSpace(row.Description),
		row.Activity,
		row.Symbol,
		row.Currency,
		row.Reference,
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

// fileImport files the new rows, for a preview as for the import itself.
// choices are the categories the owner picked in the preview.
func (s *TransactionService) fileImport(ctx context.Context, a *model.Account, lines []importLine, choices map[string]int64, loanBank repository.BankCategory) error {
	filer, err := s.filer(ctx, a.UserID)
	if err != nil {
		return err
	}
	var ownerLoanCategory *int64
	if a.AccountType == "loan" && s.db != nil {
		ownerLoanCategory = s.ownerLoanPrincipalCategoryCached(ctx, a.UserID, a.ID)
	}
	credits := map[string]*importLine{}
	for i := range lines {
		l := &lines[i]
		if l.result.Status != ImportNew {
			continue
		}
		if l.row.Cash != nil {
			// A trade has its own category unless a rule says otherwise.
			filer.Rule(&l.tx).SetActions(&l.tx)
			continue
		}
		if model.IsLiabilityAccountType(a.AccountType) && l.row.Symbol == "" && l.row.Amount.IsPositive() {
			if a.AccountType == "loan" {
				// Money in on a loan reduces the principal owed and is never
				// income. It files next to the bank payment of the same loan
				// kind. The owner's rule and earlier choice for this account
				// come first.
				fileLoanPrincipal(filer, &l.tx, loanBank, ownerLoanCategory, nil)
				continue
			}
			filer.File(&l.tx, repository.BankCategory{})
			credits[cardCreditRowKey(l.row)] = l
			continue
		}
		if a.AccountType == "loan" && l.row.Symbol == "" && l.row.Cash == nil && l.row.Amount.IsNegative() {
			// Interest or a fee added to what is owed is spending under its
			// own category (#1247). A draw or advance stays unfiled.
			if part := loanDebtChargePart(l.row.Description); part != "" {
				mortgage := loanBank.Detailed == "LOAN_PAYMENTS_MORTGAGE_PAYMENT" || s.accountTermsHaveEscrowCached(ctx, a.UserID, a.ID)
				if s.fileLoanDebtCharge(ctx, filer, &l.tx, part, mortgage) {
					continue
				}
			}
		}
		filer.File(&l.tx, statedCategory(l.row, model.IsPortfolioAccountType(a.AccountType)))
	}
	for key, id := range choices {
		l, ok := credits[key]
		if !ok {
			return ErrDifferenceChanged
		}
		if _, ok := filer.categories[id]; !ok {
			return ErrInvalidCategory
		}
		l.tx.CategoryID, l.tx.CategorizationMethod, l.tx.CategorizationRuleID = &id, new("manual"), nil
	}
	for key, l := range credits {
		l.result.CardCredit = filer.explainCredit(l.tx.CategoryID)
		l.result.CardCredit.RowKey = key
	}
	return nil
}

// statedCategory is what a file says a line is, in the words an institution
// uses for its own activity. Money in or out of an investment account is a
// transfer. At a bank the same words cover pay and cash spent, so there they
// say nothing.
func statedCategory(row ingestion.ParsedRow, portfolio bool) repository.BankCategory {
	switch kind := row.Kind(); kind {
	case ingestion.ActivitySplit:
		if row.Symbol != "" {
			return splitCategory
		}
	case "dividend", "interest", "reward", "fee":
		return repository.BankCategory{Product: "investment", Subtype: kind}
	case "deposit", "withdrawal", "transfer":
		if portfolio && row.Symbol == "" {
			return movedCategory
		}
	}
	return repository.BankCategory{}
}

func (f *Filer) explainCredit(id *int64) *CardCreditInfo {
	if id == nil {
		return &CardCreditInfo{NeedsCategory: true, Detail: "Not counted until it has a category."}
	}
	c := f.categories[*id]
	info := &CardCreditInfo{CategoryID: id, CategoryName: c.Name}
	var parent model.Category
	if c.ParentID != nil {
		parent = f.categories[*c.ParentID]
	}
	switch {
	case model.IsUncountedCategory(&c, &parent):
		info.Detail = c.Name + ": not counted as income or spending."
	case model.IsIncomeCategory(&c, &parent):
		info.Detail = c.Name + ": counted as income."
	default:
		info.Detail = c.Name + ": a refund that reduces spending in " + c.Name + "."
	}
	return info
}
