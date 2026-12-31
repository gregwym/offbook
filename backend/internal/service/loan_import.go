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
		Escrow: copyDecimalPtr(in.Escrow), NextPaymentTotal: copyDecimalPtr(in.NextPaymentTotal),
		MaturesOn: in.MaturesOn, InterestOnlyUntil: in.InterestOnlyUntil,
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
	if in.UnsplitPeriod != nil {
		out.UnsplitPeriod = &ingestion.LoanPeriod{
			Total: copyDecimalPtr(in.UnsplitPeriod.Total), Principal: copyDecimalPtr(in.UnsplitPeriod.Principal),
			Interest: copyDecimalPtr(in.UnsplitPeriod.Interest), Escrow: copyDecimalPtr(in.UnsplitPeriod.Escrow),
			Fees: copyDecimalPtr(in.UnsplitPeriod.Fees), Unapplied: copyDecimalPtr(in.UnsplitPeriod.Unapplied),
		}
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

// periodUnsplitRemainder works out the part of the printed period total that
// belongs to payments without a breakdown of their own, after taking out the
// payments that already carry one. The same calculation feeds the preview and
// the committed ledger (#1247).
func periodUnsplitRemainder(period *ingestion.LoanPeriod, payments []ingestion.LoanPayment) (remainder loanAmounts, splitParts loanAmounts, tableExcludesSplit, ok bool) {
	if !periodHasValue(period) || len(payments) == 0 {
		return loanAmounts{}, loanAmounts{}, false, false
	}
	splitTotals := decimal.Zero
	splitTotalsKnown := true
	var unsplitTotals []decimal.Decimal
	for _, p := range payments {
		if paymentHasBreakdown(p) {
			splitParts = splitParts.plus(loanPaymentAmounts(p))
			if p.Total == nil {
				splitTotalsKnown = false
			} else {
				splitTotals = splitTotals.Add(*p.Total)
			}
			continue
		}
		if p.Total == nil || p.Total.IsNegative() {
			return loanAmounts{}, loanAmounts{}, false, false
		}
		unsplitTotals = append(unsplitTotals, *p.Total)
	}
	if len(unsplitTotals) == 0 {
		return loanAmounts{}, loanAmounts{}, false, false
	}
	parts := loanPeriodAmounts(period)
	if !parts.nonNegative() {
		return loanAmounts{}, loanAmounts{}, false, false
	}
	sumUnsplit := decimal.Zero
	for _, v := range unsplitTotals {
		sumUnsplit = sumUnsplit.Add(v)
	}
	remainder = parts.minus(splitParts)
	if remainder.nonNegative() && remainder.sum().Equal(sumUnsplit) &&
		(period.Total == nil || (splitTotalsKnown && period.Total.Equal(sumUnsplit.Add(splitTotals)))) {
		return remainder, splitParts, false, true
	}
	if parts.sum().Equal(sumUnsplit) && (period.Total == nil || period.Total.Equal(sumUnsplit)) {
		return parts, splitParts, true, true
	}
	return loanAmounts{}, loanAmounts{}, false, false
}

// supplementPaymentsFromPeriod completes payments that have no breakdown from
// the statement's printed period total. It subtracts payments that already
// carry a printed breakdown and applies the remainder only when every part is
// non-negative and adds up exactly to the unsplit payments' printed totals.
// One unsplit payment gets the remainder as its breakdown; several stay
// unsplit and get one combined group dated at the last of them.
func supplementPaymentsFromPeriod(details *ingestion.LoanDetails, st *ingestion.StatementMetadata, rows *[]ingestion.ParsedRow, combined map[int]bool) bool {
	period := details.PaidInPeriod
	if !periodHasValue(period) || len(details.Payments) == 0 || !loanPaymentsInStatementPeriod(details.Payments, st) {
		return false
	}
	var unsplit []int
	for i, p := range details.Payments {
		if !paymentHasBreakdown(p) {
			unsplit = append(unsplit, i)
		}
	}
	if len(unsplit) == 0 {
		return false
	}
	remainder, splitParts, tableExcludesSplit, matched := periodUnsplitRemainder(period, details.Payments)
	if !matched {
		return false
	}
	if tableExcludesSplit {
		// The table left out payments printed separately; their parts are
		// still paid this period and belong in the period totals checked
		// against the payment list.
		add := func(field *decimal.Decimal, extra decimal.Decimal) *decimal.Decimal {
			if field == nil {
				return nil
			}
			total := field.Add(extra)
			return &total
		}
		period.Principal = add(period.Principal, splitParts[0])
		period.Interest = add(period.Interest, splitParts[1])
		period.Escrow = add(period.Escrow, splitParts[2])
		period.Fees = add(period.Fees, splitParts[3])
		period.Unapplied = add(period.Unapplied, splitParts[4])
		if period.Total != nil {
			total := *period.Total
			for _, p := range details.Payments {
				if paymentHasBreakdown(p) && p.Total != nil {
					total = total.Add(*p.Total)
				}
			}
			period.Total = &total
		}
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
	details.UnsplitPeriod = &ingestion.LoanPeriod{
		Total: decimalPtr(remainder.sum()), Principal: decimalPtr(remainder[0]),
		Interest: decimalPtr(remainder[1]), Escrow: decimalPtr(remainder[2]),
		Fees: decimalPtr(remainder[3]), Unapplied: decimalPtr(remainder[4]),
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

// ownerLoanPayments reads the payments the owner entered or changed, with the
// breakdown their ledger rows carry.
func ownerLoanPayments(ctx context.Context, db *gorm.DB, uid, aid int64) ([]ingestion.LoanPayment, error) {
	if db == nil {
		return nil, nil
	}
	var stored []model.LoanPayment
	if err := db.WithContext(ctx).Where("user_id = ? AND account_id = ? AND source = 'manual'", uid, aid).
		Order("payment_date ASC, id ASC").Find(&stored).Error; err != nil {
		return nil, err
	}
	var out []ingestion.LoanPayment
	for _, p := range stored {
		group, err := loanGroupOf(ctx, db, p)
		if err != nil {
			return nil, err
		}
		if len(group.Rows) == 0 {
			continue
		}
		parts := group.amounts().period()
		out = append(out, ingestion.LoanPayment{Date: p.PaymentDate, Total: p.Total,
			Principal: parts.Principal, Interest: parts.Interest, Escrow: parts.Escrow, Fees: parts.Fees, Unapplied: p.Unapplied})
	}
	return out, nil
}

// splitFromOwnerPayments gives payments printed without a breakdown the one
// the owner already has on the ledger for the same day and total, so the
// period total is not booked over them again. It changes nothing unless the
// owner's figures fit inside the printed period.
func splitFromOwnerPayments(details *ingestion.LoanDetails, st *ingestion.StatementMetadata, rows *[]ingestion.ParsedRow, owner []ingestion.LoanPayment) {
	if len(owner) == 0 || !loanPaymentsInStatementPeriod(details.Payments, st) {
		return
	}
	whole, _, _, ok := periodUnsplitRemainder(details.PaidInPeriod, details.Payments)
	if !ok {
		return
	}
	printed := whole[0]
	payments := slices.Clone(details.Payments)
	used := map[int]bool{}
	var matched []ingestion.LoanPayment
	unsplit := 0
	var last time.Time
	for i, p := range payments {
		if paymentHasBreakdown(p) {
			continue
		}
		unsplit++
		if p.Date.After(last) {
			last = p.Date
		}
		for j, o := range owner {
			if used[j] || o.Total == nil || !o.Total.Equal(*p.Total) || o.Date.Format(time.DateOnly) != p.Date.Format(time.DateOnly) {
				continue
			}
			used[j] = true
			payments[i] = o
			payments[i].Date = p.Date
			whole = whole.minus(loanPaymentAmounts(o))
			matched = append(matched, payments[i])
			break
		}
	}
	// One unsplit payment is completed by the period itself, and a combined
	// principal entry the statement prints is matched as printed.
	if unsplit < 2 || len(matched) == 0 || !whole.nonNegative() || (len(matched) == unsplit && !whole.sum().IsZero()) ||
		hasPositiveRow(*rows, last, printed) {
		return
	}
	details.Payments = payments
	for _, p := range matched {
		if p.Principal.IsPositive() && !hasPositiveRow(*rows, p.Date, *p.Principal) {
			*rows = append(*rows, derivedPrincipalRow(derivedRowLine(*rows), p.Date, *p.Principal, "Principal payment"))
		}
	}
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
func prepareLoanImport(ext *ingestion.Extraction, previousTerms []model.LoanTerm, owner []ingestion.LoanPayment) (*ingestion.LoanDetails, *LoanPreview, []ingestion.ParsedRow, []ingestion.StatementIssue) {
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
	splitFromOwnerPayments(details, ext.Statement, &rows, owner)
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
			note("loan_payment_mismatch", fmt.Sprintf("Payment on %s: the parts add up to %s but the printed total is %s: a difference of %s. The printed figures are kept.",
				p.Date.Format(time.DateOnly), sum.StringFixed(2), p.Total.StringFixed(2), sum.Sub(*p.Total).Abs().StringFixed(2)))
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
		note("loan_principal_mismatch", fmt.Sprintf("The payment list adds up to %s principal but the principal entries add up to %s: a difference of %s. The printed figures are kept.",
			paymentPrincipal.StringFixed(2), positiveSum.StringFixed(2), paymentPrincipal.Sub(positiveSum).Abs().StringFixed(2)))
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
			if changed := loanTermFields(&prev, &parts); len(changed) > 0 {
				prevJSON := loanPartsJSON(prev)
				preview.Previous = &prevJSON
				preview.Changed = changed
			}
		}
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
	// A byte-identical import already standing keeps its rows; the payments it
	// already wrote still remember this import so undoing one statement leaves
	// them while the other is active.
	duplicateFile := prior > 0
	job := jobID
	if !duplicateFile && anyLoanTermValue(details) {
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

// modelPaymentHasBreakdown reports whether a stored payment states any part
// of how it was applied.
func modelPaymentHasBreakdown(p model.LoanPayment) bool {
	return p.Principal != nil || p.Interest != nil || p.Escrow != nil || p.Fees != nil
}

// applyLoanImportGroups builds the ledger group of every payment the import
// created, reusing the principal row the import booked as the receipt row.
// Payments that were already in the ledger keep their group as it is.
func applyLoanImportGroups(ctx context.Context, tx *gorm.DB, a *model.Account, ext *ingestion.Extraction, jobID int64, r *ImportResult) error {
	if tx == nil || ext == nil || ext.Loan == nil {
		return nil
	}
	var payments []model.LoanPayment
	if err := tx.WithContext(ctx).Where("user_id = ? AND account_id = ? AND import_job_id = ?", a.UserID, a.ID, jobID).
		Order("payment_date ASC, id ASC").Find(&payments).Error; err != nil {
		return err
	}
	if len(payments) == 0 {
		return nil
	}
	var anchors []model.Transaction
	if err := tx.WithContext(ctx).Where("user_id = ? AND account_id = ? AND import_job_id = ? AND kind = ? AND deleted_at IS NULL AND amount > 0 AND loan_payment_id IS NULL", a.UserID, a.ID, jobID, model.KindFlow).
		Order("transaction_date ASC, id ASC").Find(&anchors).Error; err != nil {
		return err
	}
	usedAnchor := map[int64]bool{}
	findAnchor := func(day time.Time, amount decimal.Decimal) *model.Transaction {
		for i := range anchors {
			an := &anchors[i]
			if usedAnchor[an.ID] {
				continue
			}
			if an.TransactionDate.Format(time.DateOnly) == day.Format(time.DateOnly) && an.Amount.Equal(amount) {
				usedAnchor[an.ID] = true
				return an
			}
		}
		return nil
	}
	source := ext.Source
	if source == "" {
		source = "import"
	}
	record := func(anchor *model.Transaction, created []model.Transaction, live []model.Transaction) {
		r.InsertedCount += len(created)
		if anchor == nil {
			return
		}
		var updated time.Time
		for i := range live {
			if live[i].ID == anchor.ID {
				updated = live[i].UpdatedAt
				break
			}
		}
		if updated.IsZero() {
			return
		}
		for i := range r.receipt.Booked {
			if r.receipt.Booked[i].ID == anchor.ID {
				r.receipt.Booked[i].Updated = updated
			}
		}
	}

	// Several printed payments whose split is known only for the period become
	// one group dated at the last payment (#1245, #1247).
	var unsplit []int
	for i := range payments {
		if !modelPaymentHasBreakdown(payments[i]) {
			unsplit = append(unsplit, i)
		}
	}
	handled := map[int]bool{}
	unsplitPeriod := ext.Loan.UnsplitPeriod
	if len(unsplit) >= 2 && unsplitPeriod != nil {
		last := unsplit[0]
		for _, i := range unsplit[1:] {
			if payments[i].PaymentDate.After(payments[last].PaymentDate) || (payments[i].PaymentDate.Equal(payments[last].PaymentDate) && payments[i].ID > payments[last].ID) {
				last = i
			}
		}
		for _, i := range unsplit {
			handled[i] = true
		}
		var anchor *model.Transaction
		anchorOK := true
		if principal := decimalOrZero(unsplitPeriod.Principal); principal.IsPositive() {
			anchor = findAnchor(payments[last].PaymentDate, principal)
			anchorOK = anchor != nil
		}
		if anchorOK {
			created, live, err := syncLoanPaymentGroup(ctx, tx, a, &payments[last], loanLedgerSync{
				Ext: ext, EntrySource: source, Anchor: anchor, Period: unsplitPeriod,
			})
			if err != nil {
				return err
			}
			record(anchor, created, live)
		}
	}
	for i := range payments {
		if handled[i] {
			continue
		}
		p := &payments[i]
		if !modelPaymentHasBreakdown(*p) {
			continue
		}
		hasOther := !decimalOrZero(p.Interest).IsZero() || !decimalOrZero(p.Escrow).IsZero() || !decimalOrZero(p.Fees).IsZero()
		var anchor *model.Transaction
		if p.Principal != nil && p.Principal.IsPositive() {
			anchor = findAnchor(p.PaymentDate, *p.Principal)
			if anchor == nil {
				continue
			}
		} else if !hasOther {
			continue
		}
		created, live, err := syncLoanPaymentGroup(ctx, tx, a, p, loanLedgerSync{Ext: ext, EntrySource: source, Anchor: anchor})
		if err != nil {
			return err
		}
		record(anchor, created, live)
	}
	return nil
}

// presentLoanPreviewRows shows each payment the preview will book as its
// ledger group: the payment received, what it was used for, and the principal
// left over. The underlying import still matches on the original statement
// rows.
func (s *TransactionService) presentLoanPreviewRows(ctx context.Context, r *ImportResult, details *ingestion.LoanDetails, a *model.Account, ext *ingestion.Extraction) {
	if r == nil || details == nil {
		return
	}
	mortgage, _ := s.loanMortgageKindCached(ctx, a, ext)
	minLine := 0
	for _, row := range r.Rows {
		if row.Line < minLine {
			minLine = row.Line
		}
	}
	nextLine := func() int {
		minLine--
		return minLine
	}
	eligible := func(row ImportRowResult) bool {
		return row.Status == ImportNew && row.Amount.IsPositive() && row.Symbol == "" && row.Cash == nil &&
			row.Activity != "closing" && row.Activity != "opening" && row.Activity != "position" && row.Activity != "valuation"
	}
	used := map[int]bool{}
	findAnchor := func(day time.Time, amount decimal.Decimal) int {
		for i, row := range r.Rows {
			if used[i] || !eligible(row) {
				continue
			}
			if row.Date.Format(time.DateOnly) == day.Format(time.DateOnly) && row.Amount.Equal(amount) {
				used[i] = true
				return i
			}
		}
		return -1
	}
	replacements := map[int][]ImportRowResult{}
	var appended []ImportRowResult
	buildRows := func(parts []loanLedgerPart, day time.Time, anchor *ImportRowResult) []ImportRowResult {
		var out []ImportRowResult
		for _, d := range parts {
			if d.Part == model.LoanPartReceipt {
				var row ImportRowResult
				if anchor != nil {
					row = *anchor
				} else {
					row = ImportRowResult{Line: nextLine(), Date: day, Status: ImportNew, Confidence: 1}
				}
				row.Date = day
				row.Amount = d.Amount
				row.Description = loanPartDescription(d.Part, mortgage)
				row.Status = ImportNew
				out = append(out, row)
				continue
			}
			row := ImportRowResult{Line: nextLine(), Date: day, Amount: d.Amount, Description: loanPartDescription(d.Part, mortgage), Status: ImportNew, Confidence: 1, NeedsReview: false}
			if anchor != nil {
				row.Page = anchor.Page
				row.SourceText = "Payment breakdown"
				row.SourceLocator = "payment breakdown"
			}
			out = append(out, row)
		}
		return out
	}
	payments := details.Payments
	var unsplit []int
	for i := range payments {
		if !paymentHasBreakdown(payments[i]) {
			unsplit = append(unsplit, i)
		}
	}
	handled := map[int]bool{}
	if len(unsplit) >= 2 && details.UnsplitPeriod != nil {
		last := unsplit[0]
		for _, i := range unsplit[1:] {
			if payments[i].Date.After(payments[last].Date) || (payments[i].Date.Equal(payments[last].Date) && i > last) {
				last = i
			}
		}
		for _, i := range unsplit {
			handled[i] = true
		}
		principal := decimalOrZero(details.UnsplitPeriod.Principal)
		idx := -1
		anchorOK := true
		if principal.IsPositive() {
			idx = findAnchor(payments[last].Date, principal)
			anchorOK = idx >= 0
		}
		if anchorOK {
			parts, _ := loanPaymentLedgerParts(nil, nil, nil, nil, details.UnsplitPeriod, true)
			var anchor *ImportRowResult
			if idx >= 0 {
				a := r.Rows[idx]
				anchor = &a
			}
			rows := buildRows(parts, payments[last].Date, anchor)
			if idx >= 0 {
				replacements[idx] = rows
			} else {
				appended = append(appended, rows...)
			}
		}
	}
	for i := range payments {
		if handled[i] {
			continue
		}
		p := &payments[i]
		if !paymentHasBreakdown(*p) {
			continue
		}
		hasOther := !decimalOrZero(p.Interest).IsZero() || !decimalOrZero(p.Escrow).IsZero() || !decimalOrZero(p.Fees).IsZero()
		idx := -1
		if p.Principal != nil && p.Principal.IsPositive() {
			idx = findAnchor(p.Date, *p.Principal)
			if idx < 0 {
				continue
			}
		} else if !hasOther {
			continue
		}
		parts, _ := loanPaymentLedgerParts(p.Principal, p.Interest, p.Escrow, p.Fees, nil, true)
		var anchor *ImportRowResult
		if idx >= 0 {
			anchor = &r.Rows[idx]
		}
		rows := buildRows(parts, p.Date, anchor)
		if idx >= 0 {
			replacements[idx] = rows
		} else {
			appended = append(appended, rows...)
		}
	}
	if len(replacements) == 0 && len(appended) == 0 {
		return
	}
	out := make([]ImportRowResult, 0, len(r.Rows)+len(appended)+4)
	for i, row := range r.Rows {
		if rows, ok := replacements[i]; ok {
			out = append(out, rows...)
		} else {
			out = append(out, row)
		}
	}
	out = append(out, appended...)
	r.Rows = out
	newCount, dupCount, errCount := 0, 0, 0
	for _, row := range out {
		switch row.Status {
		case ImportNew:
			newCount++
		case ImportDuplicate:
			dupCount++
		case ImportError:
			errCount++
		}
	}
	r.NewCount, r.DuplicateCount, r.ErrorCount = newCount, dupCount, errCount
}

// deleteLoanImport removes what an undone import wrote to the loan tables.
// A payment another active statement still lists stays and only forgets this
// import; a manual payment always stays. Ledger rows of a payment that goes
// are removed with it, and the assets they touched are returned so the caller
// refreshes their positions.
//
// It runs after the withdrawal decided which imported rows go. A payment whose
// receipt row stayed stays with its whole group, and from then on belongs to
// the statements that still list that row (holders, by transaction).
func deleteLoanImport(ctx context.Context, tx *gorm.DB, uid, aid, jobID int64, holders map[int64][]int64) ([]int64, error) {
	if tx == nil {
		return nil, nil
	}
	var payments []model.LoanPayment
	if err := tx.WithContext(ctx).Where("user_id = ? AND account_id = ?", uid, aid).Find(&payments).Error; err != nil {
		return nil, err
	}
	var touched []int64
	addTouched := func(ids ...int64) {
		for _, id := range ids {
			if !slices.Contains(touched, id) {
				touched = append(touched, id)
			}
		}
	}
	// Read before anything changes: the payments of a combined group are found
	// through the import they share.
	receipts := map[int64]*model.Transaction{}
	for _, p := range payments {
		group, err := loanGroupOf(ctx, tx, p)
		if err != nil {
			return nil, err
		}
		receipts[p.ID] = group.importedReceipt()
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
					return nil, err
				}
			}
			continue
		}
		receipt := receipts[p.ID]
		if len(rest) == 0 && receipt != nil {
			rest = holders[receipt.ID]
			if len(rest) == 0 { // only the owner's own change kept it
				if err := tx.WithContext(ctx).Model(&model.LoanPayment{}).Where("id = ?", p.ID).
					Updates(map[string]any{"import_job_id": nil, "import_job_ids": model.LoanJobIDs{}}).Error; err != nil {
					return nil, err
				}
				continue
			}
		}
		if len(rest) == 0 {
			assets, err := deleteLoanGroupTransactions(tx, uid, aid, p.ID, model.DeletedByImportUndo)
			if err != nil {
				return nil, err
			}
			addTouched(assets...)
			if err := tx.WithContext(ctx).Delete(&model.LoanPayment{}, p.ID).Error; err != nil {
				return nil, err
			}
			continue
		}
		updates := map[string]any{"import_job_ids": model.LoanJobIDs(rest)}
		if p.ImportJobID == nil || *p.ImportJobID == jobID {
			updates["import_job_id"] = rest[0]
		}
		if err := tx.WithContext(ctx).Model(&model.LoanPayment{}).Where("id = ?", p.ID).Updates(updates).Error; err != nil {
			return nil, err
		}
		// The rows of the surviving payment now belong to the statement that
		// still lists it. That is not an edit, so updated_at stays: undoing
		// that statement must still remove them.
		if err := tx.WithContext(ctx).Model(&model.Transaction{}).
			Where("user_id = ? AND account_id = ? AND loan_payment_id = ? AND import_job_id = ?", uid, aid, p.ID, jobID).
			UpdateColumn("import_job_id", rest[0]).Error; err != nil {
			return nil, err
		}
	}
	if err := tx.WithContext(ctx).Where("user_id = ? AND account_id = ? AND import_job_id = ?", uid, aid, jobID).Delete(&model.LoanTerm{}).Error; err != nil {
		return nil, err
	}
	return touched, nil
}

func dayOfDate(t time.Time) string { return t.UTC().Format("2006-01-02") }
