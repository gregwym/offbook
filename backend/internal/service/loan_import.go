package service

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"

	"github.com/gregwym/offbook/backend/internal/model"
	"github.com/gregwym/offbook/backend/internal/service/ingestion"
)

func copyDecimalPtr(d *decimal.Decimal) *decimal.Decimal {
	if d == nil {
		return nil
	}
	v := *d
	return &v
}

func cloneLoanDetails(in *ingestion.LoanDetails) *ingestion.LoanDetails {
	if in == nil {
		return nil
	}
	out := &ingestion.LoanDetails{
		EffectiveOn: in.EffectiveOn, Rate: copyDecimalPtr(in.Rate), RateType: in.RateType,
		RateChangesOn: in.RateChangesOn, PrincipalAndInterest: copyDecimalPtr(in.PrincipalAndInterest),
		Escrow: copyDecimalPtr(in.Escrow), MaturesOn: in.MaturesOn, InterestOnlyUntil: in.InterestOnlyUntil,
		OpenedOn: in.OpenedOn, OriginalAmount: copyDecimalPtr(in.OriginalAmount),
		CreditLimit: copyDecimalPtr(in.CreditLimit), EscrowBalance: copyDecimalPtr(in.EscrowBalance),
	}
	for _, p := range in.Payments {
		out.Payments = append(out.Payments, ingestion.LoanPayment{
			Date: p.Date, Total: copyDecimalPtr(p.Total), Principal: copyDecimalPtr(p.Principal),
			Interest: copyDecimalPtr(p.Interest), Escrow: copyDecimalPtr(p.Escrow),
			Fees: copyDecimalPtr(p.Fees), Unapplied: copyDecimalPtr(p.Unapplied),
		})
	}
	return out
}

func loanDetailsToParts(d *ingestion.LoanDetails) LoanTermParts {
	return LoanTermParts{
		Rate: d.Rate, RateType: d.RateType, RateChangesOn: d.RateChangesOn,
		PrincipalAndInterest: d.PrincipalAndInterest, Escrow: d.Escrow,
		MaturesOn: d.MaturesOn, InterestOnlyUntil: d.InterestOnlyUntil,
		OpenedOn: d.OpenedOn, OriginalAmount: d.OriginalAmount,
		CreditLimit: d.CreditLimit, EscrowBalance: d.EscrowBalance,
	}
}

func anyLoanTermValue(d *ingestion.LoanDetails) bool {
	return d.Rate != nil || d.RateType != "" || d.RateChangesOn != nil || d.PrincipalAndInterest != nil ||
		d.Escrow != nil || d.MaturesOn != nil || d.InterestOnlyUntil != nil || d.OpenedOn != nil ||
		d.OriginalAmount != nil || d.CreditLimit != nil || d.EscrowBalance != nil
}

func loanStatementDay(ext *ingestion.Extraction) (time.Time, bool) {
	if ext.Statement != nil {
		for _, s := range []string{ext.Statement.ClosingDate, ext.Statement.PeriodEnd, ext.Statement.PeriodStart} {
			if t, err := time.Parse(time.DateOnly, s); err == nil {
				return t, true
			}
		}
	}
	if ext.ClosingBalanceAt != nil {
		return *ext.ClosingBalanceAt, true
	}
	return time.Time{}, false
}

// prepareLoanImport reconciles the printed payment list with the principal
// entries, supplements missing principal payments, adds the original-amount
// balance report, and builds the preview. It returns the normalized details
// and the extraction rows with any added report row.
func prepareLoanImport(ext *ingestion.Extraction, previousTerms []model.LoanTerm) (*ingestion.LoanDetails, *LoanPreview, []ingestion.ParsedRow, []ingestion.StatementIssue) {
	if ext == nil || ext.Loan == nil {
		return nil, nil, nil, nil
	}
	details := cloneLoanDetails(ext.Loan)
	preview := &LoanPreview{Payments: []LoanPaymentData{}}
	var issues []ingestion.StatementIssue
	note := func(code, msg string) {
		issues = append(issues, ingestion.StatementIssue{Code: code, Message: msg})
		preview.Notes = append(preview.Notes, msg)
	}

	// 1. Payment parts add up to the printed total.
	for _, p := range details.Payments {
		if p.Total == nil {
			continue
		}
		sum := decimal.Zero
		for _, part := range []*decimal.Decimal{p.Principal, p.Interest, p.Escrow, p.Fees, p.Unapplied} {
			if part != nil {
				sum = sum.Add(*part)
			}
		}
		if !sum.Equal(*p.Total) {
			note("loan_payment_mismatch", fmt.Sprintf("Payment on %s: the parts add up to %s but the printed total is %s. The printed figures are kept.",
				p.Date.Format(time.DateOnly), sum.StringFixed(2), p.Total.StringFixed(2)))
		}
	}

	// 2. Payment principal matches the positive principal entries.
	positive := []ingestion.ParsedRow{}
	positiveSum := decimal.Zero
	for _, r := range ext.Rows {
		if !r.Report() && r.Amount.IsPositive() {
			positive = append(positive, r)
			positiveSum = positiveSum.Add(r.Amount)
		}
	}
	unmatched := append([]ingestion.ParsedRow{}, positive...)
	paymentPrincipal := decimal.Zero
	for _, p := range details.Payments {
		if p.Principal == nil {
			continue
		}
		paymentPrincipal = paymentPrincipal.Add(*p.Principal)
		for i := range unmatched {
			if unmatched[i].Amount.Equal(*p.Principal) {
				unmatched = append(unmatched[:i], unmatched[i+1:]...)
				break
			}
		}
	}
	for _, r := range unmatched {
		amt := r.Amount
		details.Payments = append(details.Payments, ingestion.LoanPayment{Date: r.Date, Principal: &amt})
		paymentPrincipal = paymentPrincipal.Add(amt)
		note("loan_payment_missing", fmt.Sprintf("A principal payment of %s on %s was listed only in the principal entries; added it to the payment list.",
			amt.StringFixed(2), r.Date.Format(time.DateOnly)))
	}
	if !paymentPrincipal.Equal(positiveSum) {
		note("loan_principal_mismatch", fmt.Sprintf("The payment list adds up to %s principal but the principal entries add up to %s. The printed figures are kept.",
			paymentPrincipal.StringFixed(2), positiveSum.StringFixed(2)))
	}

	// 3. Original amount as a balance report on the loan date, unless this is
	// a line of credit.
	rows := append([]ingestion.ParsedRow{}, ext.Rows...)
	if details.OriginalAmount != nil && details.OpenedOn != nil && details.CreditLimit == nil {
		amount := details.OriginalAmount.Neg()
		exists := false
		for _, r := range ext.Rows {
			if r.Activity == "closing" && r.Date.Equal(*details.OpenedOn) && r.Amount.Equal(amount) {
				exists = true
			}
		}
		if ext.ClosingBalance != nil && ext.ClosingBalanceAt != nil && ext.ClosingBalanceAt.Equal(*details.OpenedOn) && ext.ClosingBalance.Equal(amount) {
			exists = true
		}
		if !exists {
			desc := "Original loan amount"
			rows = append(rows, ingestion.ParsedRow{
				Line: -1, Date: *details.OpenedOn, Amount: amount, Activity: "closing",
				Description: desc, Confidence: 1, SourceText: desc, SourceLocator: "loan terms",
			})
		}
	}

	// Preview terms and what changed from the terms before that day.
	parts := loanDetailsToParts(details)
	preview.Terms = loanPartsJSON(parts)
	if details.EffectiveOn != nil {
		preview.EffectiveOn = details.EffectiveOn.Format(time.DateOnly)
		if len(previousTerms) > 0 {
			prev := EffectiveLoanTerms(previousTerms, details.EffectiveOn.AddDate(0, 0, -1))
			prevJSON := loanPartsJSON(prev)
			preview.Previous = &prevJSON
			preview.Changed = loanTermFields(&prev, &parts)
		}
	} else {
		preview.Changed = loanTermFields(nil, &parts)
	}
	for _, p := range details.Payments {
		preview.Payments = append(preview.Payments, LoanPaymentData{
			Date: p.Date.Format(time.DateOnly), Total: p.Total, Principal: p.Principal,
			Interest: p.Interest, Escrow: p.Escrow, Fees: p.Fees, Unapplied: p.Unapplied, Source: "statement",
		})
	}
	return details, preview, rows, issues
}

// saveLoanImport writes the statement's terms and payments in the caller's
// transaction. A byte-identical import already standing in this account keeps
// its rows, so importing the same file twice does not double them. A payment
// another statement already lists is matched one-to-one and remembers both
// imports, so a re-downloaded or overlapping statement does not add it again
// and undoing one import leaves it while the other statement still lists it.
func saveLoanImport(ctx context.Context, tx *gorm.DB, uid, aid, jobID int64, details *ingestion.LoanDetails, ext *ingestion.Extraction) error {
	if tx == nil || details == nil {
		return nil
	}
	var prior int64
	if err := tx.WithContext(ctx).Raw(`SELECT count(*) FROM ingestion_jobs j
		WHERE j.user_id = ? AND j.account_id = ? AND j.id <> ? AND j.status = 'completed' AND j.undone_at IS NULL
		  AND j.content_hash IS NOT NULL AND j.content_hash = (SELECT content_hash FROM ingestion_jobs WHERE id = ?)`,
		uid, aid, jobID, jobID).Scan(&prior).Error; err != nil {
		return err
	}
	if prior > 0 {
		return nil
	}
	job := jobID
	if anyLoanTermValue(details) {
		effective := details.EffectiveOn
		if effective == nil {
			if day, ok := loanStatementDay(ext); ok {
				effective = &day
			}
		}
		if effective != nil {
			term := &model.LoanTerm{
				UserID: uid, AccountID: aid, EffectiveOn: *effective,
				Rate: copyDecimalPtr(details.Rate), RateChangesOn: details.RateChangesOn,
				PrincipalAndInterest: copyDecimalPtr(details.PrincipalAndInterest),
				Escrow:               copyDecimalPtr(details.Escrow), MaturesOn: details.MaturesOn,
				InterestOnlyUntil: details.InterestOnlyUntil, OpenedOn: details.OpenedOn,
				OriginalAmount: copyDecimalPtr(details.OriginalAmount),
				CreditLimit:    copyDecimalPtr(details.CreditLimit),
				EscrowBalance:  copyDecimalPtr(details.EscrowBalance),
				Source:         model.LoanTermStatement, ImportJobID: &job,
			}
			if details.RateType != "" {
				rt := details.RateType
				term.RateType = &rt
			}
			if err := tx.WithContext(ctx).Create(term).Error; err != nil {
				return err
			}
		}
	}
	var existing []model.LoanPayment
	if err := tx.WithContext(ctx).Where("user_id = ? AND account_id = ?", uid, aid).Order("id ASC").Find(&existing).Error; err != nil {
		return err
	}
	used := map[int64]bool{}
	for _, p := range details.Payments {
		day := p.Date
		payment := &model.LoanPayment{
			UserID: uid, AccountID: aid, PaymentDate: day,
			Total: copyDecimalPtr(p.Total), Principal: copyDecimalPtr(p.Principal),
			Interest: copyDecimalPtr(p.Interest), Escrow: copyDecimalPtr(p.Escrow),
			Fees: copyDecimalPtr(p.Fees), Unapplied: copyDecimalPtr(p.Unapplied),
			Source: "statement", ImportJobID: &job, ImportJobIDs: model.LoanJobIDs{jobID},
		}
		duplicate := false
		for i := range existing {
			e := &existing[i]
			if used[e.ID] || !sameLoanPayment(*e, *payment) {
				continue
			}
			used[e.ID] = true
			duplicate = true
			if e.Source == "statement" && !slices.Contains(e.ImportJobIDs, jobID) {
				e.ImportJobIDs = append(e.ImportJobIDs, jobID)
				if err := tx.WithContext(ctx).Model(&model.LoanPayment{}).Where("id = ?", e.ID).
					Update("import_job_ids", e.ImportJobIDs).Error; err != nil {
					return err
				}
			}
			break
		}
		if duplicate {
			continue
		}
		if err := tx.WithContext(ctx).Create(payment).Error; err != nil {
			return err
		}
	}
	return nil
}

// linkLoanPayments points imported payments at the principal entry booked by
// the same import when date and principal match one.
func linkLoanPayments(ctx context.Context, tx *gorm.DB, uid, aid, jobID int64) error {
	if tx == nil {
		return nil
	}
	var txs []model.Transaction
	if err := tx.WithContext(ctx).Where("user_id = ? AND account_id = ? AND import_job_id = ? AND deleted_at IS NULL AND amount > 0", uid, aid, jobID).
		Order("transaction_date ASC, id ASC").Find(&txs).Error; err != nil {
		return err
	}
	var payments []model.LoanPayment
	if err := tx.WithContext(ctx).Where("user_id = ? AND account_id = ? AND import_job_id = ? AND principal_transaction_id IS NULL", uid, aid, jobID).
		Order("payment_date ASC, id ASC").Find(&payments).Error; err != nil {
		return err
	}
	used := map[int64]bool{}
	for i := range payments {
		p := &payments[i]
		if p.Principal == nil || !p.Principal.IsPositive() {
			continue
		}
		for _, t := range txs {
			if used[t.ID] || !t.TransactionDate.Equal(p.PaymentDate) || !t.Amount.Equal(*p.Principal) {
				continue
			}
			used[t.ID] = true
			p.PrincipalTransactionID = &t.ID
			if err := tx.WithContext(ctx).Model(&model.LoanPayment{}).Where("id = ?", p.ID).Update("principal_transaction_id", t.ID).Error; err != nil {
				return err
			}
			break
		}
	}
	return nil
}

// deleteLoanImport removes what an undone import wrote to the loan tables. A
// payment another active statement still lists stays and only forgets this
// import; a manual payment always stays.
func deleteLoanImport(ctx context.Context, tx *gorm.DB, uid, aid, jobID int64) error {
	if tx == nil {
		return nil
	}
	var payments []model.LoanPayment
	if err := tx.WithContext(ctx).Where("user_id = ? AND account_id = ?", uid, aid).Find(&payments).Error; err != nil {
		return err
	}
	for _, p := range payments {
		listed := slices.Contains(p.ImportJobIDs, jobID)
		owned := p.ImportJobID != nil && *p.ImportJobID == jobID && len(p.ImportJobIDs) == 0
		if !listed && !owned {
			continue
		}
		rest := slices.DeleteFunc(slices.Clone([]int64(p.ImportJobIDs)), func(id int64) bool { return id == jobID })
		if p.Source != "statement" {
			if listed {
				if err := tx.WithContext(ctx).Model(&model.LoanPayment{}).Where("id = ?", p.ID).
					Update("import_job_ids", model.LoanJobIDs(rest)).Error; err != nil {
					return err
				}
			}
			continue
		}
		if len(rest) == 0 {
			if err := tx.WithContext(ctx).Delete(&model.LoanPayment{}, p.ID).Error; err != nil {
				return err
			}
			continue
		}
		updates := map[string]any{"import_job_ids": model.LoanJobIDs(rest)}
		if p.ImportJobID == nil || *p.ImportJobID == jobID {
			updates["import_job_id"] = rest[0]
		}
		if p.PrincipalTransactionID != nil {
			var active int64
			if err := tx.WithContext(ctx).Raw(`SELECT count(*) FROM transactions WHERE id = ? AND deleted_at IS NULL`,
				*p.PrincipalTransactionID).Scan(&active).Error; err != nil {
				return err
			}
			if active == 0 {
				updates["principal_transaction_id"] = nil
			}
		}
		if err := tx.WithContext(ctx).Model(&model.LoanPayment{}).Where("id = ?", p.ID).Updates(updates).Error; err != nil {
			return err
		}
	}
	return tx.WithContext(ctx).Where("user_id = ? AND account_id = ? AND import_job_id = ?", uid, aid, jobID).Delete(&model.LoanTerm{}).Error
}

func dayOfDate(t time.Time) string { return t.UTC().Format("2006-01-02") }
