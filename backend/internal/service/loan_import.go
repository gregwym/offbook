package service

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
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
	if in.PaidInPeriod != nil {
		out.PaidInPeriod = &ingestion.LoanPeriod{
			Total: copyDecimalPtr(in.PaidInPeriod.Total), Principal: copyDecimalPtr(in.PaidInPeriod.Principal),
			Interest: copyDecimalPtr(in.PaidInPeriod.Interest), Escrow: copyDecimalPtr(in.PaidInPeriod.Escrow),
			Fees: copyDecimalPtr(in.PaidInPeriod.Fees), Unapplied: copyDecimalPtr(in.PaidInPeriod.Unapplied),
		}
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

// derivedPeriodSource is the visible source of a principal row worked out
// from the statement's period total; it never pretends to be a verbatim quote.
const derivedPeriodSource = "Calculated from the period total minus separately printed payments"

type loanAmounts [5]decimal.Decimal

func decimalOrZero(d *decimal.Decimal) decimal.Decimal {
	if d == nil {
		return decimal.Zero
	}
	return *d
}

func loanPaymentAmounts(p ingestion.LoanPayment) loanAmounts {
	return loanAmounts{decimalOrZero(p.Principal), decimalOrZero(p.Interest), decimalOrZero(p.Escrow), decimalOrZero(p.Fees), decimalOrZero(p.Unapplied)}
}

func loanPeriodAmounts(p *ingestion.LoanPeriod) loanAmounts {
	return loanAmounts{decimalOrZero(p.Principal), decimalOrZero(p.Interest), decimalOrZero(p.Escrow), decimalOrZero(p.Fees), decimalOrZero(p.Unapplied)}
}

func (a loanAmounts) sum() decimal.Decimal {
	out := decimal.Zero
	for _, v := range a {
		out = out.Add(v)
	}
	return out
}

func (a loanAmounts) nonNegative() bool {
	for _, v := range a {
		if v.IsNegative() {
			return false
		}
	}
	return true
}

func (a loanAmounts) plus(b loanAmounts) loanAmounts {
	var out loanAmounts
	for i := range a {
		out[i] = a[i].Add(b[i])
	}
	return out
}

func (a loanAmounts) minus(b loanAmounts) loanAmounts {
	var out loanAmounts
	for i := range a {
		out[i] = a[i].Sub(b[i])
	}
	return out
}

func paymentHasBreakdown(p ingestion.LoanPayment) bool {
	return p.Principal != nil || p.Interest != nil || p.Escrow != nil || p.Fees != nil || p.Unapplied != nil
}

func periodHasValue(p *ingestion.LoanPeriod) bool {
	return p != nil && (p.Total != nil || p.Principal != nil || p.Interest != nil ||
		p.Escrow != nil || p.Fees != nil || p.Unapplied != nil)
}

func decimalPtr(d decimal.Decimal) *decimal.Decimal {
	v := d
	return &v
}

func derivedRowLine(rows []ingestion.ParsedRow) int {
	line := -2
	for {
		used := false
		for _, r := range rows {
			if r.Line == line {
				used = true
				break
			}
		}
		if !used {
			return line
		}
		line--
	}
}

func hasPositiveRow(rows []ingestion.ParsedRow, day time.Time, amount decimal.Decimal) bool {
	for _, r := range rows {
		if !r.Report() && r.Amount.IsPositive() && r.Date.Format(time.DateOnly) == day.Format(time.DateOnly) && r.Amount.Equal(amount) {
			return true
		}
	}
	return false
}

func derivedPrincipalRow(line int, day time.Time, amount decimal.Decimal, description string) ingestion.ParsedRow {
	return ingestion.ParsedRow{
		Line: line, Date: day, Amount: amount, Description: description, Confidence: 1,
		SourceText: derivedPeriodSource, SourceLocator: "derived from period total",
	}
}

// loanPaymentsInStatementPeriod reports whether every payment falls in the
// statement's printed period. A file with several months' statements can
// otherwise mix the period totals; an unclear period is never used.
func loanPaymentsInStatementPeriod(payments []ingestion.LoanPayment, st *ingestion.StatementMetadata) bool {
	if st == nil {
		return true
	}
	parse := func(v string) *time.Time {
		v = strings.TrimSpace(v)
		if v == "" {
			return nil
		}
		t, err := time.Parse(time.DateOnly, v)
		if err != nil {
			return nil
		}
		return &t
	}
	start := parse(st.PeriodStart)
	end := parse(st.PeriodEnd)
	if end == nil {
		end = parse(st.ClosingDate)
	}
	if start == nil && end == nil {
		return true
	}
	for _, p := range payments {
		day := time.Date(p.Date.Year(), p.Date.Month(), p.Date.Day(), 0, 0, 0, 0, time.UTC)
		if start != nil && day.Before(*start) {
			return false
		}
		if end != nil && day.After(*end) {
			return false
		}
	}
	return true
}

// supplementPaymentsFromPeriod completes payments that have no breakdown from
// the statement's printed period total. It subtracts payments that already
// carry a printed breakdown and applies the remainder only when every part is
// non-negative and adds up exactly to the unsplit payments' printed totals.
// One unsplit payment gets the remainder as its breakdown; several stay
// unsplit and get one combined principal row dated at the last of them.
func supplementPaymentsFromPeriod(details *ingestion.LoanDetails, st *ingestion.StatementMetadata, rows *[]ingestion.ParsedRow, combined map[int]bool) bool {
	period := details.PaidInPeriod
	if !periodHasValue(period) || len(details.Payments) == 0 || !loanPaymentsInStatementPeriod(details.Payments, st) {
		return false
	}
	var unsplit []int
	var splitParts loanAmounts
	splitTotals := decimal.Zero
	splitTotalsKnown := true
	for i, p := range details.Payments {
		if paymentHasBreakdown(p) {
			splitParts = splitParts.plus(loanPaymentAmounts(p))
			if p.Total == nil {
				splitTotalsKnown = false
			} else {
				splitTotals = splitTotals.Add(*p.Total)
			}
		} else {
			unsplit = append(unsplit, i)
		}
	}
	if len(unsplit) == 0 {
		return false
	}
	parts := loanPeriodAmounts(period)
	if !parts.nonNegative() {
		return false
	}
	sumUnsplit := decimal.Zero
	for _, i := range unsplit {
		p := details.Payments[i]
		if p.Total == nil || p.Total.IsNegative() {
			return false
		}
		sumUnsplit = sumUnsplit.Add(*p.Total)
	}
	remainder := parts.minus(splitParts)
	matched := remainder.nonNegative() && remainder.sum().Equal(sumUnsplit) &&
		(period.Total == nil || (splitTotalsKnown && period.Total.Equal(sumUnsplit.Add(splitTotals))))
	tableExcludesSplit := false
	if !matched {
		matched = parts.sum().Equal(sumUnsplit) && (period.Total == nil || period.Total.Equal(sumUnsplit))
		tableExcludesSplit = matched
		if matched {
			remainder = parts
		}
	}
	if !matched {
		return false
	}
	if tableExcludesSplit && period.Principal != nil {
		// The table left out payments printed separately; their principal is
		// still principal paid this period for reconciliation.
		total := parts[0].Add(splitParts[0])
		period.Principal = &total
	}
	if len(unsplit) == 1 {
		p := &details.Payments[unsplit[0]]
		p.Principal, p.Interest, p.Escrow, p.Fees, p.Unapplied = decimalPtr(remainder[0]), decimalPtr(remainder[1]),
			decimalPtr(remainder[2]), decimalPtr(remainder[3]), decimalPtr(remainder[4])
		if remainder[0].IsPositive() && !hasPositiveRow(*rows, p.Date, remainder[0]) {
			line := derivedRowLine(*rows)
			*rows = append(*rows, derivedPrincipalRow(line, p.Date, remainder[0], "Principal payment"))
		}
		return true
	}
	if remainder[0].IsPositive() {
		last := details.Payments[unsplit[0]].Date
		for _, i := range unsplit[1:] {
			if details.Payments[i].Date.After(last) {
				last = details.Payments[i].Date
			}
		}
		if !hasPositiveRow(*rows, last, remainder[0]) {
			line := derivedRowLine(*rows)
			*rows = append(*rows, derivedPrincipalRow(line, last, remainder[0], fmt.Sprintf("Combined principal of %d payments", len(unsplit))))
			combined[line] = true
		}
	}
	return true
}

var (
	missingNoteRE  = regexp.MustCompile(`(?i)\b(?:no|not|never|without|missing|omitted|unlisted|cannot|could not|does not|doesn't|did not|didn't)\b[^.\n]{0,60}\b(?:listed|printed|shown|included|provided|reported|split|print[a-z]*)\b|\b(?:principal|breakdown)\b[^.\n]{0,60}\b(?:not|never|missing|without|omitted|unlisted|excluded|absent)\b|\b(?:no|without)\b[^.\n]{0,40}\b(?:principal|breakdown)\b`)
	loanEntryRE    = regexp.MustCompile(`(?i)\b(?:principal|breakdowns?|split|payments?|rows?|transactions?)\b`)
	noteSentenceRE = regexp.MustCompile(`[.!?]\s+`)
)

// dropMissingPrincipalSentences removes the sentences that say a payment's
// principal was not printed or listed, and keeps the rest of the note.
func dropMissingPrincipalSentences(note string) string {
	var kept []string
	start := 0
	for _, end := range append(noteSentenceRE.FindAllStringIndex(note, -1), []int{len(note), len(note)}) {
		sentence := strings.TrimSpace(note[start:end[1]])
		start = end[1]
		if sentence == "" || loanEntryRE.MatchString(sentence) && missingNoteRE.MatchString(sentence) {
			continue
		}
		kept = append(kept, sentence)
	}
	return strings.Join(kept, " ")
}

// filterLoanStatementIssues keeps the model's notes that are still true once
// the payments are complete, and removes notes that expose internal field
// names. found is what prepareLoanImport reported about the payments.
func filterLoanStatementIssues(issues []ingestion.StatementIssue, details *ingestion.LoanDetails, found []ingestion.StatementIssue) []ingestion.StatementIssue {
	complete := len(details.Payments) > 0 && !slices.ContainsFunc(found, func(i ingestion.StatementIssue) bool {
		return i.Code == "loan_payment_missing_principal" || i.Code == "loan_payment_mismatch"
	})
	out := make([]ingestion.StatementIssue, 0, len(issues))
	for _, issue := range issues {
		if issue.Code == "statement_note" {
			issue.Message = ingestion.CleanStatementNote(issue.Message)
			if complete {
				issue.Message = dropMissingPrincipalSentences(issue.Message)
			}
			if issue.Message == "" {
				continue
			}
		}
		out = append(out, issue)
	}
	return out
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
	rows := append([]ingestion.ParsedRow{}, ext.Rows...)

	// 0. A period total completes unsplit payments when it matches exactly.
	combinedDerived := map[int]bool{}
	for i, p := range details.Payments {
		// A payment listed in full as principal, such as an extra payment.
		if !paymentHasBreakdown(p) && p.Total != nil && hasPositiveRow(rows, p.Date, *p.Total) {
			details.Payments[i].Principal = copyDecimalPtr(p.Total)
		}
	}
	completed := supplementPaymentsFromPeriod(details, ext.Statement, &rows, combinedDerived)

	// 1. Payment parts add up to the printed total; a payment with no split
	// says its principal was not printed instead of reporting a 0.00 sum,
	// unless the period total already covered it.
	for _, p := range details.Payments {
		if !paymentHasBreakdown(p) {
			if completed {
				continue
			}
			note("loan_payment_missing_principal", fmt.Sprintf("Payment on %s: this payment's principal was not printed, so it was not listed.",
				p.Date.Format(time.DateOnly)))
			continue
		}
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
	for _, r := range rows {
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
		if combinedDerived[r.Line] {
			// One combined principal row covers unsplit payments; it is not a
			// separate payment of its own.
			paymentPrincipal = paymentPrincipal.Add(r.Amount)
			continue
		}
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
	if details.OriginalAmount != nil && details.OpenedOn != nil && details.CreditLimit == nil {
		amount := details.OriginalAmount.Neg()
		exists := false
		for _, r := range rows {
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
